import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:datey/screens/dashboard_screen.dart';
import 'package:datey/providers/dashboard_provider.dart';
import 'package:datey/models/upcoming_event.dart';

UpcomingEvent _ev(int id, String name, int days,
        {String calendar = 'gregorian', String? lunar, bool milestone = false}) =>
    UpcomingEvent(
      id: id,
      personId: id,
      personName: name,
      personPhotoUrl: null,
      type: 'birthday',
      description: '',
      date: '2026-10-20',
      daysRemaining: days,
      turningAge: 30,
      yearsTogether: null,
      calendarSystem: calendar,
      lunarLabel: lunar,
      isLeapMonth: false,
      isMilestone: milestone,
      milestoneLabel: milestone ? '30th birthday' : null,
    );

UpcomingEvent _groupEvent(int id, {String name = '', String? groupName}) => UpcomingEvent(
      id: id,
      personId: null,
      personName: name,
      groupId: groupName == null ? null : 4,
      groupName: groupName,
      type: 'anniversary',
      description: '',
      date: '2026-10-20',
      daysRemaining: 2,
      calendarSystem: 'gregorian',
      isLeapMonth: false,
      isMilestone: false,
    );

void main() {
  testWidgets('Dashboard shows empty state', (tester) async {
    await tester.pumpWidget(ProviderScope(
      overrides: [
        dashboardProvider.overrideWith(
            (ref) async => const DashboardData(today: [], thisWeek: [], thisMonth: [], later: []))
      ],
      child: const MaterialApp(home: DashboardScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('All caught up'), findsOneWidget);
    expect(find.text('Next 7 days'), findsOneWidget);
    final list = tester.widget<ListView>(find.byType(ListView));
    expect(list.physics, isA<AlwaysScrollableScrollPhysics>());
  });

  testWidgets('Dashboard pull to refresh reloads even when empty', (tester) async {
    var calls = 0;
    await tester.pumpWidget(ProviderScope(
      overrides: [
        dashboardProvider.overrideWith((ref) async {
          calls++;
          return const DashboardData(today: [], thisWeek: [], thisMonth: [], later: []);
        }),
      ],
      child: const MaterialApp(home: DashboardScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(calls, 1);

    await tester.drag(find.byType(ListView), const Offset(0, 320));
    await tester.pump();
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(calls, greaterThan(1));
  });

  testWidgets('Dashboard shows events grouped', (tester) async {
    final data = DashboardData(
      today: [_ev(1, 'Alice', 0, milestone: true)],
      thisWeek: [_ev(2, 'Bob', 3)],
      thisMonth: [_ev(3, 'Carol', 15, calendar: 'lunar', lunar: '九月十五')],
      later: [],
    );
    await tester.pumpWidget(ProviderScope(
      overrides: [dashboardProvider.overrideWith((ref) async => data)],
      child: const MaterialApp(home: DashboardScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Today'), findsWidgets);
    expect(find.text('Alice'), findsOneWidget);
    expect(find.text('Bob'), findsOneWidget);
    expect(find.text('30th birthday'), findsOneWidget);
    expect(find.text('九月十五'), findsOneWidget);
  });

  testWidgets('Dashboard renders group events safely and non-navigable', (tester) async {
    final data = DashboardData(
      today: [_groupEvent(9, groupName: 'Choir')],
      thisWeek: [_groupEvent(10)],
      thisMonth: [],
      later: [],
    );
    await tester.pumpWidget(ProviderScope(
      overrides: [dashboardProvider.overrideWith((ref) async => data)],
      child: const MaterialApp(home: DashboardScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Choir'), findsOneWidget);
    expect(find.text('Group event'), findsOneWidget);
    expect(find.text('Group'), findsWidgets);
    expect(find.byIcon(Icons.chevron_right), findsNothing);

    // Tapping a group card must not attempt navigation (no router is present).
    await tester.tap(find.text('Choir'));
    await tester.pump();
    expect(tester.takeException(), isNull);
  });

  testWidgets('Dashboard reminder horizon switches and reloads with days', (tester) async {
    final requestedDays = <int>[];
    await tester.pumpWidget(ProviderScope(
      overrides: [
        dashboardProvider.overrideWith((ref) async {
          final days = ref.watch(dashboardWindowProvider);
          requestedDays.add(days);
          return DashboardData(today: [_ev(1, 'Alice', 0)], thisWeek: [], thisMonth: [], later: []);
        }),
      ],
      child: const MaterialApp(home: DashboardScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Next 7 days'), findsOneWidget);
    expect(requestedDays, [7]);

    await tester.tap(find.text('30d'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Next 30 days'), findsOneWidget);
    expect(requestedDays, contains(30));

    await tester.tap(find.text('90d'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('Next 90 days'), findsOneWidget);
    expect(requestedDays, contains(90));
  });

  testWidgets('Dashboard error state', (tester) async {
    await tester.pumpWidget(ProviderScope(
      retry: (retryCount, error) => null,
      overrides: [dashboardProvider.overrideWith((ref) async => throw Exception('network error'))],
      child: const MaterialApp(home: DashboardScreen()),
    ));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.textContaining('network error'), findsOneWidget);
  });
}
