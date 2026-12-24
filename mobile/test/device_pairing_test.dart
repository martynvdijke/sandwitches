import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:sandwitches/core/device_pairing.dart';
import 'package:sandwitches/core/providers.dart';
import 'package:sandwitches/features/auth/login_screen.dart';

class _FakeAdapter implements HttpClientAdapter {
  _FakeAdapter(this.handler);

  final ResponseBody Function(RequestOptions options) handler;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    return handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _json(int status, Object body) {
  return ResponseBody.fromString(
    jsonEncode(body),
    status,
    headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType],
    },
  );
}

void main() {
  test('formatPairingCode groups six characters', () {
    expect(formatPairingCode('K7M4QX'), 'K7M-4QX');
    expect(formatPairingCode('k7m4qx'), 'K7M-4QX');
    expect(formatPairingCode('ABC'), 'ABC');
  });

  test('PairingStart parses and validates server fields', () {
    final start = PairingStart.fromJson({
      'device_code': 'device-code',
      'user_code': 'k7m4qx',
      'verification_uri': 'https://example.test/auth/device',
      'verification_uri_complete':
          'https://example.test/auth/device?code=K7M4QX',
      'expires_in': 600,
      'interval': 2,
    });
    expect(start.userCode, 'K7M4QX');
    expect(start.displayCode, 'K7M-4QX');
    expect(start.expiresIn, 600);
    expect(start.interval, 2);
    expect(
      () => PairingStart.fromJson({'device_code': 'x'}),
      throwsA(isA<PairingException>()),
    );
  });

  test('parsePairingPollResponse maps all protocol outcomes', () {
    expect(
      parsePairingPollResponse(400, {'error': 'authorization_pending'}),
      isA<PairingPending>(),
    );
    expect(
      parsePairingPollResponse(400, {'error': 'slow_down'}),
      isA<PairingSlowDown>(),
    );
    final denied = parsePairingPollResponse(400, {'error': 'access_denied'});
    expect(denied, isA<PairingFailure>());
    expect((denied as PairingFailure).code, 'access_denied');
    expect(
      (parsePairingPollResponse(400, {
        'error': 'expired_token',
      }) as PairingFailure).code,
      'expired_token',
    );
    expect(
      (parsePairingPollResponse(400, {
        'error': 'invalid_grant',
      }) as PairingFailure).code,
      'invalid_grant',
    );
    final approved = parsePairingPollResponse(200, {
      'token': 'cookie-value',
      'token_type': 'Cookie',
      'cookie_name': 'sandwitches_session',
      'user': {'id': 1, 'username': 'alice'},
    });
    expect(approved, isA<PairingApproved>());
    expect((approved as PairingApproved).cookieName, 'sandwitches_session');
    expect(approved.user['username'], 'alice');
    expect(
      parsePairingPollResponse(200, {
        'data': {
          'token': 't',
          'user': {'id': 1},
        },
      }),
      isA<PairingApproved>(),
    );
  });

  test('DevicePairingClient parses wrapped start response', () async {
    final dio = Dio(BaseOptions(validateStatus: (s) => s != null && s < 500));
    dio.httpClientAdapter = _FakeAdapter((options) {
      expect(options.uri.path, '/auth/device/start');
      return _json(200, {
        'data': {
          'device_code': 'dc',
          'user_code': 'K7M4QX',
          'verification_uri': 'https://example.test/auth/device',
          'verification_uri_complete':
              'https://example.test/auth/device?code=K7M4QX',
          'expires_in': 600,
          'interval': 2,
        },
      });
    });
    final client = DevicePairingClient(dio, 'https://example.test/');
    final start = await client.start(deviceName: 'TV');
    expect(start.userCode, 'K7M4QX');
    expect(start.verificationUriComplete, contains('code=K7M4QX'));
  });

  testWidgets('login screen reveals pairing card with code and URL', (
    tester,
  ) async {
    final dio = Dio(
      BaseOptions(
        baseUrl: 'https://pair.example.test',
        validateStatus: (s) => s != null && s < 500,
      ),
    );
    dio.httpClientAdapter = _FakeAdapter((options) {
      switch (options.uri.path) {
        case '/api/v1/auth/config':
          return _json(200, {
            'demo': {'enabled': false},
          });
        case '/auth/device/start':
          return _json(200, {
            'device_code': 'device-code',
            'user_code': 'K7M4QX',
            'verification_uri': 'https://pair.example.test/auth/device',
            'verification_uri_complete':
                'https://pair.example.test/auth/device?code=K7M4QX',
            'expires_in': 600,
            'interval': 2,
          });
        case '/auth/device/poll':
          return _json(400, {'error': 'authorization_pending'});
        default:
          return _json(404, {'error': 'not_found'});
      }
    });

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          dioProvider.overrideWithValue(dio),
          baseUrlProvider.overrideWith((_) => 'https://pair.example.test'),
        ],
        child: const MaterialApp(home: LoginScreen()),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('Sign in with code'), findsOneWidget);
    await tester.tap(find.text('Sign in with code'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 10));

    expect(find.text('Pair this device'), findsOneWidget);
    expect(find.text('K7M-4QX'), findsOneWidget);
    expect(
      find.textContaining('https://pair.example.test/auth/device'),
      findsOneWidget,
    );
    expect(find.text('Open browser'), findsOneWidget);
    expect(find.text('Copy code'), findsOneWidget);

    await tester.ensureVisible(find.text('Cancel'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Cancel'));
    await tester.pump();
    await tester.pump(const Duration(seconds: 3));
    expect(find.text('Pair this device'), findsNothing);
  });
}
