import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:package_info_plus/package_info_plus.dart';
import 'package:datey/widgets/app_version_label.dart';

void main() {
  Widget host(Widget child) => MaterialApp(home: Scaffold(body: child));

  setUp(() {
    PackageInfo.setMockInitialValues(
      appName: 'Datey',
      packageName: 'xyz.vandijke.datey',
      version: '1.61.22',
      buildNumber: '1061022',
      buildSignature: '',
    );
  });

  testWidgets('shows the version and build number from package info', (tester) async {
    await tester.pumpWidget(host(const AppVersionLabel()));
    await tester.pumpAndSettle();

    expect(find.text('Version 1.61.22 (1061022)'), findsOneWidget);

    final semantics = tester.getSemantics(find.text('Version 1.61.22 (1061022)'));
    expect(semantics.label, 'App Version 1.61.22 (1061022)');
  });

  testWidgets('renders nothing until the version is known', (tester) async {
    await tester.pumpWidget(host(const AppVersionLabel()));

    // First frame: the future has not resolved yet.
    expect(find.byType(Text), findsNothing);
    expect(find.byType(CircularProgressIndicator), findsNothing);

    await tester.pumpAndSettle();
    expect(find.text('Version 1.61.22 (1061022)'), findsOneWidget);
  });
}
