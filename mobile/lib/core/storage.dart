import 'package:cookie_jar/cookie_jar.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';

/// Every cookie-jar entry is stored under this prefix in secure storage so the
/// jar never collides with the app's other keys and can be cleared atomically.
const String _cookieKeyPrefix = 'cookie:';

Future<void> _deleteAllSecureCookies(FlutterSecureStorage s) async {
  final all = await s.readAll();
  for (final key in all.keys.where((k) => k.startsWith(_cookieKeyPrefix))) {
    await s.delete(key: key);
  }
}

/// [Storage] adapter that keeps the cookie jar in encrypted platform storage
/// (Android Keystore-backed EncryptedSharedPreferences) instead of plaintext
/// JSON files in app-private storage.
class SecureCookieStorage implements Storage {
  const SecureCookieStorage([this._s = const FlutterSecureStorage()]);

  final FlutterSecureStorage _s;

  String _key(String key) => '$_cookieKeyPrefix$key';

  @override
  Future<void> init(bool persistSession, bool ignoreExpires) async {}

  @override
  Future<String?> read(String key) => _s.read(key: _key(key));

  @override
  Future<void> write(String key, String value) =>
      _s.write(key: _key(key), value: value);

  @override
  Future<void> delete(String key) => _s.delete(key: _key(key));

  @override
  Future<void> deleteAll(List<String> keys) async {
    for (final key in keys) {
      await _s.delete(key: _key(key));
    }
    // Also drop anything the jar no longer tracks (e.g. stale hosts).
    await _deleteAllSecureCookies(_s);
  }
}

class AppStorage {
  static const _kBaseUrl = 'base_url';
  static const _kTheme = 'theme_mode';
  final FlutterSecureStorage _s = const FlutterSecureStorage();
  Future<String?> getBaseUrl() => _s.read(key: _kBaseUrl);
  Future<void> setBaseUrl(String v) => _s.write(key: _kBaseUrl, value: v);
  Future<String?> getTheme() => _s.read(key: _kTheme);
  Future<void> setTheme(String v) => _s.write(key: _kTheme, value: v);
  Future<void> clearAll() => _s.deleteAll();
  Future<void> clearAuth() => _deleteAllSecureCookies(_s);
}
