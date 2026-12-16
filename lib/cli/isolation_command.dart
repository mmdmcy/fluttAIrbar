import 'dart:convert';
import 'dart:io';

import 'isolation_scripts.dart';

typedef CheckRunner = Future<ProcessResult> Function(String, List<String>);

Future<int> runIsolationCommand(
  List<String> args, {
  required StringSink out,
  required StringSink err,
  CheckRunner? runner,
}) async {
  final rest = [...args];
  final json = rest.remove('--json');
  final run = rest.remove('-y');
  final preview = rest.remove('-n');
  final remote =
      rest.length == 2 &&
      rest.first == '--windows-device' &&
      RegExp(r'^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$').hasMatch(rest.last);
  if ((run && preview) || (!remote && rest.isNotEmpty)) {
    err.writeln(
      'Usage: fluttairbar-cli isolation [--windows-device NAME] [-n|-y] [--json]',
    );
    return 64;
  }
  final windows = remote || Platform.isWindows;
  if (!windows && !Platform.isLinux) {
    err.writeln('Local checks require Linux or Windows.');
    return 1;
  }
  final scope = windows
      ? 'ZCode CLI launch in offline Windows Sandbox via lmice. Requires a signed-in desktop, Node and running ZCode. Creates a temporary limited task. No model call.'
      : 'Hermes file tool calls with a loopback mock in two disposable Linux namespaces. Requires bubblewrap and a standard Hermes source install.';
  String status = 'preview';
  if (run) {
    final program = remote
        ? 'lmice'
        : windows
        ? 'powershell.exe'
        : '/bin/bash';
    final words = remote
        ? ['windows', 'run', '-d', rest.last, '--', windowsIsolation]
        : windows
        ? ['-NoProfile', '-NonInteractive', '-Command', windowsIsolation]
        : ['--noprofile', '--norc', '-c', linuxIsolation];
    status = 'unverified';
    try {
      final result = await (runner != null
          ? runner(program, words)
          : Process.run(
              program,
              words,
              environment: windows
                  ? null
                  : {
                      'HOME': Platform.environment['HOME'] ?? '',
                      'PATH': '/usr/bin:/bin',
                    },
              includeParentEnvironment: windows,
              stdoutEncoding: systemEncoding,
              stderrEncoding: null,
            ));
      if (result.exitCode == 0 &&
          result.stdout.toString().trim() == 'isolation-ok') {
        status = 'passed';
      }
    } on ProcessException {
      // Never print the remote command, install paths or captured output.
    } on FormatException {
      // An unreadable reply cannot prove success.
    }
  }
  final message = status == 'passed'
      ? windows
            ? 'Guest read the supplied file, could not change it or see its sibling, reported no default route and launched the CLI.'
            : 'Both conversations returned the project marker. Only the visible control returned the sibling marker.'
      : status == 'preview'
      ? 'Use -y to run the synthetic check.'
      : 'Check prerequisites and sandbox availability. No passing result was verified.';
  out.writeln(
    json
        ? jsonEncode({
            'schema': 'fluttairbar.isolation.v1',
            'status': status,
            'scope': scope,
            'message': message,
          })
        : '$scope\n$status · $message',
  );
  return status == 'unverified' ? 1 : 0;
}
