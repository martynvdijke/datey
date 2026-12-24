import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../providers/auth_provider.dart';
import '../providers/people_provider.dart';
import '../services/api_client.dart';
import '../services/storage_service.dart';
import '../utils/errors.dart';
import '../utils/formatters.dart';
import '../widgets/app_sheet.dart';
import '../widgets/person_avatar.dart';
import '../widgets/empty_state.dart';
import '../widgets/person_form_sheet.dart';

class PeopleScreen extends ConsumerStatefulWidget {
  const PeopleScreen({super.key});
  @override
  ConsumerState<PeopleScreen> createState() => _PeopleScreenState();
}

class _PeopleScreenState extends ConsumerState<PeopleScreen> {
  final _searchCtrl = TextEditingController();
  Timer? _searchDebounce;
  bool _syncingCardDav = false;
  bool _syncingImmich = false;

  bool get _syncing => _syncingCardDav || _syncingImmich;

  @override
  void dispose() {
    _searchDebounce?.cancel();
    _searchCtrl.dispose();
    super.dispose();
  }

  void _applyQuery(String raw, {bool immediate = false}) {
    _searchDebounce?.cancel();
    final q = raw.trim();
    void update() {
      if (!mounted) return;
      final group = ref.read(peopleQueryProvider).group;
      ref.read(peopleQueryProvider.notifier).state = PeopleQuery(q: q, group: group);
    }

    if (immediate) {
      update();
    } else {
      _searchDebounce = Timer(const Duration(milliseconds: 300), update);
    }
  }

  void _clearSearch() {
    _searchDebounce?.cancel();
    _searchCtrl.clear();
    setState(() {});
    final group = ref.read(peopleQueryProvider).group;
    ref.read(peopleQueryProvider.notifier).state = PeopleQuery(group: group);
  }

  Future<void> _refreshPeople() async {
    final refreshed = ref.refresh(peopleProvider.future);
    try {
      await refreshed;
    } catch (_) {
      // Error is shown by the provider's error state.
    }
  }

  void _showMessage(String message, {bool isError = false}) {
    if (!mounted) return;
    final scheme = Theme.of(context).colorScheme;
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text(message, style: isError ? TextStyle(color: scheme.onErrorContainer) : null),
        backgroundColor: isError ? scheme.errorContainer : null,
      ),
    );
  }

  Future<void> _sync(String which) async {
    setState(() {
      if (which == 'carddav') _syncingCardDav = true;
      if (which == 'immich') _syncingImmich = true;
    });
    try {
      final storage = StorageService();
      final baseUrl = await storage.getBaseUrl();
      if (baseUrl == null || baseUrl.isEmpty) {
        throw ApiException('No server is configured yet.');
      }
      final client = ApiClient(storage: storage, baseUrl: baseUrl);
      final resp = which == 'carddav' ? await client.syncCardDav() : await client.syncImmich();
      if (resp.statusCode == 200 && resp.data is Map) {
        final m = Map<String, dynamic>.from(resp.data as Map);
        String msg;
        if (which == 'carddav') {
          msg = 'CardDAV synced: pulled ${m['pulled'] ?? 0}, pushed ${m['pushed'] ?? 0}.';
        } else {
          msg = 'Immich synced: scanned ${m['scanned'] ?? 0}, updated ${m['updated'] ?? 0}.';
        }
        final errs = m['errors'];
        if (errs is List && errs.isNotEmpty) {
          msg += ' ${errs.length} ${errs.length == 1 ? 'error' : 'errors'}.';
        }
        _showMessage(msg);
        ref.invalidate(peopleProvider);
      } else {
        final fallback = which == 'carddav'
            ? 'CardDAV sync failed. Please try again.'
            : 'Immich sync failed. Please try again.';
        _showMessage(errorMessageFromData(resp.data) ?? fallback, isError: true);
      }
    } catch (e) {
      _showMessage(
        friendlyError(e,
            fallback: 'Could not reach the server. Check your connection and try again.'),
        isError: true,
      );
    } finally {
      if (mounted) {
        setState(() {
          _syncingCardDav = false;
          _syncingImmich = false;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final async = ref.watch(peopleProvider);
    final query = ref.watch(peopleQueryProvider);
    final user = ref.watch(currentUserProvider);
    final isAdmin = user?.isAdmin ?? false;
    final scheme = Theme.of(context).colorScheme;
    final data = async.hasValue ? async.value : null;

    return Scaffold(
      appBar: AppBar(
        title: const Text('People'),
        bottom: PreferredSize(
          preferredSize: const Size.fromHeight(64),
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
            child: TextField(
              controller: _searchCtrl,
              textInputAction: TextInputAction.search,
              decoration: InputDecoration(
                hintText: 'Search by name…',
                prefixIcon: const Icon(Icons.search),
                suffixIcon: _searchCtrl.text.isNotEmpty
                    ? IconButton(
                        tooltip: 'Clear search',
                        icon: const Icon(Icons.clear),
                        onPressed: _clearSearch)
                    : null,
                filled: true,
                fillColor: scheme.surfaceContainerHighest,
                border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(14), borderSide: BorderSide.none),
                contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
              ),
              onChanged: (v) {
                setState(() {});
                _applyQuery(v);
              },
              onSubmitted: (v) => _applyQuery(v, immediate: true),
            ),
          ),
        ),
      ),
      floatingActionButton: FloatingActionButton.extended(
        onPressed: () => showAppSheet<void>(
          context: context,
          builder: (_) => PersonFormSheet(onSaved: () => ref.invalidate(peopleProvider)),
        ),
        icon: const Icon(Icons.person_add_alt_1),
        label: const Text('Add person'),
      ),
      body: Column(
        children: [
          // Group filter chips
          if (data != null && data.groups.isNotEmpty)
            SizedBox(
              height: 44,
              child: ListView(
                scrollDirection: Axis.horizontal,
                padding: const EdgeInsets.symmetric(horizontal: 16),
                children: [
                  ChoiceChip(
                    label: const Text('All'),
                    selected: query.group == null,
                    onSelected: (_) =>
                        ref.read(peopleQueryProvider.notifier).state = PeopleQuery(q: query.q),
                  ),
                  const SizedBox(width: 8),
                  ...data.groups.map(
                    (g) => Padding(
                      padding: const EdgeInsets.only(right: 8),
                      child: ChoiceChip(
                        label: Text('${g.name} · ${g.memberCount}'),
                        selected: query.group == g.id,
                        onSelected: (_) =>
                            ref.read(peopleQueryProvider.notifier).state = PeopleQuery(
                          q: query.q,
                          group: g.id == query.group ? null : g.id,
                        ),
                      ),
                    ),
                  ),
                ],
              ),
            ),
          // Admin-only sync row
          if (isAdmin)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
              child: Row(
                children: [
                  Expanded(
                    child: OutlinedButton.icon(
                      onPressed: _syncing ? null : () => _sync('carddav'),
                      icon: _syncingCardDav
                          ? const SizedBox(
                              width: 16,
                              height: 16,
                              child: CircularProgressIndicator(strokeWidth: 2))
                          : const Icon(Icons.contacts, size: 18),
                      label: const Text('Sync CardDAV'),
                    ),
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: OutlinedButton.icon(
                      onPressed: _syncing ? null : () => _sync('immich'),
                      icon: _syncingImmich
                          ? const SizedBox(
                              width: 16,
                              height: 16,
                              child: CircularProgressIndicator(strokeWidth: 2))
                          : const Icon(Icons.photo_library, size: 18),
                      label: const Text('Sync Immich'),
                    ),
                  ),
                ],
              ),
            ),
          const SizedBox(height: 8),
          Expanded(
            child: async.when(
              skipLoadingOnReload: true,
              loading: () => const LoadingView(),
              error: (e, _) => ErrorView(
                message: friendlyError(e, fallback: 'Could not load people. Pull to try again.'),
                onRetry: () => ref.invalidate(peopleProvider),
              ),
              data: (data) {
                final queryText = query.q.trim();
                final hasQuery = queryText.isNotEmpty;
                final count = data.total;
                final countLabel = hasQuery
                    ? '$count ${count == 1 ? 'result' : 'results'}'
                    : '$count ${count == 1 ? 'person' : 'people'}';
                return Column(
                  children: [
                    if (async.isLoading) const LinearProgressIndicator(minHeight: 2),
                    Padding(
                      padding: const EdgeInsets.fromLTRB(20, 2, 20, 4),
                      child: Row(
                        children: [
                          Text(
                            countLabel,
                            style: TextStyle(
                                fontSize: 12,
                                fontWeight: FontWeight.w700,
                                color: scheme.onSurfaceVariant),
                          ),
                          if (hasQuery) ...[
                            const SizedBox(width: 6),
                            Expanded(
                              child: Text(
                                'for “$queryText”',
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(fontSize: 12, color: scheme.onSurfaceVariant),
                              ),
                            ),
                          ],
                        ],
                      ),
                    ),
                    Expanded(
                      child: RefreshIndicator(
                        onRefresh: _refreshPeople,
                        child: data.people.isEmpty
                            ? ListView(
                                physics: const AlwaysScrollableScrollPhysics(),
                                padding: const EdgeInsets.symmetric(horizontal: 16),
                                children: [
                                  const SizedBox(height: 48),
                                  EmptyState(
                                    icon: Icons.people_outline,
                                    title: 'No people found',
                                    subtitle: hasQuery
                                        ? 'No matches for “$queryText”. Try a different name or group filter.'
                                        : 'Add people to see birthdays and anniversaries here.',
                                  ),
                                ],
                              )
                            : ListView.separated(
                                physics: const AlwaysScrollableScrollPhysics(),
                                padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
                                itemCount: data.people.length,
                                separatorBuilder: (_, _) => const SizedBox(height: 10),
                                itemBuilder: (context, i) {
                                  final p = data.people[i];
                                  return Card(
                                    child: ListTile(
                                      contentPadding: const EdgeInsets.fromLTRB(12, 8, 12, 8),
                                      leading: PersonAvatar(
                                          photoUrl: p.photoUrl, name: p.name, radius: 24),
                                      title: Text(p.name,
                                          style: const TextStyle(fontWeight: FontWeight.w700)),
                                      subtitle: Column(
                                        crossAxisAlignment: CrossAxisAlignment.start,
                                        children: [
                                          if (p.tags.isNotEmpty)
                                            Padding(
                                              padding: const EdgeInsets.only(top: 4),
                                              child: Wrap(
                                                spacing: 6,
                                                runSpacing: 4,
                                                children: p.tags
                                                    .map(
                                                      (t) => Container(
                                                        padding: const EdgeInsets.symmetric(
                                                            horizontal: 7, vertical: 2),
                                                        decoration: BoxDecoration(
                                                          color: scheme.surfaceContainerHighest,
                                                          borderRadius: BorderRadius.circular(20),
                                                        ),
                                                        child: Text(
                                                          t,
                                                          style: TextStyle(
                                                            fontSize: 11,
                                                            color: scheme.onSurfaceVariant,
                                                          ),
                                                        ),
                                                      ),
                                                    )
                                                    .toList(),
                                              ),
                                            ),
                                          if (p.nextEvent != null)
                                            Padding(
                                              padding: const EdgeInsets.only(top: 4),
                                              child: Row(
                                                children: [
                                                  Icon(Icons.cake_outlined,
                                                      size: 12, color: scheme.onSurfaceVariant),
                                                  const SizedBox(width: 4),
                                                  Text(
                                                    '${eventTypeLabel(p.nextEvent!.type)} · ${countdownText(p.nextEvent!.daysRemaining)}',
                                                    style: TextStyle(
                                                        fontSize: 12,
                                                        color: scheme.onSurfaceVariant),
                                                  ),
                                                ],
                                              ),
                                            ),
                                        ],
                                      ),
                                      trailing: Icon(Icons.chevron_right, color: scheme.outline),
                                      onTap: () => context.push('/people/${p.id}'),
                                    ),
                                  );
                                },
                              ),
                      ),
                    ),
                  ],
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}
