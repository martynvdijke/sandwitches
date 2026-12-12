import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:package_info_plus/package_info_plus.dart';
import 'package:sandwitches/features/settings/version_label.dart';

void main() {
  testWidgets('shows the installed version and build number', (tester) async {
    PackageInfo.setMockInitialValues(
      appName: 'Sandwitches',
      packageName: 'xyz.vandijke.sandwitches',
      version: '3.21.4',
      buildNumber: '898',
      buildSignature: '',
    );

    await tester.pumpWidget(
      const MaterialApp(home: Scaffold(body: VersionLabel())),
    );
    await tester.pumpAndSettle();

    expect(find.text('Version 3.21.4 (898)'), findsOneWidget);
  });
}
