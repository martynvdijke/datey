import 'package:flutter/foundation.dart';
import 'package:flutter_web_auth_2/flutter_web_auth_2.dart';

import 'api_client.dart';
import 'storage_service.dart';

/// Custom URL scheme registered by the Android app for the OIDC callback.
const String oidcCallbackScheme = 'datey';
const String oidcCallbackHost = 'auth';

typedef OidcWebAuthenticate = Future<String> Function({
  required String url,
  required String callbackUrlScheme,
});

typedef OidcCodeExchange = Future<String> Function({
  required String baseUrl,
  required String code,
  required StorageService storage,
});

/// Error raised when the system-browser OIDC handshake cannot be completed.
class OidcException implements Exception {
  OidcException(this.message);

  final String message;

  @override
  String toString() => message;
}

/// Builds the backend OIDC login URL that requests the mobile handoff flow.
String oidcLoginUrl(String baseUrl) {
  var base = baseUrl.trim();
  while (base.endsWith('/')) {
    base = base.substring(0, base.length - 1);
  }
  return '$base/api/auth/oidc/login?mobile=1';
}

/// Parses the `datey://auth?code=...` callback returned by the Custom Tab and
/// returns the one-time code. Converts an `error` query parameter or an
/// unexpected URI into an [OidcException] suitable for the onboarding UI.
String parseOidcCallback(String callbackUrl) {
  final uri = Uri.tryParse(callbackUrl);
  if (uri == null ||
      uri.scheme != oidcCallbackScheme ||
      uri.host != oidcCallbackHost) {
    throw OidcException('Sign-in returned an unexpected response.');
  }
  final error = uri.queryParameters['error'];
  if (error != null && error.isNotEmpty) {
    throw OidcException('Single sign-on failed: $error');
  }
  final code = uri.queryParameters['code'];
  if (code == null || code.isEmpty) {
    throw OidcException('Sign-in did not return a code.');
  }
  return code;
}

/// Runs the system-browser OIDC flow and exchanges the one-time code for a
/// session token. Using the system browser keeps the Authelia SSO cookie in
/// the shared browser jar instead of an app-isolated WebView.
class OidcBrowserLogin {
  OidcBrowserLogin._();

  /// Test seams so widget/unit tests can exercise the flow without opening a
  /// Custom Tab or contacting a live server.
  @visibleForTesting
  static OidcWebAuthenticate? authenticateOverride;

  @visibleForTesting
  static OidcCodeExchange? exchangeOverride;

  static Future<String> run({
    required String baseUrl,
    required StorageService storage,
  }) async {
    final authenticate = authenticateOverride ?? _defaultAuthenticate;
    final callback = await authenticate(
      url: oidcLoginUrl(baseUrl),
      callbackUrlScheme: oidcCallbackScheme,
    );
    final code = parseOidcCallback(callback);
    final exchange = exchangeOverride ?? _defaultExchange;
    final session = await exchange(baseUrl: baseUrl, code: code, storage: storage);
    if (session.isEmpty) {
      throw OidcException('Sign-in did not complete. Try again.');
    }
    return session;
  }

  static Future<String> _defaultAuthenticate({
    required String url,
    required String callbackUrlScheme,
  }) {
    return FlutterWebAuth2.authenticate(
      url: url,
      callbackUrlScheme: callbackUrlScheme,
    );
  }

  static Future<String> _defaultExchange({
    required String baseUrl,
    required String code,
    required StorageService storage,
  }) {
    final client = ApiClient(storage: storage, baseUrl: baseUrl);
    return client.exchangeMobileCode(code);
  }
}
