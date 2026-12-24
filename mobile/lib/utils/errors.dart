import 'dart:io';

import 'package:dio/dio.dart';

import '../services/api_client.dart';

/// Turns an error into short, friendly copy that is safe to show to the user.
///
/// API exceptions already carry a message written for people. Network errors
/// are translated into a sentence instead of leaking `DioException` details.
/// A plain `Exception('...')` with a short, readable message keeps that message
/// so screens and tests that throw local errors still get useful copy.
String friendlyError(Object error, {String fallback = 'Something went wrong. Please try again.'}) {
  if (error is ApiException) return error.message;

  if (error is DioException) {
    switch (error.type) {
      case DioExceptionType.connectionTimeout:
      case DioExceptionType.sendTimeout:
      case DioExceptionType.receiveTimeout:
      case DioExceptionType.transformTimeout:
        return 'The server took too long to respond. Please try again.';
      case DioExceptionType.connectionError:
        return 'Could not connect to the server. Check your connection and try again.';
      case DioExceptionType.badCertificate:
        return 'The server’s security certificate could not be verified.';
      case DioExceptionType.cancel:
        return 'The request was cancelled. Please try again.';
      case DioExceptionType.badResponse:
        final message = _messageFromMap(error.response?.data);
        if (message != null) return message;
        return fallback;
      case DioExceptionType.unknown:
        if (error.error is SocketException) {
          return 'Could not connect to the server. Check your connection and try again.';
        }
        return fallback;
    }
  }

  if (error is SocketException) {
    return 'Could not connect to the server. Check your connection and try again.';
  }

  if (error is Exception) {
    final raw = error.toString().trim();
    final message =
        raw.startsWith('Exception: ') ? raw.substring('Exception: '.length).trim() : raw;
    if (message.isNotEmpty &&
        !message.contains('\n') &&
        !message.contains('DioException') &&
        message.length <= 160) {
      return message;
    }
  }
  return fallback;
}

/// Extracts a human-readable message from a JSON error payload, if present.
String? errorMessageFromData(dynamic data) => _messageFromMap(data);

String? _messageFromMap(dynamic data) {
  if (data is! Map) return null;
  final message = data['message'];
  if (message is String && message.trim().isNotEmpty) return message.trim();
  final error = data['error'];
  if (error is String && error.trim().isNotEmpty) return error.trim();
  return null;
}

/// Safe, friendly text for a failed sign-in response.
///
/// Servers normally return `{"message": "..."}`; anything else (HTML, a bare
/// string, null) falls back to a readable sentence based on the status code.
String loginErrorMessage(int? status, dynamic data) {
  final message = _messageFromMap(data);
  if (message != null) return message;
  switch (status) {
    case 400:
      return 'Enter your username and password.';
    case 401:
    case 403:
      return 'Incorrect username or password.';
    case 429:
      return 'Too many sign-in attempts. Please wait a moment and try again.';
    default:
      return 'Sign in failed. Please try again.';
  }
}
