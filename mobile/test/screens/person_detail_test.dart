import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:datey/screens/person_detail_screen.dart';
import 'package:datey/providers/person_detail_provider.dart';
import 'package:datey/models/person_detail.dart';
import 'package:datey/models/person_note.dart';
import 'package:datey/models/gift_idea.dart';

PersonDetail _detail(
        {bool hidden = false, List<GiftIdea>? gifts, List<PersonNote> notes = const []}) =>
    PersonDetail(
      id: 1,
      name: 'Dana',
      firstName: 'Dana',
      middleName: '',
      lastName: '',
      notes: 'Loves books',
      photoUrl: null,
      immichPersonId: null,
      notifyBirthdays: true,
      timezone: 'UTC',
      tags: ['family'],
      events: [
        PersonEvent(
            id: 1,
            type: 'birthday',
            date: '1995-10-20',
            description: '',
            calendarSystem: 'gregorian',
            lunarLeap: false),
      ],
      giftIdeas: gifts ??
          [
            GiftIdea(
                id: 1,
                title: 'Book',
                notes: 'nice',
                priceCents: 1999,
                url: 'https://example.com',
                status: 'idea',
                createdAt: '',
                updatedAt: ''),
          ],
      giftIdeasHidden: hidden,
      notesTimeline: notes,
      relationships: [
        Relationship(
            id: 1,
            type: 'partner',
            label: null,
            otherPersonId: 2,
            otherPersonName: 'Alex',
            direction: 'from'),
      ],
      groups: [],
    );

void main() {
  testWidgets('PersonDetail shows overview', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [personDetailProvider(1).overrideWith((ref) async => _detail())],
      child: const MaterialApp(home: PersonDetailScreen(personId: 1)),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Dana'), findsWidgets);
    expect(find.text('Loves books'), findsOneWidget);
  });

  testWidgets('PersonDetail gifts tab shows hidden placeholder', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [
        personDetailProvider(1).overrideWith((ref) async => _detail(hidden: true, gifts: []))
      ],
      child: const MaterialApp(home: PersonDetailScreen(personId: 1)),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    // Swipe to gifts tab
    await tester.tap(find.text('Gifts'));
    await tester.pumpAndSettle();
    expect(find.text('Hidden — this is your own profile'), findsOneWidget);
  });

  testWidgets('PersonDetail gifts tab shows gift list', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [personDetailProvider(1).overrideWith((ref) async => _detail(hidden: false))],
      child: const MaterialApp(home: PersonDetailScreen(personId: 1)),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.text('Gifts'));
    await tester.pumpAndSettle();
    expect(find.text('Book'), findsOneWidget);
    expect(find.textContaining('19.99'), findsOneWidget);
  });

  testWidgets('PersonDetail relationships tab avoids duplicate label', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [personDetailProvider(1).overrideWith((ref) async => _detail())],
      child: const MaterialApp(home: PersonDetailScreen(personId: 1)),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.text('Relationships'));
    await tester.pumpAndSettle();
    expect(find.text('Partner'), findsOneWidget);
    expect(find.text('Alex'), findsOneWidget);
    expect(find.text('Partner · Alex'), findsNothing);
  });

  testWidgets('PersonDetail FAB follows tab changes', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [personDetailProvider(1).overrideWith((ref) async => _detail())],
      child: const MaterialApp(home: PersonDetailScreen(personId: 1)),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Add gift'), findsNothing);
    expect(find.text('Add note'), findsNothing);

    await tester.tap(find.text('Gifts'));
    await tester.pumpAndSettle();
    expect(find.text('Add gift'), findsOneWidget);
    expect(find.text('Add note'), findsNothing);

    await tester.tap(find.text('Notes'));
    await tester.pumpAndSettle();
    expect(find.text('Add note'), findsWidgets);
    expect(find.text('Add gift'), findsNothing);
  });

  testWidgets('PersonDetail back falls back to People when no history', (tester) async {
    final router = GoRouter(
      initialLocation: '/people/1',
      routes: [
        GoRoute(path: '/people', builder: (_, _) => const Scaffold(body: Text('People list'))),
        GoRoute(path: '/people/:id', builder: (_, _) => const PersonDetailScreen(personId: 1)),
      ],
    );
    addTearDown(router.dispose);
    await tester.pumpWidget(ProviderScope(
      overrides: [personDetailProvider(1).overrideWith((ref) async => _detail())],
      child: MaterialApp.router(routerConfig: router),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.byIcon(Icons.arrow_back));
    await tester.pumpAndSettle();
    expect(find.text('People list'), findsOneWidget);
  });

  testWidgets('PersonDetail shows memorial elapsed years', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [
        personDetailProvider(1).overrideWith((ref) async => _detail()),
        personEventsProvider(1).overrideWith((ref) async => [
              PersonEvent(
                id: 9,
                personId: 1,
                type: 'memorial',
                date: '2020-05-01',
                description: '',
                calendarSystem: 'gregorian',
                lunarLeap: false,
                yearsSince: 5,
                yearsSinceText: '5 years since',
              ),
            ]),
      ],
      child: const MaterialApp(home: PersonDetailScreen(personId: 1)),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('5 years since'), findsOneWidget);
  });

  testWidgets('PersonDetail notes tab shows empty state', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [personDetailProvider(1).overrideWith((ref) async => _detail())],
      child: const MaterialApp(home: PersonDetailScreen(personId: 1)),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.text('Notes'));
    await tester.pumpAndSettle();
    expect(find.text('No notes yet'), findsOneWidget);
    expect(find.text('Add note'), findsWidgets);
  });

  testWidgets('PersonDetail notes tab lists notes with formatted date', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [
        personDetailProvider(1).overrideWith((ref) async => _detail(notes: const [
              PersonNote(
                id: 9,
                note: 'Prefers tea over coffee',
                noteDate: '2026-01-02',
                createdAt: '2026-01-02T10:00:00Z',
                updatedAt: '2026-01-02T10:00:00Z',
              ),
            ])),
      ],
      child: const MaterialApp(home: PersonDetailScreen(personId: 1)),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    await tester.tap(find.text('Notes'));
    await tester.pumpAndSettle();
    expect(find.text('Prefers tea over coffee'), findsOneWidget);
    expect(find.text('Jan 2, 2026'), findsOneWidget);
  });
}
