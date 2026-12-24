import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:url_launcher/url_launcher.dart';

/// Error raised when a device-pairing request cannot be started or completed.
class DevicePairingException implements Exception {
  DevicePairingException(this.message);

  final String message;

  @override
  String toString() => message;
}

/// Response of `POST /auth/device/start` for a 6-character pairing code.
class DevicePairingStart {
  const DevicePairingStart({
    required this.deviceCode,
    required this.userCode,
    required this.verificationUri,
    required this.verificationUriComplete,
    required this.expiresIn,
    required this.interval,
  });

  final String deviceCode;
  final String userCode;
  final String verificationUri;
  final String verificationUriComplete;
  final int expiresIn;
  final int interval;

  /// The six characters grouped for display, e.g. `K7M-4QX`.
  String get displayCode {
    if (userCode.length == 6) {
      return '${userCode.substring(0, 3)}-${userCode.substring(3)}';
    }
    return userCode;
  }

  factory DevicePairingStart.fromJson(Map<String, dynamic> json) {
    final deviceCode = json['device_code'];
    final userCode = json['user_code'];
    final verificationUri = json['verification_uri'];
    final verificationUriComplete = json['verification_uri_complete'];
    final expiresIn = json['expires_in'];
    final interval = json['interval'];
    if (deviceCode is! String ||
        deviceCode.isEmpty ||
        userCode is! String ||
        userCode.isEmpty ||
        verificationUri is! String ||
        verificationUri.isEmpty ||
        verificationUriComplete is! String ||
        verificationUriComplete.isEmpty) {
      throw DevicePairingException(
        'The server returned an invalid pairing response.',
      );
    }
    return DevicePairingStart(
      deviceCode: deviceCode,
      userCode: userCode.toUpperCase(),
      verificationUri: verificationUri,
      verificationUriComplete: verificationUriComplete,
      expiresIn: expiresIn is num && expiresIn > 0 ? expiresIn.toInt() : 600,
      interval: interval is num && interval > 0 ? interval.toInt() : 2,
    );
  }
}

/// Public account details returned alongside an approved pairing session.
class DevicePairingUser {
  const DevicePairingUser({
    required this.id,
    required this.username,
    required this.email,
    required this.role,
  });

  final int id;
  final String username;
  final String email;
  final String role;

  factory DevicePairingUser.fromJson(Map<String, dynamic> json) {
    final rawId = json['id'];
    final id = rawId is num ? rawId.toInt() : int.tryParse('$rawId') ?? 0;
    final username = json['username'] ?? json['name'];
    return DevicePairingUser(
      id: id,
      username: username is String ? username : '',
      email: json['email'] is String ? json['email'] as String : '',
      role: json['role'] is String ? json['role'] as String : 'user',
    );
  }
}

/// Result of one poll for an approved/pending device pairing request.
sealed class DevicePairingPollResult {
  const DevicePairingPollResult();
}

class DevicePairingPending extends DevicePairingPollResult {
  const DevicePairingPending();
}

class DevicePairingSlowDown extends DevicePairingPollResult {
  const DevicePairingSlowDown({this.retryAfterSeconds = 5});
  final int retryAfterSeconds;
}

class DevicePairingApproved extends DevicePairingPollResult {
  const DevicePairingApproved({
    required this.token,
    required this.csrf,
    required this.expiresIn,
    this.user,
  });

  final String token;
  final String csrf;
  final int expiresIn;
  final DevicePairingUser? user;
}

class DevicePairingDenied extends DevicePairingPollResult {
  const DevicePairingDenied();
}

class DevicePairingExpired extends DevicePairingPollResult {
  const DevicePairingExpired();
}

class DevicePairingInvalid extends DevicePairingPollResult {
  const DevicePairingInvalid();
}

/// Client for the backend's 6-character Device Pairing v1 endpoints.
class DevicePairingClient {
  DevicePairingClient({Dio? dio})
    : _dio =
          dio ??
          Dio(
            BaseOptions(
              connectTimeout: const Duration(seconds: 10),
              receiveTimeout: const Duration(seconds: 15),
              headers: {'Accept': 'application/json'},
            ),
          );

  final Dio _dio;

  /// Test seams so widget/unit tests can exercise onboarding without a server
  /// or platform browser.
  @visibleForTesting
  static Future<DevicePairingStart> Function(
    String serverUrl, {
    String? deviceName,
  })?
  startOverride;

  @visibleForTesting
  static Future<DevicePairingPollResult> Function(
    String serverUrl,
    String deviceCode,
  )?
  pollOverride;

  @visibleForTesting
  static Future<bool> Function(Uri uri)? openBrowserOverride;

  static String _baseUrl(String serverUrl) {
    var base = serverUrl.trim();
    while (base.endsWith('/')) {
      base = base.substring(0, base.length - 1);
    }
    return base;
  }

  /// Launches the verification page in the system browser.
  static Future<bool> openBrowser(Uri uri) async {
    final override = openBrowserOverride;
    if (override != null) return override(uri);
    return launchUrl(uri, mode: LaunchMode.externalApplication);
  }

  Map<String, dynamic> _unwrap(dynamic data) {
    if (data is Map) {
      final map = Map<String, dynamic>.from(data);
      final inner = map['data'];
      if (inner is Map) return Map<String, dynamic>.from(inner);
      return map;
    }
    return const {};
  }

  String _errorMessage(Map<String, dynamic> data, String fallback) {
    final message = data['message'];
    if (message is String && message.isNotEmpty) return message;
    final description = data['error_description'];
    if (description is String && description.isNotEmpty) return description;
    return fallback;
  }

  /// Starts a pairing request and returns the 6-character code and URIs.
  Future<DevicePairingStart> start(
    String serverUrl, {
    String? deviceName,
  }) async {
    final override = startOverride;
    if (override != null) return override(serverUrl, deviceName: deviceName);
    final base = _baseUrl(serverUrl);
    try {
      final resp = await _dio.post(
        '$base/auth/device/start',
        data: {'device_name': deviceName ?? ''},
        options: Options(
          contentType: Headers.jsonContentType,
          validateStatus: (status) => status != null && status < 500,
        ),
      );
      final data = _unwrap(resp.data);
      if (resp.statusCode == 200) {
        return DevicePairingStart.fromJson(data);
      }
      throw DevicePairingException(
        _errorMessage(data, 'Could not start device pairing. Try again.'),
      );
    } on DevicePairingException {
      rethrow;
    } on DioException catch (e) {
      final response = e.response;
      if (response != null) {
        final data = _unwrap(response.data);
        throw DevicePairingException(
          _errorMessage(data, 'Could not start device pairing. Try again.'),
        );
      }
      throw DevicePairingException(
        'Could not reach the server. Check your connection and try again.',
      );
    } catch (_) {
      throw DevicePairingException(
        'Could not start device pairing. Try again.',
      );
    }
  }

  /// Polls once for the outcome of a pairing request.
  ///
  /// Known protocol states are returned as typed results. Network failures and
  /// unexpected server errors throw [DevicePairingException] so the caller can
  /// retry with backoff until the deadline.
  Future<DevicePairingPollResult> poll(
    String serverUrl,
    String deviceCode,
  ) async {
    final override = pollOverride;
    if (override != null) return override(serverUrl, deviceCode);
    final base = _baseUrl(serverUrl);
    Response<dynamic> resp;
    try {
      resp = await _dio.post(
        '$base/auth/device/poll',
        data: {'device_code': deviceCode},
        options: Options(
          contentType: Headers.jsonContentType,
          validateStatus: (status) => status != null && status < 500,
        ),
      );
    } on DioException {
      throw DevicePairingException('Could not reach the server. Retrying…');
    }
    final status = resp.statusCode ?? 0;
    final data = _unwrap(resp.data);
    if (status == 200) {
      final token = data['token'];
      if (token is! String || token.isEmpty) {
        throw DevicePairingException('The server returned an invalid session.');
      }
      final csrf = data['csrf'];
      final expiresIn = data['expires_in'];
      final rawUser = data['user'];
      return DevicePairingApproved(
        token: token,
        csrf: csrf is String ? csrf : '',
        expiresIn: expiresIn is num ? expiresIn.toInt() : 0,
        user: rawUser is Map
            ? DevicePairingUser.fromJson(Map<String, dynamic>.from(rawUser))
            : null,
      );
    }
    if (status == 400) {
      switch (data['error']) {
        case 'authorization_pending':
          return const DevicePairingPending();
        case 'slow_down':
          final retryAfter =
              int.tryParse(resp.headers.value('retry-after') ?? '') ?? 5;
          return DevicePairingSlowDown(
            retryAfterSeconds: retryAfter > 0 ? retryAfter : 5,
          );
        case 'access_denied':
          return const DevicePairingDenied();
        case 'expired_token':
          return const DevicePairingExpired();
        case 'invalid_grant':
          return const DevicePairingInvalid();
        default:
          throw DevicePairingException(
            _errorMessage(data, 'Device pairing failed. Try again.'),
          );
      }
    }
    if (status == 429) {
      final retryAfter =
          int.tryParse(resp.headers.value('retry-after') ?? '') ?? 5;
      return DevicePairingSlowDown(
        retryAfterSeconds: retryAfter > 0 ? retryAfter : 5,
      );
    }
    throw DevicePairingException(
      _errorMessage(data, 'Device pairing failed. Try again.'),
    );
  }
}
