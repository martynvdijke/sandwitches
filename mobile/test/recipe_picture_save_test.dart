import 'dart:async';
import 'dart:typed_data';

import 'package:cookie_jar/cookie_jar.dart';
import 'package:dio/dio.dart';
import 'package:dio_cookie_manager/dio_cookie_manager.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:go_router/go_router.dart';
import 'package:sandwitches/core/models.dart';
import 'package:sandwitches/core/providers.dart';
import 'package:sandwitches/core/recipe_picture.dart';
import 'package:sandwitches/features/home/home_screen.dart';
import 'package:sandwitches/features/recipe/recipe_detail_screen.dart';

class _FakeAdapter implements HttpClientAdapter {
  _FakeAdapter(this.handler);
  final ResponseBody Function(RequestOptions options) handler;
  final requests = <RequestOptions>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    return handler(options);
  }

  @override
  void close({bool force = false}) {}
}

class _RecordingFetcher implements PictureBytesFetcher {
  _RecordingFetcher(this.bytes);
  final Uint8List bytes;
  final urls = <String>[];

  @override
  Future<Uint8List> fetchBytes(String url) async {
    urls.add(url);
    return bytes;
  }
}

class _RecordingSaver implements PictureGallerySaver {
  _RecordingSaver({this.error, this.completer});
  final Object? error;
  final Completer<void>? completer;
  final savedBytes = <Uint8List>[];
  final savedNames = <String>[];

  @override
  Future<void> saveImage(Uint8List bytes, {required String name}) async {
    savedBytes.add(bytes);
    savedNames.add(name);
    if (completer != null) await completer!.future;
    if (error != null) throw error!;
  }
}

class _FakeRepo extends ApiRepository {
  _FakeRepo({required this.recipes, this.recipeOfDay, this.singleRecipe})
    : super(Dio(), 'https://example.test');

  final List<Recipe> recipes;
  final Recipe? recipeOfDay;
  final Recipe? singleRecipe;

  @override
  Future<List<Recipe>> fetchRecipes({
    String? search,
    String? tag,
    String? isApproved,
    int? page,
    int? perPage,
  }) async => recipes;

  @override
  Future<Recipe?> fetchRecipeOfDay() async => recipeOfDay;

  @override
  Future<List<Tag>> fetchTags() async => [];

  @override
  Future<Recipe> fetchRecipe(int id) async => singleRecipe!;

  @override
  Future<List<ScaledIngredient>> scaleIngredients(int id, int target) async =>
      [];

  @override
  Future<Map<String, dynamic>> fetchRatingSummary(int id) async => {
    'average': 0,
    'count': 0,
  };

  @override
  Future<List<Rating>> fetchRatings(int id) async => [];
}

Recipe _recipe(int id, String title, {String image = '/media/recipes/x.jpg'}) {
  return Recipe(
    id: id,
    title: title,
    slug: 'recipe-$id',
    description: 'desc',
    ingredients: 'bread',
    instructions: 'stack',
    servings: 1,
    price: '5.00',
    image: image,
  );
}

MaterialApp _routerApp(
  RecipePictureService service, {
  required _FakeRepo repo,
}) {
  final router = GoRouter(
    initialLocation: '/',
    routes: [
      GoRoute(path: '/', builder: (c, s) => const HomeScreen()),
      GoRoute(
        path: '/recipe/:id',
        builder: (c, s) =>
            Scaffold(body: Text('detail ${s.pathParameters['id']}')),
      ),
    ],
  );
  return MaterialApp.router(routerConfig: router);
}

void main() {
  final bytes = Uint8List.fromList([1, 2, 3, 4]);

  test('recipe picture URL requests full-size width', () {
    final recipe = _recipe(7, 'Big');
    expect(
      buildRecipePictureUrl('https://example.test/', recipe),
      'https://example.test/thumb/recipes/x.jpg?w=1600',
    );
    expect(recipePictureName(recipe), 'sandwitches_recipe-7');
  });

  test(
    'service fetches the full-size URL, then saves bytes via saver',
    () async {
      final fetcher = _RecordingFetcher(bytes);
      final saver = _RecordingSaver();
      final service = RecipePictureService(
        fetcher: fetcher,
        saver: saver,
        baseUrl: 'https://example.test',
      );

      await service.saveRecipePicture(_recipe(7, 'Big'));

      expect(fetcher.urls, ['https://example.test/thumb/recipes/x.jpg?w=1600']);
      expect(saver.savedBytes.single, bytes);
      expect(saver.savedNames.single, 'sandwitches_recipe-7');
    },
  );

  test(
    'same-origin fetch uses cookie-aware Dio and sends session cookie',
    () async {
      final jar = CookieJar();
      final base = Uri.parse('https://example.test');
      await jar.saveFromResponse(base, [Cookie('session', 'abc123')]);
      final dio = Dio(BaseOptions(baseUrl: 'https://example.test'));
      dio.interceptors.add(CookieManager(jar));
      final adapter = _FakeAdapter((options) {
        return ResponseBody.fromBytes(
          bytes,
          200,
          headers: {
            Headers.contentTypeHeader: ['image/jpeg'],
          },
        );
      });
      dio.httpClientAdapter = adapter;

      final fetcher = DioPictureBytesFetcher(dio, 'https://example.test');
      final result = await fetcher.fetchBytes(
        'https://example.test/thumb/recipes/x.jpg?w=1600',
      );

      expect(result, bytes);
      expect(adapter.requests.single.uri.path, '/thumb/recipes/x.jpg');
      expect(adapter.requests.single.uri.queryParameters['w'], '1600');
      expect(
        adapter.requests.single.headers['cookie'],
        contains('session=abc123'),
      );
    },
  );

  test('external host fetch does not use cookie-aware Dio', () async {
    final authAdapter = _FakeAdapter((options) {
      fail('authenticated Dio must not be used for an external host');
    });
    final authDio = Dio(BaseOptions(baseUrl: 'https://example.test'));
    authDio.httpClientAdapter = authAdapter;

    final externalAdapter = _FakeAdapter((options) {
      return ResponseBody.fromBytes(bytes, 200);
    });
    final externalDio = Dio();
    externalDio.httpClientAdapter = externalAdapter;

    final fetcher = DioPictureBytesFetcher(
      authDio,
      'https://example.test',
      externalDio: externalDio,
    );
    final result = await fetcher.fetchBytes('https://cdn.other.test/pic.jpg');

    expect(result, bytes);
    expect(authAdapter.requests, isEmpty);
    expect(
      externalAdapter.requests.single.uri.toString(),
      'https://cdn.other.test/pic.jpg',
    );
    expect(externalAdapter.requests.single.headers['cookie'], isNull);
  });

  test('fetcher decodes data URL images', () async {
    final serviceFetcher = DioPictureBytesFetcher(
      Dio(BaseOptions(baseUrl: 'https://example.test')),
      'https://example.test',
    );
    final decoded = await serviceFetcher.fetchBytes(
      'data:image/png;base64,AQIDBA==',
    );
    expect(decoded, bytes);
  });

  test('fetcher wraps network errors as RecipePictureException', () async {
    final dio = Dio(BaseOptions(baseUrl: 'https://example.test'));
    dio.httpClientAdapter = _FakeAdapter((options) {
      throw DioException(requestOptions: options, message: 'offline');
    });
    final fetcher = DioPictureBytesFetcher(dio, 'https://example.test');
    await expectLater(
      fetcher.fetchBytes('https://example.test/thumb/recipes/x.jpg?w=1600'),
      throwsA(isA<RecipePictureException>()),
    );
  });

  testWidgets(
    'home feed save action saves without navigating, card still navigates',
    (tester) async {
      final rod = _recipe(1, 'Today');
      final grid = _recipe(2, 'Grid');
      final repo = _FakeRepo(recipes: [grid], recipeOfDay: rod);
      final fetcher = _RecordingFetcher(bytes);
      final saver = _RecordingSaver();
      final service = RecipePictureService(
        fetcher: fetcher,
        saver: saver,
        baseUrl: 'https://example.test',
      );

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            repositoryProvider.overrideWithValue(repo),
            meProvider.overrideWith((ref) async => null),
            recipePictureServiceProvider.overrideWithValue(service),
          ],
          child: _routerApp(service, repo: repo),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byTooltip('Save picture to device'), findsNWidgets(2));
      final gridSave = find.byKey(const ValueKey('save-picture-2'));
      await tester.ensureVisible(gridSave);
      await tester.tap(gridSave);
      await tester.pumpAndSettle();

      expect(fetcher.urls, ['https://example.test/thumb/recipes/x.jpg?w=1600']);
      expect(saver.savedBytes.single, bytes);
      expect(find.text('Picture saved to gallery'), findsOneWidget);
      expect(find.textContaining('detail '), findsNothing);

      await tester.tap(find.text('Grid'));
      await tester.pumpAndSettle();
      expect(find.text('detail 2'), findsOneWidget);
    },
  );

  testWidgets('save action shows busy state then failure without crashing', (
    tester,
  ) async {
    final recipe = _recipe(1, 'Today');
    final repo = _FakeRepo(recipes: [], recipeOfDay: recipe);
    final completer = Completer<void>();
    final saver = _RecordingSaver(
      error: const RecipePictureException('Gallery permission was denied'),
      completer: completer,
    );
    final service = RecipePictureService(
      fetcher: _RecordingFetcher(bytes),
      saver: saver,
      baseUrl: 'https://example.test',
    );

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          repositoryProvider.overrideWithValue(repo),
          meProvider.overrideWith((ref) async => null),
          recipePictureServiceProvider.overrideWithValue(service),
        ],
        child: _routerApp(service, repo: repo),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const ValueKey('save-picture-1')));
    await tester.pump();
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('save-picture-1')),
        matching: find.byType(CircularProgressIndicator),
      ),
      findsOneWidget,
    );

    completer.complete();
    await tester.pumpAndSettle();
    expect(find.text('Could not save picture'), findsOneWidget);
    expect(find.textContaining('detail '), findsNothing);
    expect(find.byType(HomeScreen), findsOneWidget);
  });

  testWidgets('recipe detail hero has working save action', (tester) async {
    final recipe = _recipe(3, 'Detail');
    final repo = _FakeRepo(recipes: [], singleRecipe: recipe);
    final fetcher = _RecordingFetcher(bytes);
    final saver = _RecordingSaver();
    final service = RecipePictureService(
      fetcher: fetcher,
      saver: saver,
      baseUrl: 'https://example.test',
    );

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          repositoryProvider.overrideWithValue(repo),
          meProvider.overrideWith((ref) async => null),
          recipePictureServiceProvider.overrideWithValue(service),
        ],
        child: MaterialApp(home: const RecipeDetailScreen(recipeId: 3)),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.byTooltip('Save picture to device'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('save-picture-3')));
    await tester.pumpAndSettle();

    expect(fetcher.urls, ['https://example.test/thumb/recipes/x.jpg?w=1600']);
    expect(saver.savedBytes.single, bytes);
    expect(find.text('Picture saved to gallery'), findsOneWidget);
  });
}
