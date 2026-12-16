import 'dart:convert';
import 'dart:io';
import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/isolation_command.dart';

void main() {
  test('preview and invalid arguments never launch a process', () async {
    for (final args in [
      <String>[],
      ['-n'],
      ['--windows-device', 'pc'],
      ['-y', '-n'],
      ['--windows-device', '-bad', '-y'],
      ['--windows-device', 'host; echo', '-y'],
      ['-y', '--', 'sh'],
    ]) {
      final out = StringBuffer();
      final code = await runIsolationCommand(
        args,
        out: out,
        err: out,
        runner: (_, _) async => fail('unexpected launch'),
      );
      expect(code, args.contains('-y') ? 64 : 0);
    }
  });
  test(
    'only an exact success with a clean exit passes, other output stays private',
    () async {
      for (final result in [
        ProcessResult(1, 0, 'isolation-ok\r\n', ''),
        ProcessResult(1, 0, 'secret isolation-ok', ''),
        ProcessResult(1, 1, 'isolation-ok', 'secret'),
        ProcessResult(1, 0, '', ''),
      ]) {
        final out = StringBuffer();
        final code = await runIsolationCommand(
          ['--windows-device', 'test-pc', '-y', '--json'],
          out: out,
          err: out,
          runner: (program, args) async {
            expect(program, 'lmice');
            expect(args.take(5), ['windows', 'run', '-d', 'test-pc', '--']);
            expect(args.last, isNot(contains('test-pc')));
            expect(args.last, isNot(contains('--network')));
            expect(args.last, contains('-RunLevel Limited'));
            return result;
          },
        );
        final pass =
            result.exitCode == 0 && result.stdout == 'isolation-ok\r\n';
        expect(code, pass ? 0 : 1);
        expect(out.toString(), isNot(contains('secret')));
        expect(
          jsonDecode(out.toString())['status'],
          pass ? 'passed' : 'unverified',
        );
      }
    },
  );
  test('unavailable runner gives no assurance or raw errors', () async {
    final out = StringBuffer();
    expect(
      await runIsolationCommand(
        ['-y', '--windows-device', 'host'],
        out: out,
        err: out,
        runner: (_, _) async => throw const ProcessException('secret', []),
      ),
      1,
    );
    expect(out.toString(), isNot(contains('secret')));
  });
}
