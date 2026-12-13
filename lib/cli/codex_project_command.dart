import 'dart:convert';
import 'dart:ffi';
import 'dart:io';

import 'package:path/path.dart' as p;

/// Installs an opt-in Codex configuration profile without changing defaults.
Future<int> runCodexProjectCommand(
  List<String> args, {
  required StringSink out,
  required StringSink err,
  Map<String, String>? environment,
  String? workingDirectory,
}) async {
  if (args.any((a) => a != '-n' && a != '-y') || args.length > 1) {
    err.writeln('Usage: fluttairbar-cli codex-project [-n|-y]');
    return 64;
  }
  if (!Platform.isLinux) {
    err.writeln('codex-project supports Linux only.');
    return 1;
  }
  final env = environment ?? Platform.environment;
  final home = env['HOME'];
  if (home == null || !p.isAbsolute(home)) {
    err.writeln('HOME must be an absolute path.');
    return 1;
  }
  try {
    final cwd = Directory(
      workingDirectory ?? Directory.current.path,
    ).resolveSymbolicLinksSync();
    final realHome = Directory(home).resolveSymbolicLinksSync();
    final binary = _findCodex(env['PATH'] ?? '', cwd, realHome);
    final codexHome = env['CODEX_HOME'] ?? p.join(realHome, '.codex');
    if (!p.isAbsolute(codexHome) ||
        FileSystemEntity.typeSync(codexHome, followLinks: false) !=
            FileSystemEntityType.directory) {
      throw const FormatException(
        'Codex home must be an existing absolute directory.',
      );
    }
    _checkSafePath(
      Directory(codexHome).resolveSymbolicLinksSync(),
      cwd,
      realHome,
    );
    final destination = p.join(codexHome, 'project.config.toml');
    final content = _profile(binary);
    final type = FileSystemEntity.typeSync(destination, followLinks: false);
    if (type != FileSystemEntityType.notFound) {
      if (type == FileSystemEntityType.file &&
          File(destination).readAsStringSync() == content) {
        out.writeln('Codex project profile already matches: $destination');
        return 0;
      }
      throw const FormatException(
        'Existing Codex project profile differs or is not a regular file; left unchanged.',
      );
    }
    out.writeln('Install Codex project profile: $destination');
    if (args.contains('-n')) return 0;
    if (!args.contains('-y')) {
      err.writeln('Use -y to install, or -n to preview.');
      return 3;
    }
    final file = File(destination);
    await file.create(exclusive: true);
    try {
      await file.writeAsString(content, flush: true);
    } catch (_) {
      await file.delete();
      rethrow;
    }
    return 0;
  } on FileSystemException catch (e) {
    err.writeln('Cannot install Codex project profile: ${e.message}');
    return 1;
  } on FormatException catch (e) {
    err.writeln(e.message);
    return 1;
  }
}

String _findCodex(String path, String cwd, String home) {
  for (final entry in path.split(':')) {
    if (entry.isEmpty || !p.isAbsolute(entry)) {
      throw const FormatException(
        'Refusing a relative PATH entry before Codex.',
      );
    }
    final candidate = File(p.join(entry, 'codex'));
    if (!candidate.existsSync()) continue;
    final resolved = candidate.resolveSymbolicLinksSync();
    _checkSafePath(resolved, cwd, home);
    String native = resolved;
    const suffix = '/@openai/codex/bin/codex.js';
    if (resolved.endsWith(suffix)) {
      final arch = switch (Abi.current()) {
        Abi.linuxX64 => ('x64', 'x86_64'),
        Abi.linuxArm64 => ('arm64', 'aarch64'),
        _ => throw const FormatException('Unsupported Linux architecture.'),
      };
      final package = p.dirname(p.dirname(resolved));
      native = p.join(
        package,
        'node_modules',
        '@openai',
        'codex-linux-${arch.$1}',
        'vendor',
        '${arch.$2}-unknown-linux-musl',
        'bin',
        'codex',
      );
      native = File(native).resolveSymbolicLinksSync();
      _checkSafePath(native, cwd, home);
    }
    if (native.contains(RegExp(r'[?*\[\]{}]'))) {
      throw const FormatException('Codex path contains a permission glob.');
    }
    final file = File(native);
    final stat = file.statSync();
    if (stat.type != FileSystemEntityType.file || (stat.mode & 0x49) == 0) {
      throw const FormatException('Codex native binary is not executable.');
    }
    final handle = file.openSync();
    final magic = handle.readSync(4);
    handle.closeSync();
    if (magic.length != 4 ||
        magic[0] != 0x7f ||
        magic[1] != 0x45 ||
        magic[2] != 0x4c ||
        magic[3] != 0x46) {
      throw const FormatException('Unsupported Codex executable layout.');
    }
    return native;
  }
  throw const FormatException('Codex was not found on an absolute PATH entry.');
}

void _checkSafePath(String path, String cwd, String home) {
  if (cwd != home && (path == cwd || p.isWithin(cwd, path))) {
    throw const FormatException(
      'Refusing a Codex executable inside the working directory.',
    );
  }
  var current = path;
  while (true) {
    final stat = FileStat.statSync(current);
    if ((stat.mode & 0x2) != 0 && (stat.mode & 0x200) == 0) {
      throw const FormatException(
        'Refusing a world-writable Codex executable path.',
      );
    }
    final parent = p.dirname(current);
    if (parent == current) break;
    current = parent;
  }
}

String _profile(String native) =>
    '''approval_policy = "never"
default_permissions = "project"

[permissions.project.filesystem]
":minimal" = "read"
${jsonEncode(native)} = "read"
glob_scan_max_depth = 12

[permissions.project.filesystem.":workspace_roots"]
"." = "write"
".git" = "read"
".agents" = "read"
".codex" = "read"
"**/.env" = "deny"
"**/.env.*" = "deny"

[permissions.project.network]
enabled = false

[shell_environment_policy]
inherit = "core"
''';
