import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:datey/screens/people_screen.dart';
import 'package:datey/providers/auth_provider.dart';
import 'package:datey/providers/people_provider.dart';
import 'package:datey/models/person_card.dart';
import 'package:datey/models/user.dart';

const _member = AppUser(id: 1, username: 'member', role: 'member');
const _admin = AppUser(id: 2, username: 'admin', role: 'admin');

void main() {
  testWidgets('People shows empty then list', (tester) async {
    final state = PeopleState(people: [], groups: [], total: 0);
    await tester.pumpWidget(ProviderScope(
      overrides: [
        currentUserProvider.overrideWithValue(_member),
        peopleProvider.overrideWith((ref) async => state),
      ],
      child: const MaterialApp(home: PeopleScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('No people found'), findsOneWidget);
    expect(find.text('0 people'), findsOneWidget);
    final list = tester.widget<ListView>(find.byType(ListView));
    expect(list.physics, isA<AlwaysScrollableScrollPhysics>());
  });

  testWidgets('People shows cards and result count', (tester) async {
    final people = [
      PersonCard(
          id: 1,
          name: 'Dana',
          firstName: 'Dana',
          lastName: '',
          photoUrl: null,
          tags: ['family'],
          groups: [],
          nextEvent: null),
      PersonCard(
          id: 2,
          name: 'Alex',
          firstName: 'Alex',
          lastName: '',
          photoUrl: null,
          tags: [],
          groups: [GroupRef(id: 1, name: 'Family')],
          nextEvent: NextEventRef(type: 'birthday', date: '2026-10-20', daysRemaining: 3)),
    ];
    final groups = [Group(id: 1, name: 'Family', description: '', memberCount: 2)];
    final st = PeopleState(people: people, groups: groups, total: 2);
    await tester.pumpWidget(ProviderScope(
      overrides: [
        currentUserProvider.overrideWithValue(_member),
        peopleProvider.overrideWith((ref) async => st),
      ],
      child: const MaterialApp(home: PeopleScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Dana'), findsOneWidget);
    expect(find.text('Alex'), findsOneWidget);
    expect(find.textContaining('Family'), findsWidgets);
    expect(find.text('2 people'), findsOneWidget);
  });

  testWidgets('People search field exists with name hint', (tester) async {
    final st = PeopleState(people: [], groups: [], total: 0);
    await tester.pumpWidget(ProviderScope(
      overrides: [
        currentUserProvider.overrideWithValue(_member),
        peopleProvider.overrideWith((ref) async => st),
      ],
      child: const MaterialApp(home: PeopleScreen()),
    ));
    await tester.pump();
    expect(find.byType(TextField), findsWidgets);
    expect(find.text('Search by name…'), findsOneWidget);
  });

  testWidgets('People debounces search and keeps previous results visible', (tester) async {
    final queries = <String>[];
    final slowResult = Completer<PeopleState>();
    await tester.pumpWidget(ProviderScope(
      overrides: [
        currentUserProvider.overrideWithValue(_member),
        peopleProvider.overrideWith((ref) async {
          final q = ref.watch(peopleQueryProvider);
          queries.add(q.q);
          if (q.q.isEmpty) {
            return PeopleState(
              people: const [
                PersonCard(
                    id: 1,
                    name: 'Dana',
                    firstName: 'Dana',
                    lastName: '',
                    photoUrl: null,
                    tags: [],
                    groups: [],
                    nextEvent: null),
              ],
              groups: const [],
              total: 1,
            );
          }
          return slowResult.future;
        }),
      ],
      child: const MaterialApp(home: PeopleScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Dana'), findsOneWidget);
    expect(find.text('1 person'), findsOneWidget);

    await tester.enterText(find.byType(TextField), 'al');
    await tester.pump(const Duration(milliseconds: 100));
    // Still within the debounce window: no request and the old list remains.
    expect(queries, ['']);
    expect(find.text('Dana'), findsOneWidget);

    await tester.pump(const Duration(milliseconds: 250));
    await tester.pump();
    expect(queries, ['', 'al']);
    expect(find.text('Dana'), findsOneWidget);
    expect(find.byType(LinearProgressIndicator), findsOneWidget);
    expect(find.byType(CircularProgressIndicator), findsNothing);

    slowResult.complete(PeopleState(
      people: const [
        PersonCard(
            id: 2,
            name: 'Alex',
            firstName: 'Alex',
            lastName: '',
            photoUrl: null,
            tags: [],
            groups: [],
            nextEvent: null),
      ],
      groups: const [],
      total: 1,
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Alex'), findsOneWidget);
    expect(find.text('1 result'), findsOneWidget);
    expect(find.textContaining('“al”'), findsOneWidget);
  });

  testWidgets('People clear search cancels the pending debounce safely', (tester) async {
    final queries = <String>[];
    await tester.pumpWidget(ProviderScope(
      overrides: [
        currentUserProvider.overrideWithValue(_member),
        peopleProvider.overrideWith((ref) async {
          final q = ref.watch(peopleQueryProvider);
          queries.add(q.q);
          return const PeopleState(people: [], groups: [], total: 0);
        }),
      ],
      child: const MaterialApp(home: PeopleScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    await tester.enterText(find.byType(TextField), 'da');
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.byTooltip('Clear search'));
    await tester.pump(const Duration(milliseconds: 400));
    await tester.pump();
    expect(queries, ['']);
  });

  testWidgets('People hides sync controls for non-admin users', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [
        currentUserProvider.overrideWithValue(_member),
        peopleProvider
            .overrideWith((ref) async => const PeopleState(people: [], groups: [], total: 0)),
      ],
      child: const MaterialApp(home: PeopleScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Sync CardDAV'), findsNothing);
    expect(find.text('Sync Immich'), findsNothing);
  });

  testWidgets('People shows sync controls for admin users', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [
        currentUserProvider.overrideWithValue(_admin),
        peopleProvider
            .overrideWith((ref) async => const PeopleState(people: [], groups: [], total: 0)),
      ],
      child: const MaterialApp(home: PeopleScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Sync CardDAV'), findsOneWidget);
    expect(find.text('Sync Immich'), findsOneWidget);
  });
}
