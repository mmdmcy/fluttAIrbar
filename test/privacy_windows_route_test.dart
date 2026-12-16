import 'dart:convert';
import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/privacy_windows.dart';

void main() {
  Map<String, Object> fixture() => {
    for (final name in [
      'Hermes Agent',
      'Kimi',
      'DeepSeek Harness',
      'Claude',
      'kimi-webbridge',
      'zed',
      'Cursor',
      'Code',
      'ChatGPT',
      'Ollama',
      'codex',
      'claude-code',
      'opencode',
      'dsh',
    ])
      name: ['unknown', 0, -1, -1, ''],
    for (final key in [
      'DO_NOT_TRACK',
      'DSH_TELEMETRY_DISABLED',
      'DSH_TELEMETRY_MODE',
      'KIMI_DISABLE_TELEMETRY',
      'OTEL_SDK_DISABLED',
      'CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC',
      'DISABLE_TELEMETRY',
      'DISABLE_ERROR_REPORTING',
      'sharedMetrics',
      'sendMetrics',
    ])
      key: 'unknown',
  };
  test('old probes default new settings to unknown', () {
    final settings =
        parseWindowsPrivacy(jsonEncode(fixture()))['settings'] as Map;
    expect(settings['hermesProvider'], 'unknown');
    expect(settings['zedMetrics'], 'unknown');
    expect(settings['zedDiagnostics'], 'unknown');
  });
  test('only allowlisted provider and boolean signals cross the boundary', () {
    final data = fixture()
      ..addAll({
        'hermesProvider': 'openai',
        'zedMetrics': 'false',
        'zedDiagnostics': 'true',
      });
    final settings = parseWindowsPrivacy(jsonEncode(data))['settings'] as Map;
    expect(settings['hermesProvider'], 'openai');
    expect(settings['zedMetrics'], 'false');
    expect(settings['zedDiagnostics'], 'true');
    data['hermesProvider'] = 'private value';
    expect(() => parseWindowsPrivacy(jsonEncode(data)), throwsFormatException);
    data['hermesProvider'] = 'unknown';
    data['zedMetrics'] = 'private value';
    expect(() => parseWindowsPrivacy(jsonEncode(data)), throwsFormatException);
  });
}
