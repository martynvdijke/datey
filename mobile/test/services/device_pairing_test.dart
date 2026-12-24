import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:datey/services/device_pairing.dart';

class _StubAdapter implements HttpClientAdapter {
  _StubAdapter(this.handler);

  final ResponseBody Function(RequestOptions options) handler;
  final List<RequestOptions> requests = [];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    return handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _json(
  int status,
  Map<String, dynamic> body, {
  Map<String, List<String>>? headers,
}) {
  return ResponseBody.fromString(
    jsonEncode(body),
    status,
    headers: {
      Headers.contentTypeHeader: ['application/json'],
      ...?headers,
    },
  );
}

DevicePairingClient _client(_StubAdapter adapter) {
  final dio = Dio();
  dio.httpClientAdapter = adapter;
  return DevicePairingClient(dio: dio);
}

void main() {
  tearDown(() {
    DevicePairingClient.startOverride = null;
    DevicePairingClient.pollOverride = null;
    DevicePairingClient.openBrowserOverride = null;
  });

  group('DevicePairingStart', () {
    test('parses response and formats the 6-character code', () {
      final start = DevicePairingStart.fromJson({
        'device_code': 'device-secret',
        'user_code': 'k7m4qx',
        'verification_uri': 'https://datey.example/auth/device',
        'verification_uri_complete':
            'https://datey.example/auth/device?code=k7m4qx',
        'expires_in': 600,
        'interval': 2,
      });
      expect(start.deviceCode, 'device-secret');
      expect(start.userCode, 'K7M4QX');
      expect(start.displayCode, 'K7M-4QX');
      expect(start.expiresIn, 600);
      expect(start.interval, 2);
    });

    test('rejects a malformed start response', () {
      expect(
        () => DevicePairingStart.fromJson({'device_code': 'x'}),
        throwsA(isA<DevicePairingException>()),
      );
    });
  });

  group('DevicePairingClient.start', () {
    test(
      'posts device_name to /auth/device/start and returns the code',
      () async {
        final adapter = _StubAdapter((options) {
          return _json(200, {
            'device_code': 'dev-code',
            'user_code': 'K7M4QX',
            'verification_uri': 'https://datey.example/auth/device',
            'verification_uri_complete':
                'https://datey.example/auth/device?code=K7M4QX',
            'expires_in': 600,
            'interval': 2,
          });
        });
        final client = _client(adapter);

        final start = await client.start(
          'https://datey.example/',
          deviceName: 'Pixel 9',
        );

        expect(start.userCode, 'K7M4QX');
        expect(adapter.requests.single.method, 'POST');
        expect(
          adapter.requests.single.uri.toString(),
          'https://datey.example/auth/device/start',
        );
        final sent = adapter.requests.single.data as Map;
        expect(sent['device_name'], 'Pixel 9');
      },
    );

    test('accepts a data envelope and surfaces server errors', () async {
      var call = 0;
      final adapter = _StubAdapter((options) {
        call++;
        if (call == 1) {
          return _json(200, {
            'data': {
              'device_code': 'dev-code',
              'user_code': 'K7M4QX',
              'verification_uri': 'https://datey.example/auth/device',
              'verification_uri_complete':
                  'https://datey.example/auth/device?code=K7M4QX',
              'expires_in': 600,
              'interval': 2,
            },
          });
        }
        return _json(429, {'error': 'rate_limited', 'message': 'Slow down'});
      });
      final client = _client(adapter);

      final start = await client.start('https://datey.example');
      expect(start.userCode, 'K7M4QX');

      await expectLater(
        client.start('https://datey.example'),
        throwsA(
          isA<DevicePairingException>().having(
            (e) => e.message,
            'message',
            contains('Slow down'),
          ),
        ),
      );
    });
  });

  group('DevicePairingClient.poll', () {
    Future<DevicePairingPollResult> pollWith(
      int status,
      Map<String, dynamic> body, {
      Map<String, List<String>>? headers,
    }) {
      final adapter = _StubAdapter(
        (options) => _json(status, body, headers: headers),
      );
      return _client(adapter).poll('https://datey.example', 'dev-code');
    }

    test('maps every protocol response to a typed result', () async {
      expect(
        await pollWith(400, {'error': 'authorization_pending'}),
        isA<DevicePairingPending>(),
      );
      final slow = await pollWith(
        400,
        {'error': 'slow_down'},
        headers: {
          'retry-after': ['5'],
        },
      );
      expect(slow, isA<DevicePairingSlowDown>());
      expect((slow as DevicePairingSlowDown).retryAfterSeconds, 5);
      expect(
        await pollWith(400, {'error': 'access_denied'}),
        isA<DevicePairingDenied>(),
      );
      expect(
        await pollWith(400, {'error': 'expired_token'}),
        isA<DevicePairingExpired>(),
      );
      expect(
        await pollWith(400, {'error': 'invalid_grant'}),
        isA<DevicePairingInvalid>(),
      );
    });

    test('returns the approved session, CSRF token and user', () async {
      final result = await pollWith(200, {
        'token': 'session-token',
        'token_type': 'Cookie',
        'cookie_name': 'session',
        'csrf': 'csrf-token',
        'expires_in': 7776000,
        'user': {
          'id': 7,
          'name': 'alice',
          'username': 'alice',
          'email': 'alice@example.com',
          'role': 'admin',
        },
      });
      expect(result, isA<DevicePairingApproved>());
      final approved = result as DevicePairingApproved;
      expect(approved.token, 'session-token');
      expect(approved.csrf, 'csrf-token');
      expect(approved.expiresIn, 7776000);
      expect(approved.user?.id, 7);
      expect(approved.user?.username, 'alice');
      expect(approved.user?.email, 'alice@example.com');
      expect(approved.user?.role, 'admin');
    });

    test('throws on unexpected server or network failures', () async {
      await expectLater(
        pollWith(500, {'error': 'server_error', 'message': 'Boom'}),
        throwsA(isA<DevicePairingException>()),
      );
    });
  });
}
