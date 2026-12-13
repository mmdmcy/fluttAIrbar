import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/codex_project_command.dart';
import 'package:path/path.dart' as p;

void main() {
  late Directory root;
  late String home;
  late String bin;
  late String native;
  late Map<String, String> env;
  late StringSink out;
  late StringSink err;

  setUp(() {
    root = Directory.systemTemp.createTempSync('codex-project-test-');
    home = p.join(root.path, 'home');
    bin = p.join(home, '.local', 'bin');
    final package = p.join(
      home,
      '.local',
      'lib',
      'node_modules',
      '@openai',
      'codex',
    );
    final js = File(p.join(package, 'bin', 'codex.js'));
    js.parent.createSync(recursive: true);
    js.writeAsStringSync('// wrapper');
    native = p.join(
      package,
      'node_modules',
      '@openai',
      'codex-linux-x64',
      'vendor',
      'x86_64-unknown-linux-musl',
      'bin',
      'codex',
    );
    final binary = File(native);
    binary.parent.createSync(recursive: true);
    binary.writeAsBytesSync([0x7f, 0x45, 0x4c, 0x46]);
    Process.runSync('chmod', ['755', native]);
    Directory(bin).createSync(recursive: true);
    Link(p.join(bin, 'codex')).createSync(js.path);
    Directory(p.join(home, '.codex')).createSync();
    env = {'HOME': home, 'PATH': bin};
    out = StringBuffer();
    err = StringBuffer();
  });

  tearDown(() => root.deleteSync(recursive: true));

  Future<int> run(List<String> args, {String? cwd}) => runCodexProjectCommand(
    args,
    out: out,
    err: err,
    environment: env,
    workingDirectory: cwd ?? home,
  );
  String profile() => p.join(home, '.codex', 'project.config.toml');

  test('preview and approval install only the requested profile', () async {
    expect(await run(['-n']), 0);
    expect(File(profile()).existsSync(), false);
    expect(await run([]), 3);
    expect(File(profile()).existsSync(), false);
    expect(await run(['-y']), 0);
    final content = File(profile()).readAsStringSync();
    expect(content, contains('default_permissions = "project"'));
    expect(content, contains('"$native" = "read"'));
    expect(content, contains('"**/.env.*" = "deny"'));
    expect(content, contains('enabled = false'));
    expect(await run(['-y']), 0);
    expect(Directory(p.join(home, '.codex')).listSync().length, 1);
  });

  test('a symlink cannot redirect a profile install', () async {
    final other = File(p.join(home, 'other'));
    Link(profile()).createSync(other.path);
    expect(await run(['-y']), 1);
    expect(other.existsSync(), isFalse);
  });

  test('rejects permission globs in the executable path', () async {
    final dir = Directory(p.join(home, 'tools*'))..createSync();
    File(native).copySync(p.join(dir.path, 'codex'));
    env['PATH'] = dir.path;
    expect(await run(['-y']), 1);
    expect(File(profile()).existsSync(), isFalse);
  });

  test('existing different profile is never replaced', () async {
    File(profile()).writeAsStringSync('existing');
    expect(await run(['-y']), 1);
    expect(File(profile()).readAsStringSync(), 'existing');
  });

  test('rejects project-contained and world-writable binaries', () async {
    expect(await run(['-y'], cwd: p.join(home, '.local')), 1);
    Process.runSync('chmod', ['777', native]);
    expect(await run(['-y']), 1);
    expect(File(profile()).existsSync(), false);
  });

  test('rejects relative PATH and unsupported binary', () async {
    env['PATH'] = 'relative';
    expect(await run(['-y']), 1);
    env['PATH'] = bin;
    File(native).writeAsStringSync('not ELF');
    expect(await run(['-y']), 1);
  });
}
