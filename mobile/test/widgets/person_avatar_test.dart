import 'dart:async';

import 'package:cached_network_image/cached_network_image.dart';
import 'package:datey/services/storage_service.dart';
import 'package:datey/widgets/person_avatar.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

class _FakeStorage extends StorageService {
  _FakeStorage({this.baseUrl, this.session, this.csrf}) : super(null);

  final String? baseUrl;
  final String? session;
  final String? csrf;

  @override
  Future<String?> getBaseUrl() async => baseUrl;

  @override
  Future<String?> getSession() async => session;

  @override
  Future<String?> getCsrf() async => csrf;
}

class _PendingStorage extends StorageService {
  _PendingStorage() : super(null);

  final session = Completer<String?>();

  @override
  Future<String?> getBaseUrl() async => 'https://datey.example';

  @override
  Future<String?> getSession() => session.future;

  @override
  Future<String?> getCsrf() async => 'csrf-token';
}

void main() {
  group('resolvePersonAvatarSource', () {
    test('returns null when there is no photo URL', () async {
      final source = await resolvePersonAvatarSource(
        photoUrl: null,
        storage: _FakeStorage(session: 'session-token'),
      );
      expect(source, isNull);
      expect(
        await resolvePersonAvatarSource(
          photoUrl: '',
          storage: _FakeStorage(session: 'session-token'),
        ),
        isNull,
      );
    });

    test(
      'returns null without a session instead of loading unauthenticated',
      () async {
        final source = await resolvePersonAvatarSource(
          photoUrl: '/people/1/photo',
          storage: _FakeStorage(
            baseUrl: 'https://datey.example/',
            session: null,
            csrf: 'csrf-token',
          ),
        );
        expect(source, isNull);

        final absolute = await resolvePersonAvatarSource(
          photoUrl: 'https://cdn.example/photo.jpg',
          storage: _FakeStorage(session: ''),
        );
        expect(absolute, isNull);
      },
    );

    test('builds the relative URL and authenticated cookie', () async {
      final source = await resolvePersonAvatarSource(
        photoUrl: '/people/42/photo',
        storage: _FakeStorage(
          baseUrl: 'https://datey.example/',
          session: 'session-token',
          csrf: 'csrf-token',
        ),
      );

      expect(source, isNotNull);
      expect(source!.url, 'https://datey.example/people/42/photo');
      expect(source.headers, {
        'Cookie': 'session=session-token; csrf_token=csrf-token',
      });
      expect(source.cacheKey, startsWith('person-avatar-'));
      expect(source.cacheKey, isNot(contains('session-token')));
      expect(source.cacheKey, isNot(contains('csrf-token')));
      expect(source.cacheKey, isNot(contains('https://')));
    });

    test(
      'omits CSRF from the cookie when absent and supports absolute URLs',
      () async {
        final source = await resolvePersonAvatarSource(
          photoUrl: 'https://cdn.example/photo.jpg',
          storage: _FakeStorage(session: 'session-token'),
        );

        expect(source, isNotNull);
        expect(source!.url, 'https://cdn.example/photo.jpg');
        expect(source.headers, {'Cookie': 'session=session-token'});
      },
    );

    test('scopes cache keys by URL and session', () async {
      final storage = _FakeStorage(
        baseUrl: 'https://datey.example',
        session: 'first-session',
      );
      final first = await resolvePersonAvatarSource(
        photoUrl: '/people/1/photo',
        storage: storage,
      );
      final repeat = await resolvePersonAvatarSource(
        photoUrl: '/people/1/photo',
        storage: storage,
      );
      final otherPerson = await resolvePersonAvatarSource(
        photoUrl: '/people/2/photo',
        storage: storage,
      );
      final otherSession = await resolvePersonAvatarSource(
        photoUrl: '/people/1/photo',
        storage: _FakeStorage(
          baseUrl: 'https://datey.example',
          session: 'second-session',
        ),
      );

      expect(repeat!.cacheKey, first!.cacheKey);
      expect(otherPerson!.cacheKey, isNot(first.cacheKey));
      expect(otherSession!.cacheKey, isNot(first.cacheKey));
    });
  });

  group('PersonAvatar', () {
    testWidgets(
      'shows initials without issuing an image request while session loads',
      (tester) async {
        final storage = _PendingStorage();
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: PersonAvatar(
                photoUrl: '/people/1/photo',
                name: 'Jane Doe',
                storage: storage,
              ),
            ),
          ),
        );

        expect(find.text('JD'), findsOneWidget);
        expect(find.byType(CachedNetworkImage), findsNothing);
        expect(find.byType(CircleAvatar), findsOneWidget);
      },
    );

    testWidgets('shows initials when there is no session', (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: PersonAvatar(
              photoUrl: '/people/1/photo',
              name: 'Jane Doe',
              storage: _FakeStorage(baseUrl: 'https://datey.example'),
            ),
          ),
        ),
      );
      await tester.pump();

      expect(find.text('JD'), findsOneWidget);
      expect(find.byType(CachedNetworkImage), findsNothing);
    });

    testWidgets('creates the cached image only after auth headers resolve', (
      tester,
    ) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: PersonAvatar(
              photoUrl: '/people/1/photo',
              name: 'Jane Doe',
              storage: _FakeStorage(
                baseUrl: 'https://datey.example',
                session: 'session-token',
                csrf: 'csrf-token',
              ),
            ),
          ),
        ),
      );
      expect(find.byType(CachedNetworkImage), findsNothing);

      await tester.pump();
      final image = tester.widget<CachedNetworkImage>(
        find.byType(CachedNetworkImage),
      );
      expect(image.imageUrl, 'https://datey.example/people/1/photo');
      expect(image.httpHeaders, {
        'Cookie': 'session=session-token; csrf_token=csrf-token',
      });
      expect(image.cacheKey, startsWith('person-avatar-'));
      expect(image.cacheKey, isNot(image.imageUrl));
    });
  });
}
