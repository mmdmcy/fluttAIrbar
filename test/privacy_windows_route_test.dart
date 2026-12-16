import 'dart:convert';
import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/privacy_windows.dart';

void main() {
  Map<String, Object> fixture() => {
    for (final name in [
      'Hermes Agent',
      'Kimi',
      'ZCode',
      'zcode-runtime-host',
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
      'Gemini',
      'GeminiAppLauncher',
      'GeminiCrashpadHandler',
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
  test('desktop privacy fields are tri-state, never raw config', () {
    final raw = fixture();
    Map settings() => parseWindowsPrivacy(jsonEncode(raw))['settings'] as Map;
    for (final key in ['dshProfileSessionLog', 'geminiDiagnostics']) {
      expect(settings()[key], 'unknown');
      raw[key] = 'false';
      expect(settings()[key], 'false');
      raw[key] = 'true';
      expect(settings()[key], 'true');
      raw[key] = 'sensitive-value';
      expect(settings, throwsFormatException);
      raw.remove(key);
    }
  });
  test('failed enumeration cannot silently report every app absent', () {
    expect(windowsProbe, contains(r'Get-Process -ErrorAction Stop'));
    expect(windowsProbe, contains(r'$PID -notin $all.Id'));
    final raw = fixture();
    final parsed = parseWindowsPrivacy(jsonEncode(raw));
    expect(parsed['scope'], contains('Zero cannot establish inactivity'));
    final apps = parsed['apps'] as Map;
    expect(apps['ZCode']['nonLoopbackTcp'], isNull);
    raw['ZCode'] = ['unknown', -1, 0, 0, ''];
    expect(() => parseWindowsPrivacy(jsonEncode(raw)), throwsFormatException);
  });
  test('ZCode and its runtime have independent, filtered signals', () {
    final raw = fixture();
    raw['ZCode'] = ['4.2.1', 4, 0, 0, ''];
    raw['zcode-runtime-host'] = ['unknown', 2, 1, 0, 'z.ai'];
    final apps = parseWindowsPrivacy(jsonEncode(raw))['apps'] as Map;
    expect(apps['ZCode']['nonLoopbackTcp'], 0);
    expect(apps['zcode-runtime-host']['nonLoopbackTcp'], 1);
    raw['zcode-runtime-host'] = ['unknown', 2, 1, 0, 'z.ai.example'];
    expect(() => parseWindowsPrivacy(jsonEncode(raw)), throwsFormatException);
  });
  test('Gemini desktop and helpers keep independent traffic counts', () {
    final raw = fixture();
    raw['Gemini'] = ['1.27.4', 6, 2, 0, 'gemini.google.com'];
    raw['GeminiCrashpadHandler'] = ['1.0.0.0', 1, 0, 0, ''];
    final apps = parseWindowsPrivacy(jsonEncode(raw))['apps'] as Map;
    expect(apps['Gemini']['nonLoopbackTcp'], 2);
    expect(apps['GeminiCrashpadHandler']['nonLoopbackTcp'], 0);
    expect(apps.containsKey('GeminiAppLauncher'), true);
  });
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
