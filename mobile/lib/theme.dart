import 'package:flutter/material.dart';

class AppTheme {
  static const _seed = Color(0xFF5B4CF2);
  static const _seed2 = Color(0xFFFF6B6B);

  static const _lightScaffold = Color(0xFFF7F7FB);
  static const _darkScaffold = Color(0xFF111114);
  static const _darkSurface = Color(0xFF1E1E24);

  static ThemeData light() {
    final scheme = ColorScheme.fromSeed(
      seedColor: _seed,
      brightness: Brightness.light,
      primary: _seed,
      secondary: const Color(0xFF00C2A8),
      tertiary: _seed2,
    );
    return _base(
      scheme: scheme,
      scaffold: _lightScaffold,
      surface: Colors.white,
      appBarBackground: scheme.surface,
      navigationBackground: Colors.white,
    );
  }

  static ThemeData dark() {
    final scheme = ColorScheme.fromSeed(
      seedColor: _seed,
      brightness: Brightness.dark,
      primary: const Color(0xFF9A8CFF),
      secondary: const Color(0xFF4ECDC4),
      tertiary: const Color(0xFFFF8E8E),
    );
    return _base(
      scheme: scheme,
      scaffold: _darkScaffold,
      surface: _darkSurface,
      appBarBackground: _darkSurface,
      navigationBackground: _darkSurface,
    );
  }

  static ThemeData _base({
    required ColorScheme scheme,
    required Color scaffold,
    required Color surface,
    required Color appBarBackground,
    required Color navigationBackground,
  }) {
    return ThemeData(
      useMaterial3: true,
      colorScheme: scheme,
      scaffoldBackgroundColor: scaffold,
      appBarTheme: AppBarTheme(
        backgroundColor: appBarBackground,
        surfaceTintColor: Colors.transparent,
        elevation: 0,
        scrolledUnderElevation: 1,
        centerTitle: false,
        titleTextStyle: TextStyle(
          fontSize: 22,
          fontWeight: FontWeight.w800,
          color: scheme.onSurface,
          letterSpacing: -0.5,
        ),
        iconTheme: IconThemeData(color: scheme.onSurface),
      ),
      cardTheme: CardThemeData(
        elevation: 0,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(20)),
        color: surface,
      ),
      bottomSheetTheme: BottomSheetThemeData(
        backgroundColor: surface,
        surfaceTintColor: Colors.transparent,
        showDragHandle: true,
        dragHandleColor: scheme.outlineVariant,
        shape: const RoundedRectangleBorder(
            borderRadius: BorderRadius.vertical(top: Radius.circular(24))),
      ),
      filledButtonTheme: FilledButtonThemeData(
        style: FilledButton.styleFrom(
          shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
          padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 14),
          textStyle: const TextStyle(fontWeight: FontWeight.w700, fontSize: 15),
        ),
      ),
      chipTheme: ChipThemeData(
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(20)),
        side: BorderSide.none,
        labelStyle: TextStyle(fontWeight: FontWeight.w600, color: scheme.onSurfaceVariant),
      ),
      navigationBarTheme: NavigationBarThemeData(
        backgroundColor: navigationBackground,
        surfaceTintColor: Colors.transparent,
        indicatorColor: scheme.primaryContainer,
        labelTextStyle: WidgetStateProperty.resolveWith((states) {
          final selected = states.contains(WidgetState.selected);
          return TextStyle(
            fontWeight: FontWeight.w600,
            fontSize: 12,
            color: selected ? scheme.onSurface : scheme.onSurfaceVariant,
          );
        }),
      ),
      snackBarTheme: SnackBarThemeData(
        behavior: SnackBarBehavior.floating,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
      ),
    );
  }
}

/// Semantic success colours that adapt to light and dark themes. Material's
/// ColorScheme has no success role, so the green pair lives here instead of
/// hard-coded light-only values in widgets.
class AppSemanticColors {
  static bool _dark(BuildContext context) => Theme.of(context).brightness == Brightness.dark;

  static Color successContainer(BuildContext context) =>
      _dark(context) ? const Color(0xFF1F3A2C) : const Color(0xFFE6F4EA);

  static Color onSuccessContainer(BuildContext context) =>
      _dark(context) ? const Color(0xFFA8E6BC) : const Color(0xFF1B5E20);
}
