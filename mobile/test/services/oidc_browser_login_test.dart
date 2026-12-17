import 'package:datey/services/oidc_browser_login.dart';
import 'package:datey/services/storage_service.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

class _FakeStorage extends StorageService {
  _FakeStorage() : super(null);
}

void main() {
  tearDown(() {
    OidcBrowserLogin.authenticateOverride = null;
    OidcBrowserLogin.exchangeOverride = null;
  });

  group('oidcLoginUrl', () {
    test('requests the mobile handoff flow and trims trailing slash', () {
      expect(
        oidcLoginUrl('https://datey.example.com'),
        'https://datey.example.com/api/auth/oidc/login?mobile=1',
      );
      expect(
        oidcLoginUrl('https://datey.example.com/'),
        'https://datey.example.com/api/auth/oidc/login?mobile=1',
      );
    });
  });

  group('parseOidcCallback', () {
    test('returns the one-time code from datey://auth', () {
      expect(parseOidcCallback('datey://auth?code=abc123'), 'abc123');
    });

    test('surfaces a urlencoded error from the callback', () {
      expect(
        () => parseOidcCallback('datey://auth?error=missing%20state%20cookie'),
        throwsA(
          isA<OidcException>().having(
            (e) => e.message,
            'message',
            contains('missing state cookie'),
          ),
        ),
      );
    });

    test('rejects unexpected schemes, hosts, and missing codes', () {
      for (final url in [
        'https://datey.example.com/?code=abc',
        'datey://other?code=abc',
        'datey://auth',
        'not a uri',
      ]) {
        expect(
          () => parseOidcCallback(url),
          throwsA(isA<OidcException>()),
          reason: url,
        );
      }
    });
  });

  group('OidcBrowserLogin.run', () {
    test('opens the Custom Tab and exchanges the returned code', () async {
      String? openedUrl;
      String? openedScheme;
      String? exchangedBase;
      String? exchangedCode;
      StorageService? exchangedStorage;
      final storage = _FakeStorage();

      OidcBrowserLogin.authenticateOverride = ({
        required String url,
        required String callbackUrlScheme,
      }) async {
        openedUrl = url;
        openedScheme = callbackUrlScheme;
        return 'datey://auth?code=handoff-code';
      };
      OidcBrowserLogin.exchangeOverride = ({
        required String baseUrl,
        required String code,
        required StorageService storage,
      }) async {
        exchangedBase = baseUrl;
        exchangedCode = code;
        exchangedStorage = storage;
        return 'session-token';
      };

      final session = await OidcBrowserLogin.run(
        baseUrl: 'https://datey.example.com/',
        storage: storage,
      );

      expect(session, 'session-token');
      expect(openedUrl, 'https://datey.example.com/api/auth/oidc/login?mobile=1');
      expect(openedScheme, 'datey');
      expect(exchangedBase, 'https://datey.example.com/');
      expect(exchangedCode, 'handoff-code');
      expect(exchangedStorage, same(storage));
    });

    test('does not exchange when the browser returns an error', () async {
      var exchanged = false;
      OidcBrowserLogin.authenticateOverride = ({
        required String url,
        required String callbackUrlScheme,
      }) async {
        return 'datey://auth?error=idp%20error%3A%20access_denied';
      };
      OidcBrowserLogin.exchangeOverride = ({
        required String baseUrl,
        required String code,
        required StorageService storage,
      }) async {
        exchanged = true;
        return 'never';
      };

      await expectLater(
        OidcBrowserLogin.run(
          baseUrl: 'https://datey.example.com',
          storage: _FakeStorage(),
        ),
        throwsA(
          isA<OidcException>().having(
            (e) => e.message,
            'message',
            contains('access_denied'),
          ),
        ),
      );
      expect(exchanged, isFalse);
    });

    test('propagates cancellation from the Custom Tab', () async {
      OidcBrowserLogin.authenticateOverride = ({
        required String url,
        required String callbackUrlScheme,
      }) async {
        throw PlatformException(code: 'CANCELED');
      };
      await expectLater(
        OidcBrowserLogin.run(
          baseUrl: 'https://datey.example.com',
          storage: _FakeStorage(),
        ),
        throwsA(isA<PlatformException>()),
      );
    });
  });
}
