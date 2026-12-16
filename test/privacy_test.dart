import 'dart:convert';
import 'dart:io';
import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/cli.dart';
import 'package:fluttairbar/cli/privacy_command.dart';
import 'package:fluttairbar/cli/privacy_windows.dart';

void main() {
  test('scope and settings are explicit and unknown values stay private', () {
    final signals = codexSignals(
      '[analytics]\nenabled=false\n[feedback]\nenabled=true\n[otel]\nmetrics_exporter="none"\nexporter="not-for-output"',
    );
    expect(signals['analytics.enabled'], 'false');
    expect(signals['feedback.enabled'], 'true');
    expect(signals['otel.metrics_exporter'], 'none');
    expect(signals['otel.exporter'], 'other');
    expect(signals['history.persistence'], 'unset');
    expect(jsonEncode(signals), isNot(contains('not-for-output')));
  });
  test(
    'never executes PATH candidates or follows a linked config',
    () {
      final dir = Directory.systemTemp.createTempSync();
      addTearDown(() => dir.deleteSync(recursive: true));
      final fake = File('${dir.path}/codex')
        ..writeAsStringSync('[feedback]\nenabled=true');
      Link('${dir.path}/config.toml').createSync(fake.path);
      final snapshot = localPrivacy({
        'PATH': dir.path,
        'CODEX_HOME': dir.path,
        'DO_NOT_TRACK': 'private-value',
      });
      expect((snapshot['commands'] as Map)['codex'], true);
      expect((snapshot['codex'] as Map)['status'], 'unavailable');
      expect(jsonEncode(snapshot), isNot(contains(dir.path)));
      expect(jsonEncode(snapshot), isNot(contains('private-value')));
    },
    skip: Platform.isWindows,
  );
  test(
    'count sockets once and omit loopback, ambiguous runtimes and addresses',
    () {
      final result = tcpCounts(
        '''
0 0 192.0.2.1:20 192.0.2.2:443 users:(("codex",pid=3,fd=5),("codex",pid=4,fd=7))
0 0 127.0.0.1:20 127.0.0.2:40 users:(("codex",pid=3,fd=5))
0 0 [::1]:20 [::1]:40 users:(("codex",pid=3,fd=5))
0 0 192.0.2.1:20 192.0.2.2:443 users:(("node",pid=9,fd=1))
''',
        ['codex', 'hermes'],
      );
      expect(result, {'codex': 1, 'hermes': 0});
    },
  );
  test(
    'remote rows reject unrecognised values and never forward arbitrary data',
    () {
      final row = <Object>['1.2.3', 2, 1, -1, 'kimi.com'];
      final data = {
        'Kimi': row,
        'Hermes Agent': row,
        'DeepSeek Harness': row,
        for (final app in [
          'Claude',
          'kimi-webbridge',
          'ZCode',
          'zcode-runtime-host',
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
          app: row,
        for (final name in [
          'sharedMetrics',
          'sendMetrics',
          'DO_NOT_TRACK',
          'DSH_TELEMETRY_DISABLED',
          'DSH_TELEMETRY_MODE',
          'KIMI_DISABLE_TELEMETRY',
          'OTEL_SDK_DISABLED',
          'CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC',
          'DISABLE_TELEMETRY',
          'DISABLE_ERROR_REPORTING',
        ])
          name: 'unknown',
        'extra': 'hidden',
      };
      final report = parseWindowsPrivacy(jsonEncode(data));
      expect(jsonEncode(report), isNot(contains('hidden')));
      expect(jsonEncode(report), contains('"nonLoopbackListeners":null'));
      expect(
        (report['apps'] as Map).keys,
        containsAll(['Claude', 'zed', 'kimi-webbridge']),
      );
      row.last = 'private.example';
      expect(
        () => parseWindowsPrivacy(jsonEncode(data)),
        throwsFormatException,
      );
      row.last = '';
      row[1] = -1;
      expect(
        () => parseWindowsPrivacy(jsonEncode(data)),
        throwsFormatException,
      );
    },
  );
  test('invalid device and mutating flags fail before any probe', () async {
    for (final args in [
      ['--windows-device', '--help-me'],
      ['--windows-device', 'bad;name'],
      ['--update'],
    ]) {
      expect(
        await runCli(
          ['privacy', ...args],
          out: StringBuffer(),
          err: StringBuffer(),
        ),
        64,
      );
    }
  });
}
