import 'package:flutter_riverpod/legacy.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../models/upcoming_event.dart';
import '../services/api_client.dart';
import '../services/storage_service.dart';
import '../utils/errors.dart';

/// Reminder horizon offered on the dashboard: how many days ahead to show.
const List<int> dashboardWindowOptions = [7, 30, 90];

/// Selected reminder window in days. Defaults to 7, the server default.
final dashboardWindowProvider = StateProvider<int>((ref) => 7);

final dashboardProvider = FutureProvider<DashboardData>((ref) async {
  final days = ref.watch(dashboardWindowProvider);
  final storage = StorageService();
  final baseUrl = await storage.getBaseUrl();
  if (baseUrl == null || baseUrl.isEmpty) {
    throw ApiException('No server is configured yet.');
  }
  final client = ApiClient(storage: storage, baseUrl: baseUrl);
  final resp = await client.getDashboard(days: days);
  if (resp.statusCode == 200 && resp.data is Map) {
    return DashboardData.fromJson(Map<String, dynamic>.from(resp.data as Map));
  }
  throw ApiException(errorMessageFromData(resp.data) ?? 'Could not load upcoming events.');
});
