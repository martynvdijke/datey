import 'package:flutter_riverpod/legacy.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../models/person_card.dart';
import '../services/api_client.dart';
import '../services/storage_service.dart';
import '../utils/errors.dart';

class PeopleQuery {
  final String q;
  final int? group;
  const PeopleQuery({this.q = '', this.group});
  @override
  bool operator ==(Object other) => other is PeopleQuery && other.q == q && other.group == group;
  @override
  int get hashCode => Object.hash(q, group);
}

class PeopleState {
  final List<PersonCard> people;
  final List<Group> groups;
  final int total;
  const PeopleState({required this.people, required this.groups, required this.total});
}

final peopleQueryProvider = StateProvider<PeopleQuery>((ref) => const PeopleQuery());

final peopleProvider = FutureProvider<PeopleState>((ref) async {
  final q = ref.watch(peopleQueryProvider);
  final storage = StorageService();
  final baseUrl = await storage.getBaseUrl();
  if (baseUrl == null || baseUrl.isEmpty) {
    throw ApiException('No server is configured yet.');
  }
  final client = ApiClient(storage: storage, baseUrl: baseUrl);
  final resp = await client.getPeople(q: q.q, group: q.group);
  if (resp.statusCode == 200 && resp.data is Map) {
    final m = Map<String, dynamic>.from(resp.data as Map);
    final people = (m['people'] as List<dynamic>? ?? [])
        .whereType<Map>()
        .map((e) => PersonCard.fromJson(Map<String, dynamic>.from(e)))
        .toList();
    final groups = (m['groups'] as List<dynamic>? ?? [])
        .whereType<Map>()
        .map((e) => Group.fromJson(Map<String, dynamic>.from(e)))
        .toList();
    final total = (m['total'] as num?)?.toInt() ?? people.length;
    return PeopleState(people: people, groups: groups, total: total);
  }
  throw ApiException(errorMessageFromData(resp.data) ?? 'Could not load people.');
});

final groupsProvider = FutureProvider<List<Group>>((ref) async {
  final storage = StorageService();
  final baseUrl = await storage.getBaseUrl();
  if (baseUrl == null || baseUrl.isEmpty) {
    throw ApiException('No server is configured yet.');
  }
  final client = ApiClient(storage: storage, baseUrl: baseUrl);
  final resp = await client.getGroups();
  if (resp.statusCode == 200 && resp.data is Map) {
    return (resp.data['groups'] as List<dynamic>? ?? [])
        .whereType<Map>()
        .map((e) => Group.fromJson(Map<String, dynamic>.from(e)))
        .toList();
  }
  throw ApiException(errorMessageFromData(resp.data) ?? 'Could not load groups.');
});
