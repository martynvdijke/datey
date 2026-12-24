import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../providers/dashboard_provider.dart';
import '../models/upcoming_event.dart';
import '../utils/errors.dart';
import '../utils/formatters.dart';
import '../widgets/countdown_badge.dart';
import '../widgets/person_avatar.dart';
import '../widgets/empty_state.dart';

class DashboardScreen extends ConsumerWidget {
  const DashboardScreen({super.key});

  Future<void> _refresh(WidgetRef ref) async {
    final refreshed = ref.refresh(dashboardProvider.future);
    try {
      await refreshed;
    } catch (_) {
      // The provider exposes the error state; the indicator just stops.
    }
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final async = ref.watch(dashboardProvider);
    final days = ref.watch(dashboardWindowProvider);
    return Scaffold(
      appBar: AppBar(
        title: const Text('Upcoming'),
        actions: [
          IconButton(
              icon: const Icon(Icons.refresh), onPressed: () => _refresh(ref), tooltip: 'Refresh')
        ],
      ),
      body: Column(
        children: [
          _windowSelector(context, ref, days),
          if (async.isLoading && async.hasValue) const LinearProgressIndicator(minHeight: 2),
          Expanded(
            child: async.when(
              skipLoadingOnReload: true,
              loading: () => const LoadingView(),
              error: (e, _) => ErrorView(
                message: friendlyError(e,
                    fallback: 'Could not load upcoming events. Pull to try again.'),
                onRetry: () => ref.invalidate(dashboardProvider),
              ),
              data: (data) {
                if (data.isEmpty) {
                  return RefreshIndicator(
                    onRefresh: () => _refresh(ref),
                    child: ListView(
                      physics: const AlwaysScrollableScrollPhysics(),
                      padding: const EdgeInsets.symmetric(horizontal: 16),
                      children: [
                        const SizedBox(height: 48),
                        EmptyState(
                          icon: Icons.celebration_outlined,
                          title: 'All caught up',
                          subtitle:
                              'No birthdays or anniversaries in the next $days days.\nAdd people or widen the window to see more.',
                        ),
                      ],
                    ),
                  );
                }
                return RefreshIndicator(
                  onRefresh: () => _refresh(ref),
                  child: ListView(
                    physics: const AlwaysScrollableScrollPhysics(),
                    padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
                    children: [
                      _bucket(context, 'today', data.today, ref),
                      _bucket(context, 'this_week', data.thisWeek, ref),
                      _bucket(context, 'this_month', data.thisMonth, ref),
                      _bucket(context, 'later', data.later, ref),
                    ],
                  ),
                );
              },
            ),
          ),
        ],
      ),
    );
  }

  Widget _windowSelector(BuildContext context, WidgetRef ref, int days) {
    final scheme = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
      child: Container(
        padding: const EdgeInsets.fromLTRB(12, 6, 6, 6),
        decoration: BoxDecoration(
          color: scheme.surfaceContainerHighest.withValues(alpha: 0.55),
          borderRadius: BorderRadius.circular(16),
        ),
        child: Row(
          children: [
            Icon(Icons.date_range_outlined, size: 18, color: scheme.primary),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                'Next $days days',
                overflow: TextOverflow.ellipsis,
                style:
                    TextStyle(fontSize: 13, fontWeight: FontWeight.w700, color: scheme.onSurface),
              ),
            ),
            const SizedBox(width: 8),
            SegmentedButton<int>(
              segments: dashboardWindowOptions
                  .map((d) => ButtonSegment<int>(value: d, label: Text('${d}d')))
                  .toList(),
              selected: {days},
              onSelectionChanged: (selection) {
                if (selection.isNotEmpty) {
                  ref.read(dashboardWindowProvider.notifier).state = selection.first;
                }
              },
              showSelectedIcon: false,
              style: const ButtonStyle(
                visualDensity: VisualDensity.compact,
                tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                textStyle:
                    WidgetStatePropertyAll(TextStyle(fontSize: 12, fontWeight: FontWeight.w700)),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _bucket(BuildContext context, String key, List<UpcomingEvent> events, WidgetRef ref) {
    if (events.isEmpty) return const SizedBox.shrink();
    final scheme = Theme.of(context).colorScheme;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(4, 16, 4, 10),
          child: Row(
            children: [
              Text(
                bucketTitle(key),
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: FontWeight.w800,
                  letterSpacing: 0.6,
                  color: scheme.onSurfaceVariant,
                ),
              ),
              const SizedBox(width: 8),
              Container(
                padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
                decoration: BoxDecoration(
                  color: scheme.surfaceContainerHighest,
                  borderRadius: BorderRadius.circular(20),
                ),
                child: Text(
                  '${events.length}',
                  style: TextStyle(
                      fontSize: 12, fontWeight: FontWeight.w700, color: scheme.onSurfaceVariant),
                ),
              ),
            ],
          ),
        ),
        ...events.map((e) => _eventCard(context, e)),
      ],
    );
  }

  Widget _eventCard(BuildContext context, UpcomingEvent e) {
    final scheme = Theme.of(context).colorScheme;
    final personId = e.personId;
    return Card(
      margin: const EdgeInsets.only(bottom: 12),
      child: InkWell(
        borderRadius: BorderRadius.circular(20),
        onTap: personId == null ? null : () => context.push('/people/$personId'),
        child: Padding(
          padding: const EdgeInsets.all(14),
          child: Row(
            children: [
              if (e.isGroupEvent)
                CircleAvatar(
                  radius: 26,
                  backgroundColor: scheme.secondaryContainer,
                  child: Icon(Icons.groups, color: scheme.onSecondaryContainer),
                )
              else
                PersonAvatar(photoUrl: e.personPhotoUrl, name: e.displayName, radius: 26),
              const SizedBox(width: 14),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        Expanded(
                          child: Text(e.displayName,
                              style: const TextStyle(fontWeight: FontWeight.w800, fontSize: 15)),
                        ),
                        CountdownBadge(daysRemaining: e.daysRemaining),
                      ],
                    ),
                    const SizedBox(height: 4),
                    Wrap(
                      spacing: 6,
                      runSpacing: 4,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: [
                        _metaChip(context, eventTypeLabel(e.type)),
                        if (e.isGroupEvent)
                          _metaChip(context, 'Group', icon: Icons.groups_outlined),
                        if (turningAgeLabel(e.turningAge, e.type) != null)
                          Text(
                            turningAgeLabel(e.turningAge, e.type)!,
                            style: TextStyle(fontSize: 12, color: scheme.onSurfaceVariant),
                          ),
                        if (yearsTogetherLabel(e.yearsTogether, e.type) != null)
                          Text(
                            yearsTogetherLabel(e.yearsTogether, e.type)!,
                            style: TextStyle(fontSize: 12, color: scheme.onSurfaceVariant),
                          ),
                        if (e.memorialLabel != null)
                          Text(e.memorialLabel!,
                              style: TextStyle(fontSize: 12, color: scheme.onSurfaceVariant)),
                      ],
                    ),
                    if (e.isMilestone && e.milestoneLabel != null) ...[
                      const SizedBox(height: 6),
                      MilestoneBadge(label: e.milestoneLabel!),
                    ],
                    if (e.calendarSystem == 'lunar' && e.lunarLabel != null) ...[
                      const SizedBox(height: 6),
                      LunarBadge(label: e.lunarLabel!, isLeap: e.isLeapMonth),
                    ],
                    if (e.description.isNotEmpty) ...[
                      const SizedBox(height: 4),
                      Text(e.description,
                          style: TextStyle(fontSize: 12, color: scheme.onSurfaceVariant)),
                    ],
                  ],
                ),
              ),
              if (personId != null) ...[
                const SizedBox(width: 8),
                Icon(Icons.chevron_right, color: scheme.outline)
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _metaChip(BuildContext context, String label, {IconData? icon}) {
    final scheme = Theme.of(context).colorScheme;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
      decoration: BoxDecoration(
          color: scheme.surfaceContainerHighest, borderRadius: BorderRadius.circular(20)),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (icon != null) ...[
            Icon(icon, size: 11, color: scheme.onSurfaceVariant),
            const SizedBox(width: 3)
          ],
          Text(
            label,
            style: TextStyle(
                fontSize: 11, fontWeight: FontWeight.w600, color: scheme.onSurfaceVariant),
          ),
        ],
      ),
    );
  }
}
