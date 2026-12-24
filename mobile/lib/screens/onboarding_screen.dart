import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../providers/auth_provider.dart';
import '../services/api_client.dart';
import '../services/device_pairing.dart';
import '../services/oidc_browser_login.dart';
import '../services/storage_service.dart';
import '../utils/errors.dart';
import '../utils/validators.dart';

class OnboardingScreen extends ConsumerStatefulWidget {
  const OnboardingScreen({super.key});
  @override
  ConsumerState<OnboardingScreen> createState() => _OnboardingScreenState();
}

class _OnboardingScreenState extends ConsumerState<OnboardingScreen> {
  final _formKey = GlobalKey<FormState>();
  final _urlCtrl = TextEditingController();
  final _userCtrl = TextEditingController();
  final _passCtrl = TextEditingController();
  bool _testing = false;
  bool _loggingIn = false;
  String? _urlError;
  String? _loginError;
  bool _obscure = true;
  bool _urlValid = false;
  bool _oidcEnabled = false;
  bool _checkingOidc = false;
  Timer? _oidcDebounce;
  String? _oidcForUrl;
  bool _demoEnabled = false;
  String? _demoHandle;
  String? _demoPassword;
  // Incremented on every URL edit and every sign-in status request so a slow
  // response for an older URL can never overwrite the current result.
  int _oidcRequestGen = 0;

  // 6-character device pairing state.
  bool _pairingActive = false;
  bool _pairingStarting = false;
  String? _pairingError;
  DevicePairingStart? _pairingStart;
  int _pairingGeneration = 0;

  @override
  void initState() {
    super.initState();
    _loadExisting();
  }

  Future<void> _loadExisting() async {
    final storage = StorageService();
    final savedUrl = await storage.getBaseUrl();
    if (!mounted) return;
    // A previously saved URL always wins. On first run, prefill the hosted
    // default and probe it so sign-in options are ready without extra taps.
    final url = (savedUrl == null || savedUrl.isEmpty)
        ? defaultBaseUrl
        : savedUrl;
    setState(() => _urlCtrl.text = url);
    _checkSignInOptions(normalizeServerUrl(url));
  }

  Future<void> _checkSignInOptions(String baseUrl) async {
    final generation = ++_oidcRequestGen;
    if (mounted) setState(() => _checkingOidc = true);
    // Probe without the stored session so a mistyped host never receives it.
    final results = await Future.wait<Object?>([
      ApiClient.oidcEnabledAt(baseUrl),
      ApiClient.authConfigAt(baseUrl),
    ]);
    if (!mounted || generation != _oidcRequestGen) return;
    final oidcEnabled = results[0] == true;
    final config = results[1] is Map ? results[1] as Map : null;
    final demo = config != null ? config['demo'] : null;
    var demoEnabled = false;
    String? demoHandle;
    String? demoPassword;
    if (demo is Map) {
      final handle = demo['handle'];
      final password = demo['password'];
      if (demo['enabled'] == true &&
          handle is String &&
          handle.isNotEmpty &&
          password is String &&
          password.isNotEmpty) {
        demoEnabled = true;
        demoHandle = handle;
        demoPassword = password;
      }
    }
    setState(() {
      _oidcEnabled = oidcEnabled;
      _oidcForUrl = baseUrl;
      _checkingOidc = false;
      _demoEnabled = demoEnabled;
      _demoHandle = demoHandle;
      _demoPassword = demoPassword;
    });
  }

  /// Detect sign-in options while the user types, so single sign-on and the
  /// shared demo account are available without first tapping "Test connection".
  void _onUrlChanged(String value) {
    _oidcDebounce?.cancel();
    // Invalidate any in-flight status request for the previous URL.
    _oidcRequestGen++;
    final normalized = normalizeServerUrl(value);
    setState(() {
      _urlValid = false;
      _urlError = null;
      _checkingOidc = false;
      if (_oidcForUrl != normalized) {
        _oidcEnabled = false;
        _oidcForUrl = null;
      }
      _demoEnabled = false;
      _demoHandle = null;
      _demoPassword = null;
    });
    final raw = value.trim();
    if (validateServerUrl(raw) != null) return;
    _oidcDebounce = Timer(const Duration(milliseconds: 500), () {
      if (!mounted) return;
      _checkSignInOptions(normalized);
    });
  }

  Future<void> _testConnection() async {
    final raw = _urlCtrl.text.trim();
    final err = validateServerUrl(raw);
    if (err != null) {
      setState(() => _urlError = err);
      return;
    }
    final normalized = normalizeServerUrl(raw);
    setState(() {
      _testing = true;
      _urlError = null;
    });
    final storage = StorageService();
    final client = ApiClient(storage: storage);
    final ok = await client.testConnection(normalized);
    if (!mounted) return;
    setState(() => _testing = false);
    if (ok) {
      setState(() => _urlValid = true);
      await storage.setBaseUrl(normalized);
      _checkSignInOptions(normalized);
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('Connected to $normalized'),
            behavior: SnackBarBehavior.floating,
          ),
        );
      }
    } else {
      setState(() => _urlError = 'Could not reach server. Check the URL.');
    }
  }

  Future<void> _login() async {
    final urlErr = validateServerUrl(_urlCtrl.text);
    if (urlErr != null) {
      setState(() => _urlError = urlErr);
      return;
    }
    if (!_formKey.currentState!.validate()) return;
    final baseUrl = normalizeServerUrl(_urlCtrl.text.trim());
    setState(() {
      _loggingIn = true;
      _loginError = null;
    });
    final ok = await ref
        .read(authStateProvider.notifier)
        .login(baseUrl, _userCtrl.text.trim(), _passCtrl.text);
    if (!mounted) return;
    setState(() => _loggingIn = false);
    if (!ok) {
      final st = ref.read(authStateProvider);
      st.whenOrNull(
        error: (e, _) => setState(() {
          _loginError = friendlyError(
            e,
            fallback: 'Sign in failed. Check your credentials and try again.',
          );
        }),
      );
      if (_loginError == null)
        setState(
          () => _loginError =
              'Sign in failed. Check your credentials and try again.',
        );
    }
  }

  /// Sign in with the shared demo account advertised by the server. Uses the
  /// same auth path as a normal username/password login.
  Future<void> _demoLogin() async {
    final handle = _demoHandle;
    final password = _demoPassword;
    if (!_demoEnabled || handle == null || password == null) return;
    final raw = _urlCtrl.text.trim();
    final err = validateServerUrl(raw);
    if (err != null) {
      setState(() => _urlError = err);
      return;
    }
    final baseUrl = normalizeServerUrl(raw);
    setState(() {
      _loggingIn = true;
      _loginError = null;
      _urlError = null;
    });
    // Show which account is being used, matching a normal credential login.
    _userCtrl.text = handle;
    _passCtrl.text = password;
    final ok = await ref
        .read(authStateProvider.notifier)
        .login(baseUrl, handle, password);
    if (!mounted) return;
    setState(() => _loggingIn = false);
    if (!ok) {
      final st = ref.read(authStateProvider);
      st.whenOrNull(
        error: (e, _) => setState(() {
          _loginError = friendlyError(
            e,
            fallback: 'Demo sign in failed. Try again later.',
          );
        }),
      );
      if (_loginError == null)
        setState(() => _loginError = 'Demo sign in failed. Try again later.');
    }
  }

  void _cancelPairing() {
    _pairingGeneration++;
    if (!mounted) return;
    setState(() {
      _pairingActive = false;
      _pairingStarting = false;
      _pairingStart = null;
      _pairingError = null;
    });
  }

  void _failPairing(String message) {
    if (!mounted) return;
    setState(() {
      _pairingStarting = false;
      _pairingStart = null;
      _pairingError = message;
    });
  }

  Future<void> _startPairing() async {
    final raw = _urlCtrl.text.trim();
    final err = validateServerUrl(raw);
    if (err != null) {
      setState(() => _urlError = err);
      return;
    }
    final baseUrl = normalizeServerUrl(raw);
    final generation = ++_pairingGeneration;
    setState(() {
      _pairingActive = true;
      _pairingStarting = true;
      _pairingError = null;
      _pairingStart = null;
      _urlError = null;
      _loginError = null;
    });
    final client = DevicePairingClient();
    try {
      final start = await client.start(baseUrl, deviceName: 'Datey Android');
      if (!mounted || generation != _pairingGeneration) return;
      setState(() {
        _pairingStarting = false;
        _pairingStart = start;
      });
      unawaited(_pollPairing(generation, baseUrl, start, client));
    } on DevicePairingException catch (e) {
      if (!mounted || generation != _pairingGeneration) return;
      setState(() {
        _pairingStarting = false;
        _pairingError = e.message;
      });
    } catch (_) {
      if (!mounted || generation != _pairingGeneration) return;
      setState(() {
        _pairingStarting = false;
        _pairingError = 'Could not start device pairing. Try again.';
      });
    }
  }

  Future<void> _pollPairing(
    int generation,
    String baseUrl,
    DevicePairingStart start,
    DevicePairingClient client,
  ) async {
    final deadline = DateTime.now().add(Duration(seconds: start.expiresIn));
    var delay = Duration(seconds: start.interval > 0 ? start.interval : 2);
    while (mounted && generation == _pairingGeneration) {
      final remaining = deadline.difference(DateTime.now());
      if (remaining <= Duration.zero) {
        _failPairing('This code has expired. Start again.');
        return;
      }
      await Future<void>.delayed(delay > remaining ? remaining : delay);
      if (!mounted || generation != _pairingGeneration) return;
      if (!DateTime.now().isBefore(deadline)) {
        _failPairing('This code has expired. Start again.');
        return;
      }
      DevicePairingPollResult result;
      try {
        result = await client.poll(baseUrl, start.deviceCode);
      } catch (_) {
        // Transient network/server problem: back off and keep waiting.
        final doubled = delay * 2;
        delay = doubled > const Duration(seconds: 15)
            ? const Duration(seconds: 15)
            : doubled;
        continue;
      }
      if (!mounted || generation != _pairingGeneration) return;
      if (result is DevicePairingApproved) {
        await _completePairing(generation, baseUrl, result);
        return;
      }
      if (result is DevicePairingPending) {
        delay = Duration(seconds: start.interval > 0 ? start.interval : 2);
        continue;
      }
      if (result is DevicePairingSlowDown) {
        final seconds = result.retryAfterSeconds > 0
            ? result.retryAfterSeconds
            : 5;
        delay = Duration(seconds: seconds);
        continue;
      }
      if (result is DevicePairingDenied) {
        _failPairing('Sign-in was cancelled on the approving device.');
        return;
      }
      if (result is DevicePairingExpired) {
        _failPairing('This code has expired. Start again.');
        return;
      }
      _failPairing('This sign-in request is no longer valid. Start again.');
      return;
    }
  }

  Future<void> _completePairing(
    int generation,
    String baseUrl,
    DevicePairingApproved approved,
  ) async {
    final ok = await ref
        .read(authStateProvider.notifier)
        .completeDevicePairing(baseUrl, approved.token, approved.csrf);
    if (!mounted || generation != _pairingGeneration) return;
    if (!ok) {
      _failPairing(
        'Signed in, but the session could not be verified. Try again.',
      );
      return;
    }
    _pairingGeneration++;
    setState(() {
      _pairingActive = false;
      _pairingStarting = false;
      _pairingStart = null;
      _pairingError = null;
    });
  }

  Future<void> _openPairingUri() async {
    final start = _pairingStart;
    if (start == null) return;
    final uri =
        Uri.tryParse(start.verificationUriComplete) ??
        Uri.tryParse(start.verificationUri);
    if (uri == null) {
      setState(() => _pairingError = 'The verification address is invalid.');
      return;
    }
    try {
      final opened = await DevicePairingClient.openBrowser(uri);
      if (!opened && mounted) {
        setState(
          () => _pairingError = 'Could not open the browser. Copy the address and open it manually.',
        );
      }
    } catch (_) {
      if (mounted) {
        setState(
          () => _pairingError = 'Could not open the browser. Copy the address and open it manually.',
        );
      }
    }
  }

  Future<void> _copyPairingCode() async {
    final start = _pairingStart;
    if (start == null) return;
    await Clipboard.setData(ClipboardData(text: start.displayCode));
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(
      const SnackBar(
        content: Text('Code copied'),
        duration: Duration(seconds: 2),
      ),
    );
  }

  Future<void> _oidcLogin() async {
    final raw = _urlCtrl.text.trim();
    final err = validateServerUrl(raw);
    if (err != null) {
      setState(() => _urlError = err);
      return;
    }
    final baseUrl = normalizeServerUrl(raw);
    setState(() {
      _loggingIn = true;
      _loginError = null;
      _urlError = null;
    });
    final storage = StorageService();
    String? session;
    try {
      await storage.setBaseUrl(baseUrl);
      if (!mounted) return;
      session = await OidcBrowserLogin.run(baseUrl: baseUrl, storage: storage);
    } on PlatformException catch (e) {
      if (!mounted) return;
      if (e.code == 'CANCELED') return;
      setState(() => _loginError = 'Single sign-on failed. Please try again.');
      return;
    } on OidcException catch (e) {
      if (!mounted) return;
      setState(() => _loginError = e.message);
      return;
    } on ApiException catch (e) {
      if (!mounted) return;
      setState(() => _loginError = e.message);
      return;
    } catch (_) {
      if (!mounted) return;
      setState(() => _loginError = 'Single sign-on failed. Please try again.');
      return;
    } finally {
      if (mounted) setState(() => _loggingIn = false);
    }
    if (!mounted) return;
    // The user backed out of the browser: return to the form silently.
    if (session.isEmpty) return;
    await storage.saveSession(session);
    final ok = await ref.read(authStateProvider.notifier).validateSession();
    if (!mounted) return;
    if (!ok) {
      setState(() => _loginError = 'Sign-in did not complete. Try again.');
    }
  }

  @override
  void dispose() {
    _pairingGeneration++;
    _oidcDebounce?.cancel();
    _urlCtrl.dispose();
    _userCtrl.dispose();
    _passCtrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Scaffold(
      body: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(24, 32, 24, 24),
          child: Form(
            key: _formKey,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                // Header
                Container(
                  width: 64,
                  height: 64,
                  decoration: BoxDecoration(
                    gradient: LinearGradient(
                      colors: [scheme.primary, scheme.tertiary],
                    ),
                    borderRadius: BorderRadius.circular(18),
                  ),
                  child: const Icon(
                    Icons.cake_rounded,
                    color: Colors.white,
                    size: 32,
                  ),
                ),
                const SizedBox(height: 20),
                Text(
                  'Welcome to Datey',
                  style: TextStyle(
                    fontSize: 28,
                    fontWeight: FontWeight.w900,
                    letterSpacing: -0.8,
                    color: scheme.onSurface,
                  ),
                ),
                const SizedBox(height: 8),
                Text(
                  'Never miss a birthday or anniversary. Sign in to your Datey server to get started.',
                  style: TextStyle(
                    fontSize: 15,
                    color: scheme.onSurfaceVariant,
                    height: 1.4,
                  ),
                ),
                const SizedBox(height: 32),
                // Server URL card
                Card(
                  child: Padding(
                    padding: const EdgeInsets.all(20),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Row(
                          children: [
                            Icon(
                              Icons.dns_rounded,
                              size: 18,
                              color: scheme.primary,
                            ),
                            const SizedBox(width: 8),
                            Text(
                              'Server URL',
                              style: TextStyle(
                                fontWeight: FontWeight.w700,
                                color: scheme.onSurface,
                              ),
                            ),
                          ],
                        ),
                        const SizedBox(height: 12),
                        TextFormField(
                          controller: _urlCtrl,
                          decoration: InputDecoration(
                            border: const OutlineInputBorder(),
                            prefixIcon: const Icon(Icons.link),
                            helperText: 'Use the default instance below, or enter another self-hosted Datey server.',
                            errorText: _urlError,
                            suffixIcon: _urlValid
                                ? Icon(
                                    Icons.check_circle,
                                    color: scheme.primary,
                                  )
                                : null,
                          ),
                          keyboardType: TextInputType.url,
                          autocorrect: false,
                          onChanged: _onUrlChanged,
                        ),
                        const SizedBox(height: 12),
                        SizedBox(
                          width: double.infinity,
                          child: OutlinedButton.icon(
                            onPressed: _testing ? null : _testConnection,
                            icon: _testing
                                ? const SizedBox(
                                    width: 16,
                                    height: 16,
                                    child: CircularProgressIndicator(
                                      strokeWidth: 2,
                                    ),
                                  )
                                : const Icon(Icons.wifi_tethering, size: 18),
                            label: Text(
                              _testing ? 'Testing…' : 'Test connection',
                            ),
                          ),
                        ),
                        if (_checkingOidc) ...[
                          const SizedBox(height: 8),
                          Row(
                            children: [
                              const SizedBox(
                                width: 16,
                                height: 16,
                                child: CircularProgressIndicator(
                                  strokeWidth: 2,
                                ),
                              ),
                              const SizedBox(width: 8),
                              Text(
                                'Checking sign-in options…',
                                style: TextStyle(
                                  fontSize: 12,
                                  color: scheme.onSurfaceVariant,
                                ),
                              ),
                            ],
                          ),
                        ],
                      ],
                    ),
                  ),
                ),
                const SizedBox(height: 20),
                // Login card
                Card(
                  child: Padding(
                    padding: const EdgeInsets.all(20),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          'Sign in',
                          style: TextStyle(
                            fontWeight: FontWeight.w700,
                            color: scheme.onSurface,
                          ),
                        ),
                        const SizedBox(height: 12),
                        TextFormField(
                          controller: _userCtrl,
                          decoration: const InputDecoration(
                            labelText: 'Username',
                            border: OutlineInputBorder(),
                            prefixIcon: Icon(Icons.person_outline),
                          ),
                          validator: (v) =>
                              v == null || v.trim().isEmpty ? 'Required' : null,
                          textInputAction: TextInputAction.next,
                        ),
                        const SizedBox(height: 12),
                        TextFormField(
                          controller: _passCtrl,
                          decoration: InputDecoration(
                            labelText: 'Password',
                            border: const OutlineInputBorder(),
                            prefixIcon: const Icon(Icons.lock_outline),
                            suffixIcon: IconButton(
                              icon: Icon(
                                _obscure
                                    ? Icons.visibility_off
                                    : Icons.visibility,
                              ),
                              onPressed: () =>
                                  setState(() => _obscure = !_obscure),
                            ),
                          ),
                          obscureText: _obscure,
                          validator: (v) =>
                              v == null || v.isEmpty ? 'Required' : null,
                          onFieldSubmitted: (_) => _login(),
                        ),
                        if (_loginError != null) ...[
                          const SizedBox(height: 12),
                          Container(
                            padding: const EdgeInsets.all(12),
                            decoration: BoxDecoration(
                              color: scheme.errorContainer,
                              borderRadius: BorderRadius.circular(12),
                            ),
                            child: Row(
                              children: [
                                Icon(
                                  Icons.error_outline,
                                  size: 18,
                                  color: scheme.onErrorContainer,
                                ),
                                const SizedBox(width: 8),
                                Expanded(
                                  child: Text(
                                    _loginError!,
                                    style: TextStyle(
                                      color: scheme.onErrorContainer,
                                      fontSize: 13,
                                    ),
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ],
                        const SizedBox(height: 16),
                        SizedBox(
                          width: double.infinity,
                          child: FilledButton(
                            onPressed: _loggingIn ? null : _login,
                            child: _loggingIn
                                ? const SizedBox(
                                    width: 20,
                                    height: 20,
                                    child: CircularProgressIndicator(
                                      strokeWidth: 2,
                                      color: Colors.white,
                                    ),
                                  )
                                : const Text('Sign in'),
                          ),
                        ),
                        if (!_pairingActive) ...[
                          const SizedBox(height: 12),
                          SizedBox(
                            width: double.infinity,
                            child: OutlinedButton.icon(
                              onPressed: _loggingIn ? null : _startPairing,
                              icon: const Icon(Icons.pin_outlined, size: 18),
                              label: const Text('Sign in with code'),
                            ),
                          ),
                        ],
                        if (_pairingActive) ...[
                          const SizedBox(height: 12),
                          _buildPairingCard(scheme),
                        ],
                        if (_demoEnabled) ...[
                          const SizedBox(height: 12),
                          Container(
                            padding: const EdgeInsets.all(12),
                            decoration: BoxDecoration(
                              color: scheme.secondaryContainer,
                              borderRadius: BorderRadius.circular(12),
                            ),
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Row(
                                  children: [
                                    Icon(
                                      Icons.auto_awesome,
                                      size: 18,
                                      color: scheme.onSecondaryContainer,
                                    ),
                                    const SizedBox(width: 8),
                                    Text(
                                      'Demo account',
                                      style: TextStyle(
                                        fontWeight: FontWeight.w700,
                                        color: scheme.onSecondaryContainer,
                                      ),
                                    ),
                                  ],
                                ),
                                const SizedBox(height: 6),
                                Text(
                                  'Shared demo account @$_demoHandle, password $_demoPassword. Anyone can use it.',
                                  style: TextStyle(
                                    fontSize: 13,
                                    color: scheme.onSecondaryContainer,
                                  ),
                                ),
                                const SizedBox(height: 6),
                                Row(
                                  crossAxisAlignment: CrossAxisAlignment.start,
                                  children: [
                                    Icon(
                                      Icons.info_outline,
                                      size: 14,
                                      color: scheme.onSecondaryContainer,
                                    ),
                                    const SizedBox(width: 6),
                                    Expanded(
                                      child: Text(
                                        'This is a public account — don’t enter personal information.',
                                        style: TextStyle(
                                          fontSize: 12,
                                          color: scheme.onSecondaryContainer,
                                        ),
                                      ),
                                    ),
                                  ],
                                ),
                                const SizedBox(height: 10),
                                SizedBox(
                                  width: double.infinity,
                                  child: FilledButton.tonalIcon(
                                    onPressed: _loggingIn ? null : _demoLogin,
                                    icon: const Icon(
                                      Icons.play_circle_outline,
                                      size: 18,
                                    ),
                                    label: const Text('Try the demo account'),
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ],
                        if (_oidcEnabled) ...[
                          const SizedBox(height: 12),
                          Row(
                            children: [
                              const Expanded(child: Divider()),
                              Padding(
                                padding: const EdgeInsets.symmetric(
                                  horizontal: 12,
                                ),
                                child: Text(
                                  'or',
                                  style: TextStyle(
                                    color: scheme.onSurfaceVariant,
                                  ),
                                ),
                              ),
                              const Expanded(child: Divider()),
                            ],
                          ),
                          const SizedBox(height: 12),
                          Text(
                            'Single sign-on is available on this server',
                            style: TextStyle(
                              fontSize: 13,
                              color: scheme.onSurfaceVariant,
                            ),
                          ),
                          const SizedBox(height: 8),
                          SizedBox(
                            width: double.infinity,
                            child: OutlinedButton.icon(
                              onPressed: _loggingIn ? null : _oidcLogin,
                              icon: const Icon(Icons.login, size: 18),
                              label: const Text('Continue with SSO'),
                            ),
                          ),
                        ],
                      ],
                    ),
                  ),
                ),
                const SizedBox(height: 16),
                Text(
                  'Your server URL and session are stored securely on this device.',
                  textAlign: TextAlign.center,
                  style: TextStyle(
                    fontSize: 12,
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _buildPairingCard(ColorScheme scheme) {
    final start = _pairingStart;
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: scheme.surfaceContainerHighest,
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (_pairingError != null) ...[
            Container(
              padding: const EdgeInsets.all(10),
              decoration: BoxDecoration(
                color: scheme.errorContainer,
                borderRadius: BorderRadius.circular(10),
              ),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Icon(
                    Icons.error_outline,
                    size: 18,
                    color: scheme.onErrorContainer,
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      _pairingError!,
                      style: TextStyle(
                        color: scheme.onErrorContainer,
                        fontSize: 13,
                      ),
                    ),
                  ),
                ],
              ),
            ),
            const SizedBox(height: 10),
          ],
          if (_pairingStarting) ...[
            Row(
              children: [
                const SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
                const SizedBox(width: 8),
                Text(
                  'Starting pairing…',
                  style: TextStyle(
                    fontSize: 13,
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              ],
            ),
            const SizedBox(height: 8),
            Align(
              alignment: Alignment.centerRight,
              child: TextButton.icon(
                onPressed: _cancelPairing,
                icon: const Icon(Icons.close, size: 18),
                label: const Text('Cancel'),
              ),
            ),
          ] else if (start != null) ...[
            Text(
              'Enter this code on a signed-in browser:',
              style: TextStyle(
                fontSize: 13,
                fontWeight: FontWeight.w600,
                color: scheme.onSurface,
              ),
            ),
            const SizedBox(height: 8),
            Center(
              child: SelectableText(
                start.displayCode,
                style: TextStyle(
                  fontSize: 32,
                  fontWeight: FontWeight.w800,
                  fontFamily: 'monospace',
                  letterSpacing: 4,
                  color: scheme.onSurface,
                ),
              ),
            ),
            const SizedBox(height: 8),
            Text(
              'On a signed-in phone or computer, open ${start.verificationUri} and enter this code.',
              style: TextStyle(
                fontSize: 12,
                color: scheme.onSurfaceVariant,
                height: 1.35,
              ),
            ),
            const SizedBox(height: 8),
            Row(
              children: [
                const SizedBox(
                  width: 14,
                  height: 14,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
                const SizedBox(width: 8),
                Text(
                  'Waiting for approval…',
                  style: TextStyle(
                    fontSize: 12,
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              ],
            ),
            const SizedBox(height: 10),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                OutlinedButton.icon(
                  onPressed: _openPairingUri,
                  icon: const Icon(Icons.open_in_browser, size: 18),
                  label: const Text('Open browser'),
                ),
                OutlinedButton.icon(
                  onPressed: _copyPairingCode,
                  icon: const Icon(Icons.copy, size: 18),
                  label: const Text('Copy code'),
                ),
                TextButton.icon(
                  onPressed: _cancelPairing,
                  icon: const Icon(Icons.close, size: 18),
                  label: const Text('Cancel'),
                ),
              ],
            ),
          ] else ...[
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                OutlinedButton.icon(
                  onPressed: _startPairing,
                  icon: const Icon(Icons.refresh, size: 18),
                  label: const Text('Try again'),
                ),
                TextButton.icon(
                  onPressed: _cancelPairing,
                  icon: const Icon(Icons.close, size: 18),
                  label: const Text('Cancel'),
                ),
              ],
            ),
          ],
        ],
      ),
    );
  }
}
