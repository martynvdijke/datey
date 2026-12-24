import 'package:flutter/material.dart';

/// Opens a modal bottom sheet with the app's consistent chrome: drag handle,
/// rounded top, safe-area inset and keyboard padding that lifts the content
/// above the on-screen keyboard.
Future<T?> showAppSheet<T>({required BuildContext context, required WidgetBuilder builder}) {
  return showModalBottomSheet<T>(
    context: context,
    isScrollControlled: true,
    useSafeArea: true,
    showDragHandle: true,
    builder: (sheetContext) {
      return Padding(
        padding: EdgeInsets.only(bottom: MediaQuery.of(sheetContext).viewInsets.bottom),
        child: SafeArea(top: false, child: builder(sheetContext)),
      );
    },
  );
}
