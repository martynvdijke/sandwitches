import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:dio/dio.dart';
import 'package:dio_cookie_manager/dio_cookie_manager.dart';
import 'package:flutter_web_auth_2/flutter_web_auth_2.dart';
import 'package:url_launcher/url_launcher.dart';

import '../../core/config.dart';
import '../../core/device_pairing.dart';
import '../../core/notifications.dart';
import '../../core/providers.dart';

class LoginScreen extends ConsumerStatefulWidget {
  const LoginScreen({super.key});
  @override
  ConsumerState<LoginScreen> createState() => _LoginState();
}

class _LoginState extends ConsumerState<LoginScreen> {
  final userCtrl = TextEditingController();
  final passCtrl = TextEditingController();
  bool loading = false;
  String? error;
  bool oidcLoading = false;
  DemoLoginConfig? _demo;
  bool _pairingOpen = false;
  bool _pairingStarting = false;
  PairingStart? _pairing;
  String? _pairingError;
  int _pairingGen = 0;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _loadDemoConfig());
  }

  Future<void> _loadDemoConfig() async {
    try {
      final cfg = await ref.read(repositoryProvider).fetchAuthConfig();
      if (!mounted) return;
      setState(() => _demo = cfg);
    } catch (_) {
      // Demo login is optional; ignore failures.
    }
  }

  Future<void> _useDemo(DemoLoginConfig demo) async {
    userCtrl.text = demo.username;
    passCtrl.text = demo.password;
    await doLogin();
  }

  /// Called once the server accepted the session: remember the server the
  /// session belongs to and register this device for push (best effort).
  void _onLoggedIn(String base) {
    ref.read(baseUrlProvider.notifier).state = base;
    // Fire and forget: push registration must never delay navigation.
    NotificationService.instance.syncToken();
    if (mounted) context.go('/');
  }

  Future<void> doLogin() async {
    final base =
        ref.read(baseUrlProvider) ??
        await ref.read(storageProvider).getBaseUrl() ??
        kDefaultBaseUrl;
    if (base.isEmpty) {
      setState(() => error = 'No server URL configured');
      return;
    }
    setState(() => loading = true);
    try {
      final dio = Dio(
        BaseOptions(
          baseUrl: base.endsWith('/')
              ? base.substring(0, base.length - 1)
              : base,
          followRedirects: false,
          validateStatus: (s) => s != null && s < 500,
          connectTimeout: const Duration(seconds: 10),
          receiveTimeout: const Duration(seconds: 10),
        ),
      );
      final jar = ref.read(persistCookieJarProvider);
      dio.interceptors.add(CookieManager(jar));
      final r = await dio.post(
        '$base/login',
        data: {'username': userCtrl.text.trim(), 'password': passCtrl.text},
        options: Options(
          contentType: Headers.formUrlEncodedContentType,
          followRedirects: false,
          validateStatus: (s) => s != null && s < 500,
        ),
      );
      // success if 302 redirect or 200 with cookie?
      if (r.statusCode != null && r.statusCode! >= 300 && r.statusCode! < 400) {
        _onLoggedIn(base);
      } else if (r.statusCode == 200) {
        // check if login failed: server re-renders login HTML -> likely no session
        // Try fetching /api/v1/me
        try {
          final me = await dio.get('$base/api/v1/me');
          if (me.statusCode == 200) {
            _onLoggedIn(base);
          } else {
            setState(() => error = 'Invalid credentials');
          }
        } catch (_) {
          setState(() => error = 'Invalid credentials');
        }
      } else {
        setState(() => error = 'Login failed (${r.statusCode})');
      }
    } catch (e) {
      setState(() => error = 'Login error: $e');
    } finally {
      if (mounted) setState(() => loading = false);
    }
  }

  Future<void> doOidc() async {
    final baseRaw =
        ref.read(baseUrlProvider) ??
        await ref.read(storageProvider).getBaseUrl() ??
        kDefaultBaseUrl;
    final base = baseRaw.endsWith('/')
        ? baseRaw.substring(0, baseRaw.length - 1)
        : baseRaw;
    if (base.isEmpty) {
      setState(() => error = 'No server URL');
      return;
    }
    setState(() => oidcLoading = true);
    try {
      const callbackScheme = 'sandwitches';
      final result = await FlutterWebAuth2.authenticate(
        url: '$base/login/oidc?mobile=1',
        callbackUrlScheme: callbackScheme,
      );
      final callback = Uri.parse(result);
      if (callback.scheme != callbackScheme || callback.host != 'auth') {
        setState(() => error = 'OIDC login returned an unexpected response');
        return;
      }
      final oidcError = callback.queryParameters['error'];
      if (oidcError != null && oidcError.isNotEmpty) {
        setState(() => error = _oidcErrorMessage(oidcError));
        return;
      }
      final code = callback.queryParameters['code'];
      if (code == null || code.isEmpty) {
        setState(() => error = 'OIDC login did not return a code');
        return;
      }
      final dio = ref.read(dioProvider);
      final exchange = await dio.post(
        '$base/api/auth/mobile/exchange',
        data: {'code': code},
        options: Options(
          contentType: Headers.jsonContentType,
          followRedirects: false,
        ),
      );
      if (exchange.statusCode != 200) {
        setState(() => error = 'OIDC login could not be completed');
        return;
      }
      final me = await dio.get('$base/api/v1/me');
      if (me.statusCode == 200) {
        _onLoggedIn(base);
      } else {
        setState(() => error = 'OIDC login failed');
      }
    } on PlatformException catch (e) {
      if (e.code != 'CANCELED') {
        setState(() => error = 'OIDC login failed. Please try again.');
      }
    } catch (_) {
      setState(() => error = 'OIDC login failed. Please try again.');
    } finally {
      if (mounted) setState(() => oidcLoading = false);
    }
  }

  String _oidcErrorMessage(String code) {
    switch (code) {
      case 'oidc_expired':
        return 'OIDC login expired. Please try again.';
      case 'oidc_state':
      case 'oidc_nonce':
        return 'OIDC login could not be verified. Please try again.';
      case 'oidc_email':
        return 'Your OIDC account needs a verified email address.';
      case 'oidc_handoff':
        return 'OIDC login could not be handed to the app. Please try again.';
      default:
        return 'OIDC login failed ($code)';
    }
  }

  Future<void> logout() async {
    await NotificationService.instance.unregisterToken();
    await ref.read(storageProvider).clearAuth();
    await ref.read(persistCookieJarProvider).deleteAll();
    if (mounted) context.go('/login');
  }

  String _trimBase(String raw) =>
      raw.endsWith('/') ? raw.substring(0, raw.length - 1) : raw;

  Future<String> _currentBase() async {
    final raw =
        ref.read(baseUrlProvider) ??
        await ref.read(storageProvider).getBaseUrl() ??
        kDefaultBaseUrl;
    return _trimBase(raw.trim());
  }

  void _openPairing() {
    setState(() => _pairingOpen = true);
    _startPairing();
  }

  void _cancelPairing() {
    _pairingGen++;
    if (!mounted) return;
    setState(() {
      _pairingOpen = false;
      _pairingStarting = false;
      _pairing = null;
      _pairingError = null;
    });
  }

  Future<void> _startPairing() async {
    final gen = ++_pairingGen;
    setState(() {
      _pairingStarting = true;
      _pairing = null;
      _pairingError = null;
    });
    final base = await _currentBase();
    if (!mounted || gen != _pairingGen) return;
    if (base.isEmpty) {
      setState(() {
        _pairingStarting = false;
        _pairingError = 'No server URL configured';
      });
      return;
    }
    final client = DevicePairingClient(ref.read(dioProvider), base);
    try {
      final start = await client.start(deviceName: 'Sandwitches Android');
      if (!mounted || gen != _pairingGen) return;
      setState(() {
        _pairingStarting = false;
        _pairing = start;
      });
      unawaited(_pollPairing(client, base, start, gen));
    } on PairingException catch (e) {
      if (!mounted || gen != _pairingGen) return;
      setState(() {
        _pairingStarting = false;
        _pairingError = e.message;
      });
    } catch (_) {
      if (!mounted || gen != _pairingGen) return;
      setState(() {
        _pairingStarting = false;
        _pairingError = 'Could not start signing in with a code. Try again.';
      });
    }
  }

  Future<void> _pollPairing(
    DevicePairingClient client,
    String base,
    PairingStart start,
    int gen,
  ) async {
    final deadline = DateTime.now().add(Duration(seconds: start.expiresIn));
    var interval = Duration(seconds: start.interval);
    while (mounted && gen == _pairingGen) {
      if (!DateTime.now().isBefore(deadline)) {
        _failPairing(
          'The sign-in code expired. Start again to get a new code.',
        );
        return;
      }
      await Future<void>.delayed(interval);
      if (!mounted || gen != _pairingGen) return;
      try {
        final result = await client.poll(start.deviceCode);
        if (!mounted || gen != _pairingGen) return;
        if (result is PairingApproved) {
          await _completePairing(base, gen);
          return;
        }
        if (result is PairingSlowDown) {
          interval += const Duration(seconds: 5);
          continue;
        }
        if (result is PairingFailure) {
          _failPairing(pairingErrorMessage(result.code, result.description));
          return;
        }
      } catch (_) {
        // Transient network failure: retry with a small backoff until deadline.
        interval = Duration(seconds: (interval.inSeconds + 2).clamp(2, 10));
      }
    }
  }

  Future<void> _completePairing(String base, int gen) async {
    bool signedIn = false;
    try {
      final me = await ref.read(dioProvider).get('$base/api/v1/me');
      signedIn = me.statusCode == 200;
    } catch (_) {
      signedIn = false;
    }
    if (!mounted || gen != _pairingGen) return;
    if (!signedIn) {
      _failPairing(
        'The server did not accept the new session. Please try again.',
      );
      return;
    }
    setState(() {
      _pairingOpen = false;
      _pairingStarting = false;
      _pairing = null;
      _pairingError = null;
    });
    _onLoggedIn(base);
  }

  void _failPairing(String message) {
    if (!mounted) return;
    _pairingGen++;
    setState(() {
      _pairingStarting = false;
      _pairing = null;
      _pairingError = message;
    });
  }

  Future<void> _openPairingBrowser(PairingStart start) async {
    final target = Uri.tryParse(start.verificationUriComplete);
    if (target == null) return;
    try {
      await launchUrl(target, mode: LaunchMode.externalApplication);
    } catch (_) {
      if (!mounted) return;
      setState(
        () => _pairingError =
            'Could not open the browser. Visit ${start.verificationUri} and enter the code.',
      );
    }
  }

  Future<void> _copyPairingCode(PairingStart start) async {
    await Clipboard.setData(ClipboardData(text: start.userCode));
    if (!mounted) return;
    ScaffoldMessenger.of(context)
        .showSnackBar(const SnackBar(content: Text('Code copied')));
  }

  @override
  Widget build(BuildContext context) {
    final base = ref.watch(baseUrlProvider);
    return Scaffold(
      appBar: AppBar(title: const Text('Login')),
      body: Padding(
        padding: const EdgeInsets.all(16),
        child: ListView(
          children: [
            if (base != null)
              Text(
                'Server: $base',
                style: Theme.of(context).textTheme.bodySmall,
              ),
            TextButton(
              onPressed: () => context.go('/onboarding'),
              child: const Text('Change server URL'),
            ),
            const SizedBox(height: 12),
            TextField(
              controller: userCtrl,
              decoration: const InputDecoration(
                labelText: 'Username',
                border: OutlineInputBorder(),
              ),
            ),
            const SizedBox(height: 12),
            TextField(
              controller: passCtrl,
              obscureText: true,
              decoration: const InputDecoration(
                labelText: 'Password',
                border: OutlineInputBorder(),
              ),
            ),
            if (error != null)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(error!, style: const TextStyle(color: Colors.red)),
              ),
            const SizedBox(height: 12),
            ElevatedButton(
              onPressed: loading ? null : doLogin,
              child: loading
                  ? const SizedBox(
                      height: 20,
                      width: 20,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Text('Login'),
            ),
            if (_demo != null &&
                _demo!.enabled &&
                _demo!.username.isNotEmpty) ...[
              const SizedBox(height: 8),
              OutlinedButton.icon(
                onPressed: (loading || oidcLoading)
                    ? null
                    : () => _useDemo(_demo!),
                icon: const Icon(Icons.person_outline, size: 18),
                label: const Text('Try the demo account'),
              ),
              Padding(
                padding: const EdgeInsets.only(top: 4),
                child: Text(
                  'Shared account @${_demo!.username} with password ${_demo!.password}. Anyone can use it.',
                  style: Theme.of(context).textTheme.bodySmall,
                  textAlign: TextAlign.center,
                ),
              ),
            ],
            const SizedBox(height: 12),
            OutlinedButton(
              onPressed: oidcLoading ? null : doOidc,
              child: oidcLoading
                  ? const SizedBox(
                      height: 20,
                      width: 20,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Text('Login with OIDC'),
            ),
            const SizedBox(height: 12),
            OutlinedButton.icon(
              onPressed: (loading || oidcLoading)
                  ? null
                  : (_pairingOpen ? _cancelPairing : _openPairing),
              icon: const Icon(Icons.tv, size: 18),
              label: Text(
                _pairingOpen ? 'Hide code sign-in' : 'Sign in with code',
              ),
            ),
            if (_pairingOpen) ...[
              const SizedBox(height: 12),
              Card(
                margin: EdgeInsets.zero,
                child: Padding(
                  padding: const EdgeInsets.all(12),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      Text(
                        'Pair this device',
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                      const SizedBox(height: 8),
                      if (_pairingStarting)
                        const Center(
                          child: Padding(
                            padding: EdgeInsets.all(12),
                            child: CircularProgressIndicator(),
                          ),
                        ),
                      if (_pairing != null) ...[
                        Text(
                          'On a signed-in phone or computer, open ${_pairing!.verificationUri} and enter this code:',
                        ),
                        const SizedBox(height: 12),
                        SelectableText(
                          _pairing!.displayCode,
                          textAlign: TextAlign.center,
                          style: const TextStyle(
                            fontFamily: 'monospace',
                            fontSize: 32,
                            fontWeight: FontWeight.bold,
                            letterSpacing: 4,
                          ),
                        ),
                        const SizedBox(height: 8),
                        Text(
                          'Waiting for approval…',
                          textAlign: TextAlign.center,
                          style: Theme.of(context).textTheme.bodySmall,
                        ),
                        const SizedBox(height: 8),
                        OutlinedButton.icon(
                          onPressed: () => _openPairingBrowser(_pairing!),
                          icon: const Icon(Icons.open_in_browser, size: 18),
                          label: const Text('Open browser'),
                        ),
                        const SizedBox(height: 8),
                        OutlinedButton.icon(
                          onPressed: () => _copyPairingCode(_pairing!),
                          icon: const Icon(Icons.copy, size: 18),
                          label: const Text('Copy code'),
                        ),
                      ],
                      if (_pairingError != null)
                        Padding(
                          padding: const EdgeInsets.only(top: 8),
                          child: Text(
                            _pairingError!,
                            style: const TextStyle(color: Colors.red),
                          ),
                        ),
                      const SizedBox(height: 8),
                      TextButton(
                        onPressed: _cancelPairing,
                        child: const Text('Cancel'),
                      ),
                    ],
                  ),
                ),
              ),
            ],
            const SizedBox(height: 12),
            TextButton(
              onPressed: logout,
              child: const Text('Clear session (logout)'),
            ),
          ],
        ),
      ),
    );
  }
}
