import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/harnesses_command.dart';
import 'package:fluttairbar/services/harness_config.dart';
import 'package:fluttairbar/services/harness_manager.dart';

void main() {
  for (final (label, present, exit, line) in [
    ('healthy', true, 0, 'OpenClaw 2026.11.33: running, backup 1 h ago'),
    ('unhealthy', true, 1, 'OpenClaw 2026.11.33: inactive, backup stale'),
    ('absent', false, 1, ''),
  ]) {
    test('OpenClaw $label and update refusal', () async {
      final temp = Directory.systemTemp.createTempSync('harness-test-');
      addTearDown(() => temp.deleteSync(recursive: true));
      final runner = _Runner(present, exit, line);
      HarnessManager manager(definitions) => HarnessManager(
        definitions: definitions,
        runner: runner,
        environment: HarnessEnvironment(
          home: temp.path,
          configHome: temp.path,
          dataHome: temp.path,
          piDirectory: temp.path,
          codexHome: temp.path,
          grokConfigPath: null,
          appData: null,
          localAppData: null,
          isWindows: false,
          isMacOS: false,
        ),
      );
      final output = StringBuffer();
      expect(
        await runHarnessesCommand(
          ['--only', 'openclaw', '--json'],
          out: output,
          err: StringBuffer(),
          managerFor: manager,
        ),
        0,
      );
      final status = (jsonDecode(output.toString()) as List).single as Map;
      expect(status['installed'], present);
      expect(status['currentVersion'], present ? '2026.11.33' : null);
      expect(status['health'], present ? line : null);
      expect(status['checkError'] != null, present && exit != 0);
      output.clear();
      expect(
        await runHarnessesCommand(
          ['--only', 'openclaw', '--update'],
          out: output,
          err: StringBuffer(),
          managerFor: manager,
        ),
        0,
      );
      expect(
        output.toString(),
        contains(present ? 'no safe updater' : 'Not installed'),
      );
      expect(
        runner.calls.every(
          (call) =>
              call == 'which openclaw-status' ||
              call == '/test/openclaw-status status',
        ),
        isTrue,
      );
    });
  }
}

class _Runner implements CommandRunner {
  _Runner(this.present, this.exit, this.line);
  final bool present;
  final int exit;
  final String line;
  final calls = <String>[];
  @override
  Future<CommandResult> run(
    String executable,
    List<String> arguments, {
    Duration timeout = const Duration(seconds: 10),
    Map<String, String> environment = const {},
  }) async {
    calls.add('$executable ${arguments.join(' ')}');
    if (executable == 'which') {
      return CommandResult(
        exitCode: present ? 0 : 1,
        stdout: present ? '/test/openclaw-status\n' : '',
        stderr: '',
      );
    }
    return CommandResult(exitCode: exit, stdout: line, stderr: '');
  }
}
