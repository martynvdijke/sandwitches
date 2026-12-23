import 'dart:async';

import 'package:cookie_jar/cookie_jar.dart';
import 'package:firebase_core/firebase_core.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'app.dart';
import 'core/config.dart';
import 'core/firebase_options.dart';
import 'core/providers.dart';
import 'core/storage.dart';
import 'src/telemetry/telemetry.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();

  // Firebase options are compiled in (google-services.json is never committed,
  // so release/F-Droid builds rely on DefaultFirebaseOptions). Failure still
  // leaves push off and the app boots.
  try {
    if (Firebase.apps.isEmpty) {
      await Firebase.initializeApp(options: DefaultFirebaseOptions.android);
    }
  } catch (e) {
    debugPrint('Firebase is not configured; push notifications are off: $e');
  }

  // Resolve the saved server URL before the first frame so no provider is ever
  // built (and no request issued) against kDefaultBaseUrl while a stored URL
  // exists. Failures fall back to onboarding behaviour.
  final storage = AppStorage();
  String? storedBaseUrl;
  try {
    final raw = (await storage.getBaseUrl())?.trim();
    if (raw != null && raw.isNotEmpty) {
      storedBaseUrl = raw.endsWith('/')
          ? raw.substring(0, raw.length - 1)
          : raw;
    }
  } catch (e) {
    debugPrint('Could not read saved server URL: $e');
  }

  // Cookies are kept in secure storage, not plaintext files in app-private
  // storage.
  final cookieJar = PersistCookieJar(storage: const SecureCookieStorage());

  // Telemetry reports to the instance the user actually talks to. Never blocks
  // the first frame.
  unawaited(
    Telemetry.instance.startFromServer(storedBaseUrl ?? kDefaultBaseUrl),
  );

  runApp(
    ProviderScope(
      overrides: [
        persistCookieJarProvider.overrideWithValue(cookieJar),
        baseUrlProvider.overrideWith((ref) => storedBaseUrl),
      ],
      child: const SandwitchesApp(),
    ),
  );
}
