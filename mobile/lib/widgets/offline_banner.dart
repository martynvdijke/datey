import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../providers/auth_provider.dart';

/// Small strip shown while a stored session exists but the server cannot be
/// reached. The user stays signed in; tapping Retry re-runs session validation.
class OfflineBanner extends ConsumerWidget {
  const OfflineBanner({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final unreachable =
        ref.watch(authStateProvider).value?.unreachable ?? false;
    if (!unreachable) return const SizedBox.shrink();

    final scheme = Theme.of(context).colorScheme;
    return Material(
      color: scheme.secondaryContainer,
      child: SafeArea(
        bottom: false,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(12, 6, 6, 6),
          child: Row(
            children: [
              Icon(Icons.cloud_off, size: 18, color: scheme.onSecondaryContainer),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  "Can't reach the server. You're still signed in.",
                  style: TextStyle(fontSize: 12, color: scheme.onSecondaryContainer),
                ),
              ),
              TextButton(
                onPressed: () => ref
                    .read(authStateProvider.notifier)
                    .validateSession(silent: true),
                child: const Text('Retry'),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
