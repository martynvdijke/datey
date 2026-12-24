import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:datey/models/upcoming_event.dart';
import 'package:datey/providers/auth_provider.dart';
import 'package:datey/providers/dashboard_provider.dart';
import 'package:datey/providers/people_provider.dart';
import 'package:datey/services/api_client.dart';
import 'package:datey/services/storage_service.dart';

class _FakeStorage extends StorageService {
  _FakeStorage() : super(null);
  bool cleared = false;

  @override
  Future<String?> getBaseUrl() async => null;

  @override
  Future<void> clearAuth() async {
    cleared = true;
  }
}

void main() {
  test('logout invalidates user-scoped caches and resets the people query', () async {
    FlutterSecureStorage.setMockInitialValues({});
    final storage = _FakeStorage();
    var dashboardBuilds = 0;
    var peopleBuilds = 0;
    final container = ProviderContainer(overrides: [
      storageServiceProvider.overrideWithValue(storage),
      dashboardProvider.overrideWith((ref) async {
        dashboardBuilds++;
        return const DashboardData(today: [], thisWeek: [], thisMonth: [], later: []);
      }),
      peopleProvider.overrideWith((ref) async {
        peopleBuilds++;
        return const PeopleState(people: [], groups: [], total: 0);
      }),
    ]);
    addTearDown(() {
      ApiClient.onUnauthorized = null;
      container.dispose();
    });

    // Instantiate auth + listen to the user-scoped providers.
    final subDashboard = container.listen(dashboardProvider, (_, _) {});
    final subPeople = container.listen(peopleProvider, (_, _) {});
    addTearDown(() {
      subDashboard.close();
      subPeople.close();
    });
    await Future<void>.delayed(Duration.zero);
    await Future<void>.delayed(Duration.zero);
    expect(dashboardBuilds, 1);
    expect(peopleBuilds, 1);

    container.read(peopleQueryProvider.notifier).state = const PeopleQuery(q: 'alice', group: 2);
    expect(container.read(peopleQueryProvider).q, 'alice');

    await container.read(authStateProvider.notifier).logout();
    await Future<void>.delayed(Duration.zero);
    await Future<void>.delayed(Duration.zero);

    expect(storage.cleared, true);
    expect(dashboardBuilds, greaterThan(1));
    expect(peopleBuilds, greaterThan(1));
    expect(container.read(peopleQueryProvider).q, '');
    expect(container.read(peopleQueryProvider).group, isNull);
  });

  test('expired session invalidates user-scoped caches', () async {
    FlutterSecureStorage.setMockInitialValues({});
    final storage = _FakeStorage();
    var dashboardBuilds = 0;
    final container = ProviderContainer(overrides: [
      storageServiceProvider.overrideWithValue(storage),
      dashboardProvider.overrideWith((ref) async {
        dashboardBuilds++;
        return const DashboardData(today: [], thisWeek: [], thisMonth: [], later: []);
      }),
    ]);
    addTearDown(() {
      ApiClient.onUnauthorized = null;
      container.dispose();
    });

    final sub = container.listen(dashboardProvider, (_, _) {});
    addTearDown(sub.close);
    // Instantiate the auth notifier so it registers the global 401 handler.
    container.read(authStateProvider);
    await Future<void>.delayed(Duration.zero);
    await Future<void>.delayed(Duration.zero);
    expect(dashboardBuilds, 1);

    final onUnauthorized = ApiClient.onUnauthorized;
    expect(onUnauthorized, isNotNull);
    await onUnauthorized!();
    await Future<void>.delayed(Duration.zero);
    await Future<void>.delayed(Duration.zero);

    expect(storage.cleared, true);
    expect(dashboardBuilds, greaterThan(1));
    expect(container.read(authStateProvider).value?.isAuthenticated ?? false, false);
  });
}
