import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:gal/gal.dart';

import 'config.dart';
import 'models.dart';
import 'providers.dart';

/// Width requested from the thumbnail endpoint when saving a recipe picture.
/// Recipe uploads are capped at 1600px, so this yields the full stored image.
const int kRecipePictureWidth = 1600;

class RecipePictureException implements Exception {
  final String message;
  const RecipePictureException(this.message);
  @override
  String toString() => message;
}

/// Builds the URL used to download the full-size recipe picture.
String buildRecipePictureUrl(String baseUrl, Recipe recipe) =>
    buildThumbUrl(baseUrl, recipe.image, w: kRecipePictureWidth);

/// File name (without extension) passed to the gallery saver.
String recipePictureName(Recipe recipe) {
  final raw = recipe.slug.isNotEmpty ? recipe.slug : '${recipe.id}';
  final safe = raw.replaceAll(RegExp(r'[^A-Za-z0-9_-]+'), '_');
  return 'sandwitches_${safe.isEmpty ? recipe.id : safe}';
}

abstract interface class PictureBytesFetcher {
  Future<Uint8List> fetchBytes(String url);
}

abstract interface class PictureGallerySaver {
  Future<void> saveImage(Uint8List bytes, {required String name});
}

bool isSameOrigin(Uri a, Uri b) {
  int portOf(Uri u) {
    if (u.hasPort) return u.port;
    if (u.scheme == 'https') return 443;
    if (u.scheme == 'http') return 80;
    return 0;
  }

  return a.scheme.toLowerCase() == b.scheme.toLowerCase() &&
      a.host.toLowerCase() == b.host.toLowerCase() &&
      portOf(a) == portOf(b);
}

/// Downloads picture bytes. Requests to the configured Sandwitches origin use
/// the app's cookie-aware Dio so authenticated media works; external hosts get
/// a separate Dio with no cookie jar, so session cookies never leak.
class DioPictureBytesFetcher implements PictureBytesFetcher {
  final Dio dio;
  final String baseUrl;
  final Dio externalDio;

  DioPictureBytesFetcher(this.dio, this.baseUrl, {Dio? externalDio})
    : externalDio = externalDio ?? _plainDio();

  static Dio _plainDio() => Dio(
    BaseOptions(
      connectTimeout: const Duration(seconds: 10),
      receiveTimeout: const Duration(seconds: 10),
    ),
  );

  @override
  Future<Uint8List> fetchBytes(String url) async {
    if (url.isEmpty) {
      throw const RecipePictureException('This recipe has no picture');
    }
    if (url.startsWith('data:')) return _decodeDataUrl(url);

    final uri = Uri.tryParse(url);
    if (uri == null || !uri.hasScheme || uri.host.isEmpty) {
      throw const RecipePictureException('Invalid picture URL');
    }
    final base = Uri.tryParse(baseUrl);
    final client = base != null && isSameOrigin(uri, base) ? dio : externalDio;

    try {
      final response = await client.getUri<dynamic>(
        uri,
        options: Options(
          responseType: ResponseType.bytes,
          followRedirects: true,
          validateStatus: (s) => s != null && s >= 200 && s < 300,
        ),
      );
      final data = response.data;
      if (data is Uint8List && data.isNotEmpty) return data;
      if (data is List<int> && data.isNotEmpty) {
        return Uint8List.fromList(data);
      }
      throw const RecipePictureException('The picture download was empty');
    } on RecipePictureException {
      rethrow;
    } on DioException catch (e) {
      final status = e.response?.statusCode;
      throw RecipePictureException(
        status != null
            ? 'Could not download picture ($status)'
            : 'Could not download picture',
      );
    } catch (_) {
      throw const RecipePictureException('Could not download picture');
    }
  }

  Uint8List _decodeDataUrl(String url) {
    final comma = url.indexOf(',');
    if (comma < 0) {
      throw const RecipePictureException('Invalid picture data');
    }
    final meta = url.substring(5, comma).toLowerCase();
    final payload = url.substring(comma + 1);
    try {
      if (meta.contains(';base64')) {
        final bytes = base64Decode(payload);
        if (bytes.isEmpty) {
          throw const RecipePictureException('The picture download was empty');
        }
        return bytes;
      }
      final decoded = utf8.encode(Uri.decodeComponent(payload));
      if (decoded.isEmpty) {
        throw const RecipePictureException('The picture download was empty');
      }
      return Uint8List.fromList(decoded);
    } on RecipePictureException {
      rethrow;
    } catch (_) {
      throw const RecipePictureException('Invalid picture data');
    }
  }
}

/// Saves image bytes into the system gallery through the `gal` plugin.
class GalPictureGallerySaver implements PictureGallerySaver {
  const GalPictureGallerySaver();

  @override
  Future<void> saveImage(Uint8List bytes, {required String name}) async {
    if (bytes.isEmpty) {
      throw const RecipePictureException('The picture is empty');
    }
    try {
      var allowed = await Gal.hasPermission();
      if (!allowed) allowed = await Gal.requestPermission();
      if (!allowed) {
        throw const RecipePictureException('Gallery permission was denied');
      }
      await Gal.putImageBytes(bytes, name: name);
    } on RecipePictureException {
      rethrow;
    } on GalException catch (e) {
      throw RecipePictureException(e.type.message);
    } catch (_) {
      throw const RecipePictureException('Could not save picture to gallery');
    }
  }
}

class RecipePictureService {
  final PictureBytesFetcher fetcher;
  final PictureGallerySaver saver;
  final String baseUrl;

  const RecipePictureService({
    required this.fetcher,
    required this.saver,
    required this.baseUrl,
  });

  String urlFor(Recipe recipe) => buildRecipePictureUrl(baseUrl, recipe);

  Future<void> saveRecipePicture(Recipe recipe) async {
    final url = urlFor(recipe);
    if (url.isEmpty) {
      throw const RecipePictureException('This recipe has no picture');
    }
    final bytes = await fetcher.fetchBytes(url);
    if (bytes.isEmpty) {
      throw const RecipePictureException('The picture download was empty');
    }
    await saver.saveImage(bytes, name: recipePictureName(recipe));
  }
}

final recipePictureFetcherProvider = Provider<PictureBytesFetcher>((ref) {
  final dio = ref.watch(dioProvider);
  final base = ref.watch(baseUrlProvider) ?? kDefaultBaseUrl;
  return DioPictureBytesFetcher(dio, base);
});

final recipePictureGallerySaverProvider = Provider<PictureGallerySaver>(
  (_) => const GalPictureGallerySaver(),
);

final recipePictureServiceProvider = Provider<RecipePictureService>((ref) {
  return RecipePictureService(
    fetcher: ref.watch(recipePictureFetcherProvider),
    saver: ref.watch(recipePictureGallerySaverProvider),
    baseUrl: ref.watch(baseUrlProvider) ?? kDefaultBaseUrl,
  );
});
