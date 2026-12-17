import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

void main() {
  final manifest =
      File('android/app/src/main/AndroidManifest.xml').readAsStringSync();
  final gradle = File('android/app/build.gradle.kts').readAsStringSync();

  test('manifest grants INTERNET', () {
    expect(manifest, contains('android.permission.INTERNET'));
  });

  test('manifest blocks cleartext HTTP in release builds', () {
    expect(manifest, contains('android:usesCleartextTraffic="false"'));
    expect(manifest, isNot(contains('android:usesCleartextTraffic="true"')));
  });

  test('debug manifest permits self-hosted LAN HTTP during development', () {
    final debugManifest =
        File('android/app/src/debug/AndroidManifest.xml').readAsStringSync();
    expect(debugManifest, contains('android:usesCleartextTraffic="true"'));
    expect(debugManifest, contains('tools:replace="android:usesCleartextTraffic"'));
  });

  test('manifest excludes app data from backups and device transfers', () {
    expect(manifest, contains('android:allowBackup="false"'));
    expect(manifest, contains('android:fullBackupContent="false"'));
    expect(manifest, contains('android:dataExtractionRules="@xml/data_extraction_rules"'));
    final rules = File(
      'android/app/src/main/res/xml/data_extraction_rules.xml',
    ).readAsStringSync();
    expect(rules, contains('<cloud-backup>'));
    expect(rules, contains('<device-transfer>'));
    expect(rules, contains('domain="sharedpref"'));
  });

  test('manifest declares a round launcher icon', () {
    expect(manifest, contains('android:roundIcon="@mipmap/ic_launcher_round"'));
  });

  test('adaptive launcher icon uses vector background, foreground and monochrome layers', () {
    final adaptive = File(
      'android/app/src/main/res/mipmap-anydpi-v26/ic_launcher.xml',
    ).readAsStringSync();
    expect(adaptive, contains('@drawable/ic_launcher_background'));
    expect(adaptive, contains('@drawable/ic_launcher_foreground'));
    expect(adaptive, contains('@drawable/ic_launcher_monochrome'));

    for (final layer in [
      'ic_launcher_background',
      'ic_launcher_foreground',
      'ic_launcher_monochrome',
    ]) {
      expect(
        File('android/app/src/main/res/drawable/$layer.xml').existsSync(),
        isTrue,
      );
    }

    for (final density in ['mdpi', 'hdpi', 'xhdpi', 'xxhdpi', 'xxxhdpi']) {
      final dir = 'android/app/src/main/res/mipmap-$density';
      expect(File('$dir/ic_launcher.png').existsSync(), isTrue);
      expect(File('$dir/ic_launcher_round.png').existsSync(), isTrue);
    }
  });

  test('main activity uses an empty task affinity for the auth callback', () {
    final mainActivityStart = manifest.indexOf('android:name=".MainActivity"');
    final callbackStart = manifest.indexOf('CallbackActivity');
    expect(mainActivityStart, greaterThanOrEqualTo(0));
    final mainActivityTag = manifest.substring(mainActivityStart, callbackStart);
    expect(mainActivityTag, contains('android:taskAffinity=""'));
  });

  test('manifest registers the system-browser OIDC callback activity', () {
    expect(
      manifest,
      contains('android:name="com.linusu.flutter_web_auth_2.CallbackActivity"'),
    );
    expect(manifest, contains('android:exported="true"'));
    expect(manifest, contains('android:scheme="datey"'));
    expect(manifest, contains('android:host="auth"'));
    expect(manifest, contains('android.intent.action.VIEW'));
    expect(manifest, contains('android.intent.category.BROWSABLE'));
  });

  test('release build wires key.properties signing with a debug fallback', () {
    expect(gradle, contains('key.properties'));
    expect(gradle, contains('releaseSigningConfig'));
    expect(gradle, contains('signingConfigs.getByName("debug")'));
  });
}
