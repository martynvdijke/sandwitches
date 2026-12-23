import 'package:firebase_core/firebase_core.dart' show FirebaseOptions;

/// Firebase configuration supplied at runtime rather than through
/// `google-services.json`, which is never committed: release builds (including
/// F-Droid) must not bundle project-specific credentials.
///
/// Values belong to Firebase project `apps-c1341`.
class DefaultFirebaseOptions {
  static const FirebaseOptions android = FirebaseOptions(
    apiKey: 'AIzaSyAopc9T34HjP_Y4aveg4Mij-ZaFOE0hndM',
    appId: '1:1042903989286:android:876d140e74f27a282bbae7',
    messagingSenderId: '1042903989286',
    projectId: 'apps-c1341',
    storageBucket: 'apps-c1341.firebasestorage.app',
  );
}
