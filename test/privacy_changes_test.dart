import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/privacy_changes.dart';

void main() {
  Map sample(String v, int count) => {
    'schema': 'fluttairbar.privacy.v1',
    'observedAt': '2026-01-01',
    'apps': {
      'Claude': {
        'fileVersion': v,
        'processes': count,
        'nonLoopbackListeners': 0,
      },
    },
  };
  test('running status and version evidence are distinct', () {
    final before = sample('1', 3);
    expect(privacyChanges(before, sample('1', 2)), isEmpty);
    expect(
      privacyChanges(before, sample('2', 2)).values,
      contains('version changed'),
    );
    expect(privacyChanges(before, sample('unknown', 0)).values, [
      'no longer observed',
    ]);
    expect(privacyChanges(before, sample('unknown', 2)).values, [
      'version visibility changed',
    ]);
  });
  test('never echo untrusted history', () {
    final before = sample('private-value', 1)
      ..['settings'] = {'private-field': 'private', 'send': 'private'};
    final result = privacyChanges(
      before,
      sample('1', 1)..['settings'] = {'send': 'false'},
    );
    expect(result.toString(), isNot(contains('private')));
    expect(result['settings.send'], 'changed');
    expect(() => privacyChanges({}, before), throwsFormatException);
    expect(() => privacyChanges(before, {}), throwsFormatException);
  });
}
