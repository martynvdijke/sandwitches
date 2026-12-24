import 'package:dio/dio.dart';

/// The 6-character code alphabet excludes ambiguous characters (I, O, 0, 1).
const String pairingCodeAlphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';

/// Formats a 6-character wire code for display, e.g. `K7M4QX` -> `K7M-4QX`.
String formatPairingCode(String code) {
  final normalized = code.trim().toUpperCase();
  if (normalized.length == 6) {
    return '${normalized.substring(0, 3)}-${normalized.substring(3)}';
  }
  return normalized;
}

class PairingException implements Exception {
  const PairingException(this.message, {this.code});

  final String message;
  final String? code;

  @override
  String toString() => message;
}

class PairingStart {
  const PairingStart({
    required this.deviceCode,
    required this.userCode,
    required this.verificationUri,
    required this.verificationUriComplete,
    required this.expiresIn,
    required this.interval,
  });

  final String deviceCode;
  final String userCode;
  final String verificationUri;
  final String verificationUriComplete;
  final int expiresIn;
  final int interval;

  String get displayCode => formatPairingCode(userCode);

  factory PairingStart.fromJson(Map<String, dynamic> json) {
    final deviceCode = json['device_code'];
    final userCode = json['user_code'];
    final verificationUri = json['verification_uri'];
    final complete = json['verification_uri_complete'];
    final expiresIn = json['expires_in'];
    final interval = json['interval'];
    if (deviceCode is! String ||
        deviceCode.isEmpty ||
        userCode is! String ||
        userCode.isEmpty ||
        verificationUri is! String ||
        verificationUri.isEmpty) {
      throw const PairingException(
        'The server returned an invalid pairing response',
      );
    }
    return PairingStart(
      deviceCode: deviceCode,
      userCode: userCode.toUpperCase(),
      verificationUri: verificationUri,
      verificationUriComplete: complete is String && complete.isNotEmpty
          ? complete
          : verificationUri,
      expiresIn: expiresIn is num && expiresIn > 0 ? expiresIn.toInt() : 600,
      interval: interval is num && interval > 0 ? interval.toInt() : 2,
    );
  }
}

sealed class PairingPollResult {
  const PairingPollResult();
}

class PairingPending extends PairingPollResult {
  const PairingPending();
}

class PairingSlowDown extends PairingPollResult {
  const PairingSlowDown();
}

class PairingApproved extends PairingPollResult {
  const PairingApproved({
    required this.token,
    required this.tokenType,
    required this.cookieName,
    required this.user,
  });

  final String token;
  final String tokenType;
  final String cookieName;
  final Map<String, dynamic> user;
}

class PairingFailure extends PairingPollResult {
  const PairingFailure(this.code, [this.description = '']);

  final String code;
  final String description;
}

Map<String, dynamic>? _unwrapMap(dynamic data) {
  if (data is Map) {
    final map = Map<String, dynamic>.from(data);
    if (map['data'] is Map) {
      return Map<String, dynamic>.from(map['data'] as Map);
    }
    return map;
  }
  return null;
}

/// Maps a poll HTTP response (body may be null) into a typed result.
PairingPollResult parsePairingPollResponse(int? statusCode, dynamic data) {
  final map = _unwrapMap(data);
  if (statusCode == 200) {
    if (map == null) {
      return const PairingFailure(
        'invalid_response',
        'The server returned an invalid response',
      );
    }
    final token = map['token'];
    final user = map['user'];
    if (token is! String || user is! Map) {
      return const PairingFailure(
        'invalid_response',
        'The server returned an invalid response',
      );
    }
    return PairingApproved(
      token: token,
      tokenType: map['token_type'] is String
          ? map['token_type'] as String
          : 'Cookie',
      cookieName: map['cookie_name'] is String
          ? map['cookie_name'] as String
          : '',
      user: Map<String, dynamic>.from(user),
    );
  }

  final error = map != null && map['error'] is String
      ? map['error'] as String
      : (statusCode == 429 ? 'rate_limited' : 'invalid_grant');
  final description = map != null && map['error_description'] is String
      ? map['error_description'] as String
      : '';
  switch (error) {
    case 'authorization_pending':
      return const PairingPending();
    case 'slow_down':
      return const PairingSlowDown();
    default:
      return PairingFailure(error, description);
  }
}

/// Human-readable message for a pairing failure code.
String pairingErrorMessage(String code, [String? description]) {
  switch (code) {
    case 'access_denied':
      return 'The sign-in request was denied on the approving device.';
    case 'expired_token':
      return 'The sign-in code expired. Start again to get a new code.';
    case 'invalid_grant':
      return 'The sign-in code is no longer valid. Start again to get a new code.';
    case 'rate_limited':
      return 'Too many attempts. Wait a moment and try again.';
    default:
      if (description != null && description.isNotEmpty) return description;
      return 'Could not sign in with a code. Please try again.';
  }
}

/// Client for the 6-character Device Pairing v1 endpoints.
///
/// The poll response sets the normal signed session cookie, which the shared
/// Dio cookie jar persists; callers then refresh `/api/v1/me`.
class DevicePairingClient {
  DevicePairingClient(this.dio, String baseUrl)
    : baseUrl = baseUrl.endsWith('/')
          ? baseUrl.substring(0, baseUrl.length - 1)
          : baseUrl;

  final Dio dio;
  final String baseUrl;

  Future<PairingStart> start({String? deviceName}) async {
    try {
      final response = await dio.post(
        '$baseUrl/auth/device/start',
        data: {
          if (deviceName != null && deviceName.isNotEmpty)
            'device_name': deviceName,
        },
        options: Options(
          contentType: Headers.jsonContentType,
          followRedirects: false,
          validateStatus: (status) => status != null && status < 500,
        ),
      );
      final map = _unwrapMap(response.data);
      if (response.statusCode == 200 && map != null) {
        return PairingStart.fromJson(map);
      }
      final code = map != null && map['error'] is String
          ? map['error'] as String
          : 'start_failed';
      final description = map != null && map['error_description'] is String
          ? map['error_description'] as String
          : '';
      throw PairingException(
        pairingErrorMessage(code, description),
        code: code,
      );
    } on DioException catch (error) {
      throw PairingException(
        'Could not reach the server. Check your connection and try again.',
        code: error.type.name,
      );
    }
  }

  Future<PairingPollResult> poll(String deviceCode) async {
    final response = await dio.post(
      '$baseUrl/auth/device/poll',
      data: {'device_code': deviceCode},
      options: Options(
        contentType: Headers.jsonContentType,
        followRedirects: false,
        validateStatus: (status) => status != null && status < 500,
      ),
    );
    return parsePairingPollResponse(response.statusCode, response.data);
  }
}
