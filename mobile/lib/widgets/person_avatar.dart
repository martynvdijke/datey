import 'dart:convert';

import 'package:cached_network_image/cached_network_image.dart';
import 'package:flutter/material.dart';

import '../services/storage_service.dart';

/// Resolved avatar URL and the credentials/cache scope needed to load it.
@immutable
class PersonAvatarSource {
  const PersonAvatarSource({
    required this.url,
    required this.headers,
    required this.cacheKey,
  });

  final String url;
  final Map<String, String> headers;
  final String cacheKey;
}

/// Resolves an avatar URL only when a session is available.
///
/// Profile photos are protected by the server session, so an unauthenticated
/// request gets redirected to the login page and that HTML would be cached as
/// the image. Resolving the URL and credentials together lets the widget wait
/// until both are ready before creating the image request.
Future<PersonAvatarSource?> resolvePersonAvatarSource({
  required String? photoUrl,
  StorageService? storage,
}) async {
  if (photoUrl == null || photoUrl.isEmpty) return null;
  final service = storage ?? StorageService();
  try {
    final session = await service.getSession();
    if (session == null || session.isEmpty) return null;

    final String resolvedUrl;
    if (photoUrl.startsWith('http')) {
      resolvedUrl = photoUrl;
    } else {
      final baseUrl = await service.getBaseUrl();
      if (baseUrl == null || baseUrl.isEmpty) return null;
      final base = baseUrl.endsWith('/')
          ? baseUrl.substring(0, baseUrl.length - 1)
          : baseUrl;
      resolvedUrl = '$base$photoUrl';
    }

    final csrf = await service.getCsrf();
    final cookie = [
      'session=$session',
      if (csrf != null && csrf.isNotEmpty) 'csrf_token=$csrf',
    ].join('; ');

    return PersonAvatarSource(
      url: resolvedUrl,
      headers: {'Cookie': cookie},
      cacheKey: _avatarCacheKey(resolvedUrl, session),
    );
  } catch (_) {
    return null;
  }
}

/// Stable cache key scoped to the URL and session without exposing the session
/// token. It also bypasses any legacy cache entries stored under the bare URL.
String _avatarCacheKey(String url, String session) {
  final bytes = utf8.encode('$url\n$session');
  var first = 0x811c9dc5;
  var second = 0x9e3779b9;
  for (final byte in bytes) {
    first = ((first ^ byte) * 16777619) & 0xffffffff;
    second = (second * 31 + byte) & 0xffffffff;
  }
  final hexFirst = first.toRadixString(16).padLeft(8, '0');
  final hexSecond = second.toRadixString(16).padLeft(8, '0');
  return 'person-avatar-$hexFirst$hexSecond';
}

class PersonAvatar extends StatefulWidget {
  final String? photoUrl;
  final String name;
  final double radius;
  final StorageService? storage;
  const PersonAvatar({
    super.key,
    this.photoUrl,
    required this.name,
    this.radius = 24,
    this.storage,
  });

  @override
  State<PersonAvatar> createState() => _PersonAvatarState();
}

class _PersonAvatarState extends State<PersonAvatar> {
  late Future<PersonAvatarSource?> _source;

  @override
  void initState() {
    super.initState();
    _source = _resolve();
  }

  @override
  void didUpdateWidget(covariant PersonAvatar oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.photoUrl != widget.photoUrl ||
        oldWidget.storage != widget.storage) {
      _source = _resolve();
    }
  }

  Future<PersonAvatarSource?> _resolve() {
    return resolvePersonAvatarSource(
      photoUrl: widget.photoUrl,
      storage: widget.storage,
    );
  }

  String _initials(String n) {
    final parts = n
        .trim()
        .split(RegExp(r'\s+'))
        .where((p) => p.isNotEmpty)
        .toList();
    if (parts.isEmpty) return '?';
    if (parts.length == 1) return parts.first.characters.first.toUpperCase();
    return (parts.first.characters.first + parts.last.characters.first)
        .toUpperCase();
  }

  @override
  Widget build(BuildContext context) {
    final initials = _initials(widget.name);
    final scheme = Theme.of(context).colorScheme;
    return FutureBuilder<PersonAvatarSource?>(
      future: _source,
      builder: (context, snapshot) {
        final source = snapshot.connectionState == ConnectionState.done
            ? snapshot.data
            : null;
        if (source == null) return _fallback(context, initials, scheme);
        return ClipOval(
          child: CachedNetworkImage(
            imageUrl: source.url,
            cacheKey: source.cacheKey,
            httpHeaders: source.headers,
            width: widget.radius * 2,
            height: widget.radius * 2,
            fit: BoxFit.cover,
            placeholder: (_, _) => _fallback(context, initials, scheme),
            errorWidget: (_, _, _) => _fallback(context, initials, scheme),
          ),
        );
      },
    );
  }

  Widget _fallback(BuildContext context, String initials, ColorScheme scheme) {
    // generate deterministic color from name
    final hash = widget.name.hashCode;
    final hue = (hash % 360).abs().toDouble();
    final bg = HSLColor.fromAHSL(1, hue, 0.6, 0.55).toColor();
    return CircleAvatar(
      radius: widget.radius,
      backgroundColor: bg,
      child: Text(
        initials,
        style: TextStyle(
          color: Colors.white,
          fontWeight: FontWeight.w800,
          fontSize: widget.radius * 0.7,
        ),
      ),
    );
  }
}
