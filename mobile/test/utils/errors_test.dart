import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:datey/services/api_client.dart';
import 'package:datey/utils/errors.dart';

void main() {
  group('friendlyError', () {
    test('uses ApiException message', () {
      expect(friendlyError(ApiException('Could not save.')), 'Could not save.');
    });

    test('keeps a short local exception message', () {
      expect(friendlyError(Exception('network error')), 'network error');
    });

    test('translates Dio connection errors', () {
      final err = DioException(
        requestOptions: RequestOptions(path: '/'),
        type: DioExceptionType.connectionError,
      );
      expect(friendlyError(err), contains('Could not connect'));
    });

    test('reads message from a map response and ignores non-map bodies', () {
      final withMap = DioException(
        requestOptions: RequestOptions(path: '/'),
        type: DioExceptionType.badResponse,
        response: Response(
            requestOptions: RequestOptions(path: '/'),
            statusCode: 500,
            data: {'message': 'Server busy'}),
      );
      expect(friendlyError(withMap), 'Server busy');

      final withHtml = DioException(
        requestOptions: RequestOptions(path: '/'),
        type: DioExceptionType.badResponse,
        response: Response(
            requestOptions: RequestOptions(path: '/'), statusCode: 500, data: '<html>oops</html>'),
      );
      expect(friendlyError(withHtml, fallback: 'Could not load.'), 'Could not load.');
    });

    test('falls back for unreadable exceptions', () {
      expect(friendlyError(StateError('bad'), fallback: 'Something broke.'), 'Something broke.');
    });
  });

  group('loginErrorMessage', () {
    test('handles non-map responses safely', () {
      expect(loginErrorMessage(401, 'Unauthorized'), 'Incorrect username or password.');
      expect(loginErrorMessage(401, null), 'Incorrect username or password.');
      expect(
          loginErrorMessage(429, '<html>Too many</html>'), contains('Too many sign-in attempts'));
      expect(loginErrorMessage(500, ['unexpected']), 'Sign in failed. Please try again.');
      expect(loginErrorMessage(400, null), 'Enter your username and password.');
    });

    test('uses a server message when present and ignores non-string values', () {
      expect(loginErrorMessage(401, {'message': 'Invalid username or password'}),
          'Invalid username or password');
      expect(loginErrorMessage(401, {'message': 42}), 'Incorrect username or password.');
      expect(loginErrorMessage(401, {'error': 'invalid_credentials'}), 'invalid_credentials');
    });
  });

  test('errorMessageFromData reads message or error text', () {
    expect(errorMessageFromData({'message': '  Nope  '}), 'Nope');
    expect(errorMessageFromData({'error': 'bad_request'}), 'bad_request');
    expect(errorMessageFromData('plain'), isNull);
  });
}
