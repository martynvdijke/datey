import 'dart:async';

import 'package:flutter_riverpod/legacy.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:dio/dio.dart';
import '../models/user.dart';
import '../services/api_client.dart';
import '../services/push_service.dart';
import '../services/storage_service.dart';

final storageServiceProvider = Provider<StorageService>((ref) => StorageService());

final apiClientProvider = Provider<ApiClient>((ref) {
  final storage = ref.watch(storageServiceProvider);
  // We will override baseUrl dynamically via async provider below.
  // Default dio with empty baseUrl; actual baseUrl injected after onboarding.
  return ApiClient(storage: storage);
});

// Holds current baseUrl (async)
final baseUrlProvider = FutureProvider<String?>((ref) async {
  final s = ref.watch(storageServiceProvider);
  return s.getBaseUrl();
});

// Dio with baseUrl resolved
final dioProvider = FutureProvider<Dio>((ref) async {
  final storage = ref.watch(storageServiceProvider);
  final baseUrl = await storage.getBaseUrl();
  final client = ApiClient(storage: storage, baseUrl: baseUrl ?? '');
  return client.dio;
});

/// Authentication state with an explicit "session present but server
/// unreachable" case.
///
/// [user] is the last known account (may be null on a cold offline launch).
/// When [unreachable] is true the stored session is still considered valid:
/// the app stays signed in and shows a retry banner instead of redirecting to
/// onboarding. Only a 401/403 clears the session.
class AuthState {
  final AppUser? user;
  final bool unreachable;

  const AuthState({this.user, this.unreachable = false});

  /// Whether the app should be inside the authenticated shell. A stored
  /// session that could not be validated (offline or 5xx) still counts as
  /// signed in.
  bool get isAuthenticated => user != null || unreachable;

  AuthState copyWith({AppUser? user, bool? unreachable}) => AuthState(
        user: user ?? this.user,
        unreachable: unreachable ?? this.unreachable,
      );
}

final authStateProvider = StateNotifierProvider<AuthNotifier, AsyncValue<AuthState>>((ref) {
  return AuthNotifier(ref);
});

class AuthNotifier extends StateNotifier<AsyncValue<AuthState>> {
  final Ref ref;
  AuthNotifier(this.ref) : super(const AsyncValue.loading()) {
    // Any 401/403 from any screen's ApiClient routes here so session expiry is
    // handled in one place. Ignored during our own validation probe.
    ApiClient.onUnauthorized = _handleUnauthorized;
    _init();
  }

  AppUser? _lastUser;
  Timer? _retryTimer;
  bool _handlingExpiry = false;

  Future<void> _init() async {
    final storage = ref.read(storageServiceProvider);
    final baseUrl = await storage.getBaseUrl();
    if (baseUrl == null || baseUrl.isEmpty) {
      state = const AsyncValue.data(AuthState());
      return;
    }
    await validateSession();
  }

  /// Validates the stored session against `GET /api/v1/me`.
  ///
  /// * 200 → signed in.
  /// * 401/403 → session is genuinely invalid: clear it and send the user to
  ///   onboarding.
  /// * Any other failure (offline, timeout, 5xx) → keep the session and mark
  ///   the state [AuthState.unreachable] so the app stays signed in and can
  ///   retry.
  ///
  /// [silent] avoids flipping to the loading state during background retries
  /// so the offline banner does not flicker.
  Future<bool> validateSession({bool silent = false}) async {
    final wasUnreachable = state.value?.unreachable ?? false;
    if (!silent || !wasUnreachable) {
      state = const AsyncValue.loading();
    }
    try {
      final storage = ref.read(storageServiceProvider);
      final baseUrl = await storage.getBaseUrl();
      if (baseUrl == null || baseUrl.isEmpty) {
        _cancelRetry();
        state = const AsyncValue.data(AuthState());
        return false;
      }
      final client = ApiClient(storage: storage, baseUrl: baseUrl);
      final resp = await client.getMe();
      final status = resp.statusCode;
      if (status == 200 && resp.data is Map) {
        final user = AppUser.fromJson(resp.data as Map<String, dynamic>);
        _lastUser = user;
        _cancelRetry();
        state = AsyncValue.data(AuthState(user: user));
        // Register this device for FCM and flush a pending notification tap.
        unawaited(PushService.instance.onLogin());
        return true;
      } else if (status == 401 || status == 403) {
        await _clearSession();
        return false;
      } else {
        // Reachable but unhealthy (5xx etc.): keep the stored session.
        _markUnreachable();
        return false;
      }
    } catch (_) {
      // Offline / timeout / DNS failure: keep the stored session.
      _markUnreachable();
      return false;
    }
  }

  void _markUnreachable() {
    state = AsyncValue.data(AuthState(user: _lastUser, unreachable: true));
    _scheduleRetry();
  }

  void _scheduleRetry() {
    _retryTimer?.cancel();
    _retryTimer = Timer.periodic(const Duration(seconds: 20), (_) {
      if (state.value?.unreachable == true) {
        unawaited(validateSession(silent: true));
      } else {
        _cancelRetry();
      }
    });
  }

  void _cancelRetry() {
    _retryTimer?.cancel();
    _retryTimer = null;
  }

  Future<void> _clearSession() async {
    final storage = ref.read(storageServiceProvider);
    await storage.clearAuth();
    _lastUser = null;
    _cancelRetry();
    state = const AsyncValue.data(AuthState());
  }

  /// Called by the Dio interceptor for any 401/403 response. Clears the
  /// session once, so every screen's expiry returns to onboarding.
  Future<void> _handleUnauthorized() async {
    if (_handlingExpiry) return;
    _handlingExpiry = true;
    try {
      await _clearSession();
    } finally {
      _handlingExpiry = false;
    }
  }

  Future<bool> login(String baseUrl, String username, String password) async {
    state = const AsyncValue.loading();
    try {
      final storage = ref.read(storageServiceProvider);
      await storage.setBaseUrl(baseUrl);
      final client = ApiClient(storage: storage, baseUrl: baseUrl);
      final resp = await client.login(username, password);
      if (resp.statusCode == 200 && resp.data is Map) {
        // cookies already persisted via interceptor
        final user = AppUser.fromJson(resp.data as Map<String, dynamic>);
        _lastUser = user;
        _cancelRetry();
        state = AsyncValue.data(AuthState(user: user));
        unawaited(PushService.instance.onLogin());
        ref.invalidate(baseUrlProvider);
        return true;
      } else {
        state = AsyncValue.error(resp.data['message'] ?? 'Login failed', StackTrace.current);
        return false;
      }
    } catch (e, st) {
      state = AsyncValue.error(e, st);
      return false;
    }
  }

  Future<void> logout() async {
    final storage = ref.read(storageServiceProvider);
    // Unregister the device while the session is still valid, then drop it.
    await PushService.instance.onLogout();
    await storage.clearAuth();
    _lastUser = null;
    _cancelRetry();
    state = const AsyncValue.data(AuthState());
  }

  Future<void> setBaseUrl(String url) async {
    final storage = ref.read(storageServiceProvider);
    await storage.setBaseUrl(url);
    ref.invalidate(baseUrlProvider);
  }

  // After OIDC flow, validate
  Future<bool> afterOidc(String baseUrl) async {
    return validateSession();
  }

  @override
  void dispose() {
    _cancelRetry();
    if (ApiClient.onUnauthorized == _handleUnauthorized) {
      ApiClient.onUnauthorized = null;
    }
    super.dispose();
  }
}

final oidcEnabledProvider = FutureProvider<bool>((ref) async {
  final storage = ref.read(storageServiceProvider);
  final baseUrl = await storage.getBaseUrl();
  if (baseUrl == null || baseUrl.isEmpty) return false;
  try {
    final client = ApiClient(storage: storage, baseUrl: baseUrl);
    final resp = await client.getOidcStatus();
    if (resp.statusCode == 200 && resp.data is Map) {
      return resp.data['enabled'] as bool? ?? false;
    }
    return false;
  } catch (_) {
    return false;
  }
});
