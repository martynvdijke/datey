import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:datey/screens/onboarding_screen.dart';
import 'package:datey/services/api_client.dart';
import 'package:datey/services/device_pairing.dart';
import 'package:datey/services/oidc_browser_login.dart';
import 'package:datey/services/storage_service.dart';

Future<void> _pumpOnboarding(WidgetTester tester) async {
  await tester.pumpWidget(
    const ProviderScope(child: MaterialApp(home: OnboardingScreen())),
  );
  // Let the async stored-URL lookup and the OIDC probe complete.
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 100));
}

void main() {
  testWidgets('Onboarding prefills the default server URL on first run', (
    tester,
  ) async {
    FlutterSecureStorage.setMockInitialValues({});
    await _pumpOnboarding(tester);

    final urlField = tester.widget<TextFormField>(
      find.byType(TextFormField).first,
    );
    expect(urlField.controller?.text, defaultBaseUrl);
    expect(
      find.text(
        'Use the default instance below, or enter another self-hosted Datey server.',
      ),
      findsOneWidget,
    );
    // SSO is not offered until a valid server reports that it is enabled.
    expect(find.text('Continue with SSO'), findsNothing);
  });

  testWidgets('Onboarding keeps a previously saved server URL', (tester) async {
    const savedUrl = 'https://birthdays.example.com';
    FlutterSecureStorage.setMockInitialValues({'datey_base_url': savedUrl});
    await _pumpOnboarding(tester);

    final urlField = tester.widget<TextFormField>(
      find.byType(TextFormField).first,
    );
    expect(urlField.controller?.text, savedUrl);
  });

  testWidgets('Onboarding shows server URL and sign in fields', (tester) async {
    FlutterSecureStorage.setMockInitialValues({});
    await _pumpOnboarding(tester);

    expect(find.text('Welcome to Datey'), findsOneWidget);
    expect(find.text('Server URL'), findsOneWidget);
    expect(find.text('Sign in'), findsWidgets);
    expect(find.text('Username'), findsOneWidget);
    expect(find.text('Password'), findsOneWidget);
    expect(find.text('Test connection'), findsOneWidget);
  });

  testWidgets('Onboarding validates empty server URL on login', (tester) async {
    FlutterSecureStorage.setMockInitialValues({});
    await _pumpOnboarding(tester);

    await tester.enterText(find.byType(TextFormField).first, '');
    final signInBtn = find.widgetWithText(FilledButton, 'Sign in');
    expect(signInBtn, findsOneWidget);
    await tester.ensureVisible(signInBtn);
    await tester.pumpAndSettle();
    await tester.tap(signInBtn);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.textContaining('Enter your server URL'), findsOneWidget);
  });

  testWidgets('Onboarding hides the demo account when disabled', (
    tester,
  ) async {
    ApiClient.authConfigProbeOverride = (_) async => {
      'demo': {'enabled': false},
    };
    addTearDown(() => ApiClient.authConfigProbeOverride = null);
    FlutterSecureStorage.setMockInitialValues({});
    await _pumpOnboarding(tester);

    expect(find.text('Try the demo account'), findsNothing);
  });

  testWidgets('Onboarding hides the demo account when the probe fails', (
    tester,
  ) async {
    ApiClient.authConfigProbeOverride = (_) async => null;
    addTearDown(() => ApiClient.authConfigProbeOverride = null);
    FlutterSecureStorage.setMockInitialValues({});
    await _pumpOnboarding(tester);

    expect(find.text('Try the demo account'), findsNothing);
  });

  testWidgets('Onboarding shows the demo account with its public credentials', (
    tester,
  ) async {
    ApiClient.authConfigProbeOverride = (_) async => {
      'demo': {'enabled': true, 'handle': 'demo', 'password': 'demo'},
    };
    addTearDown(() => ApiClient.authConfigProbeOverride = null);
    FlutterSecureStorage.setMockInitialValues({});
    await _pumpOnboarding(tester);

    expect(find.text('Try the demo account'), findsOneWidget);
    expect(
      find.text('Shared demo account @demo, password demo. Anyone can use it.'),
      findsOneWidget,
    );
    expect(find.textContaining('public account'), findsOneWidget);
  });

  testWidgets(
    'Continue with SSO opens the mobile OIDC login in the system browser',
    (tester) async {
      ApiClient.oidcStatusProbeOverride = (_) async => true;
      ApiClient.authConfigProbeOverride = (_) async => {
        'demo': {'enabled': false},
      };
      addTearDown(() {
        ApiClient.oidcStatusProbeOverride = null;
        ApiClient.authConfigProbeOverride = null;
        OidcBrowserLogin.authenticateOverride = null;
      });
      String? openedUrl;
      String? openedScheme;
      OidcBrowserLogin.authenticateOverride =
          ({required String url, required String callbackUrlScheme}) async {
            openedUrl = url;
            openedScheme = callbackUrlScheme;
            return 'datey://auth?error=missing%20state%20cookie';
          };
      FlutterSecureStorage.setMockInitialValues({});
      await _pumpOnboarding(tester);

      final ssoButton = find.widgetWithText(
        OutlinedButton,
        'Continue with SSO',
      );
      expect(ssoButton, findsOneWidget);
      await tester.ensureVisible(ssoButton);
      await tester.pumpAndSettle();
      await tester.tap(ssoButton);
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 100));

      expect(
        openedUrl,
        'https://datey.vandijke.xyz/api/auth/oidc/login?mobile=1',
      );
      expect(openedScheme, 'datey');
      expect(find.textContaining('missing state cookie'), findsOneWidget);
    },
  );

  testWidgets(
    'Sign in with code shows the 6-character code and pairing actions',
    (tester) async {
      ApiClient.oidcStatusProbeOverride = (_) async => false;
      ApiClient.authConfigProbeOverride = (_) async => {
        'demo': {'enabled': false},
      };
      addTearDown(() {
        ApiClient.oidcStatusProbeOverride = null;
        ApiClient.authConfigProbeOverride = null;
        DevicePairingClient.startOverride = null;
        DevicePairingClient.pollOverride = null;
        DevicePairingClient.openBrowserOverride = null;
      });
      String? startedUrl;
      String? startedDeviceName;
      Uri? openedUri;
      DevicePairingClient.startOverride = (url, {deviceName}) async {
        startedUrl = url;
        startedDeviceName = deviceName;
        return const DevicePairingStart(
          deviceCode: 'device-code',
          userCode: 'K7M4QX',
          verificationUri: 'https://datey.vandijke.xyz/auth/device',
          verificationUriComplete:
              'https://datey.vandijke.xyz/auth/device?code=K7M4QX',
          expiresIn: 600,
          interval: 2,
        );
      };
      DevicePairingClient.pollOverride = (url, code) async =>
          const DevicePairingPending();
      DevicePairingClient.openBrowserOverride = (uri) async {
        openedUri = uri;
        return true;
      };
      FlutterSecureStorage.setMockInitialValues({});
      await _pumpOnboarding(tester);

      final codeButton = find.widgetWithText(
        OutlinedButton,
        'Sign in with code',
      );
      expect(codeButton, findsOneWidget);
      await tester.ensureVisible(codeButton);
      await tester.pumpAndSettle();
      await tester.tap(codeButton);
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 10));

      expect(startedUrl, 'https://datey.vandijke.xyz');
      expect(startedDeviceName, 'Datey Android');
      expect(find.text('K7M-4QX'), findsOneWidget);
      expect(
        find.textContaining('https://datey.vandijke.xyz/auth/device'),
        findsOneWidget,
      );
      expect(
        find.widgetWithText(OutlinedButton, 'Open browser'),
        findsOneWidget,
      );
      expect(find.widgetWithText(OutlinedButton, 'Copy code'), findsOneWidget);
      expect(find.widgetWithText(TextButton, 'Cancel'), findsOneWidget);

      final openButton = find.widgetWithText(OutlinedButton, 'Open browser');
      await tester.ensureVisible(openButton);
      await tester.pump(const Duration(milliseconds: 200));
      await tester.tap(openButton);
      await tester.pump();
      expect(
        openedUri.toString(),
        'https://datey.vandijke.xyz/auth/device?code=K7M4QX',
      );

      final cancelButton = find.widgetWithText(TextButton, 'Cancel');
      await tester.ensureVisible(cancelButton);
      await tester.pump(const Duration(milliseconds: 200));
      await tester.tap(cancelButton);
      await tester.pump();
      expect(find.text('K7M-4QX'), findsNothing);
      expect(
        find.widgetWithText(OutlinedButton, 'Sign in with code'),
        findsOneWidget,
      );
      // Drain the cancelled poll delay.
      await tester.pump(const Duration(seconds: 3));
    },
  );

  testWidgets('Pairing terminal states show an error and allow retrying', (
    tester,
  ) async {
    ApiClient.oidcStatusProbeOverride = (_) async => false;
    ApiClient.authConfigProbeOverride = (_) async => {
      'demo': {'enabled': false},
    };
    addTearDown(() {
      ApiClient.oidcStatusProbeOverride = null;
      ApiClient.authConfigProbeOverride = null;
      DevicePairingClient.startOverride = null;
      DevicePairingClient.pollOverride = null;
    });
    DevicePairingClient.startOverride = (url, {deviceName}) async =>
        const DevicePairingStart(
          deviceCode: 'device-code',
          userCode: 'K7M4QX',
          verificationUri: 'https://datey.vandijke.xyz/auth/device',
          verificationUriComplete:
              'https://datey.vandijke.xyz/auth/device?code=K7M4QX',
          expiresIn: 600,
          interval: 2,
        );
    DevicePairingClient.pollOverride = (url, code) async =>
        const DevicePairingExpired();
    FlutterSecureStorage.setMockInitialValues({});
    await _pumpOnboarding(tester);

    final codeButton = find.widgetWithText(OutlinedButton, 'Sign in with code');
    await tester.ensureVisible(codeButton);
    await tester.pumpAndSettle();
    await tester.tap(codeButton);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 10));
    expect(find.text('K7M-4QX'), findsOneWidget);

    await tester.pump(const Duration(seconds: 2));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 10));
    expect(find.textContaining('This code has expired'), findsOneWidget);
    expect(find.widgetWithText(OutlinedButton, 'Try again'), findsOneWidget);
    final cancelButton = find.widgetWithText(TextButton, 'Cancel');
    await tester.ensureVisible(cancelButton);
    await tester.pump(const Duration(milliseconds: 200));
    await tester.tap(cancelButton);
    await tester.pump();
    expect(find.textContaining('This code has expired'), findsNothing);
  });
}
