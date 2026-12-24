import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../models/person_detail.dart';
import '../services/api_client.dart';
import '../services/storage_service.dart';
import '../utils/errors.dart';

final personDetailProvider = FutureProvider.family<PersonDetail, int>((ref, id) async {
  final storage = StorageService();
  final baseUrl = await storage.getBaseUrl();
  if (baseUrl == null || baseUrl.isEmpty) {
    throw ApiException('No server is configured yet.');
  }
  final client = ApiClient(storage: storage, baseUrl: baseUrl);
  final resp = await client.getPerson(id);
  if (resp.statusCode == 200 && resp.data is Map) {
    return PersonDetail.fromJson(Map<String, dynamic>.from(resp.data as Map));
  }
  throw ApiException(errorMessageFromData(resp.data) ?? 'Could not load this person.');
});

/// A person's events including the schedule fields, read from the versioned
/// write API (`GET /api/v1/people/{id}/events`).
final personEventsProvider = FutureProvider.family<List<PersonEvent>, int>((ref, id) async {
  final storage = StorageService();
  final baseUrl = await storage.getBaseUrl();
  if (baseUrl == null || baseUrl.isEmpty) {
    throw ApiException('No server is configured yet.');
  }
  final client = ApiClient(storage: storage, baseUrl: baseUrl);
  final raw = await client.listPersonEvents(id);
  return raw.map(PersonEvent.fromJson).toList();
});
