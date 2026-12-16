import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:path/path.dart' as p;

import '../agents/toml_lite.dart';
import '../services/harness_catalog.dart';
import 'privacy_changes.dart';
import 'privacy_windows.dart';

const _switches = [
  'DO_NOT_TRACK',
  'DSH_TELEMETRY_DISABLED',
  'DSH_TELEMETRY_MODE',
  'KIMI_DISABLE_TELEMETRY',
  'OTEL_SDK_DISABLED',
  'OPENCODE_DISABLE_AUTOUPDATE',
  'OPENCODE_DISABLE_MODELS_FETCH',
  'PI_OFFLINE',
  'PI_TELEMETRY',
  'CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC',
  'DISABLE_TELEMETRY',
  'DISABLE_ERROR_REPORTING',
];
const _values = {
  '1',
  '0',
  'true',
  'false',
  'FEEDBACK_ONLY',
  'DISABLED',
  'none',
  'save-all',
  'off',
};
const _codex = [
  'analytics.enabled',
  'feedback.enabled',
  'otel.metrics_exporter',
  'otel.exporter',
  'otel.trace_exporter',
  'otel.log_user_prompt',
  'history.persistence',
];

String privacyValue(Object? v) => v == null
    ? 'unset'
    : _values.contains(v.toString())
    ? v.toString()
    : 'other';

Map<String, String> codexSignals(String text) {
  final config = parseToml(text);
  const known = {
    'model_provider': {'openai', 'ollama', 'lmstudio', 'azure'},
    'sandbox_mode': {'read-only', 'workspace-write', 'danger-full-access'},
    'approval_policy': {'untrusted', 'on-failure', 'on-request', 'never'},
  };
  return {
    for (final entry in known.entries)
      entry.key: !config.containsKey(entry.key)
          ? 'unset'
          : entry.value.contains(config[entry.key])
          ? config[entry.key] as String
          : 'other',
    for (final key in _codex)
      key: switch (config[key.split('.').first]) {
        Map table => privacyValue(table[key.split('.').last]),
        _ => 'unset',
      },
  };
}

Map<String, String> _codexSettings(Map<String, String> env) {
  final home =
      env['CODEX_HOME'] ??
      (env['HOME'] == null ? null : p.join(env['HOME']!, '.codex'));
  if (home == null) return {'status': 'unknown'};
  if (!p.isAbsolute(home) || FileSystemEntity.isLinkSync(home)) {
    return {'status': 'unavailable'};
  }
  final path = p.join(home, 'config.toml');
  try {
    if (FileSystemEntity.typeSync(path, followLinks: false) !=
            FileSystemEntityType.file ||
        File(path).lengthSync() > 512 * 1024) {
      return {'status': 'unavailable'};
    }
    return codexSignals(File(path).readAsStringSync());
  } catch (_) {
    return {'status': 'unreadable'};
  }
}

// The desktop launcher is independent of the CLI on PATH. Inspect only the
// canonical AppImage name. Never run Exec or return a local path.
String zcodeDesktopVersion(Map<String, String> env) {
  final home = env['HOME'];
  if (home == null || !p.isAbsolute(home)) return 'unknown';
  final data = env['XDG_DATA_HOME'] ?? p.join(home, '.local', 'share');
  if (!p.isAbsolute(data)) return 'unknown';
  final launcher = p.join(data, 'applications', 'zcode.desktop');
  bool regular(String path) =>
      FileSystemEntity.typeSync(path, followLinks: false) ==
      FileSystemEntityType.file;
  try {
    if (!regular(launcher) || File(launcher).lengthSync() > 65536) {
      return 'unknown';
    }
    final lines = File(
      launcher,
    ).readAsLinesSync().where((s) => s.startsWith('Exec=')).toList();
    if (lines.length != 1) return 'unknown';
    final match = RegExp(
      r'^Exec=(?:"(/[^"]+)"|(/\S+))(?: %[fFuU])?$',
    ).firstMatch(lines.single);
    if (match == null) return 'unknown';
    final target = match[1] ?? match[2]!;
    final version = RegExp(
      r'^ZCode-([0-9]{1,6}(?:\.[0-9]{1,6}){2,3})-linux-(?:x64|arm64)\.AppImage$',
    ).firstMatch(p.basename(target));
    if (version == null ||
        !regular(target) ||
        File(target).statSync().mode & 0x49 == 0) {
      return 'unknown';
    }
    return version[1]!;
  } on FileSystemException {
    return 'unknown';
  } on FormatException {
    return 'unknown';
  }
}

// Model I/O is a local diagnostic preference, separate from account training.
String zcodeFullRetention(String? home) {
  if (home == null || !p.isAbsolute(home)) return 'unknown';
  try {
    var dir = home;
    for (final part in ['.zcode', 'v2']) {
      dir = p.join(dir, part);
      if (FileSystemEntity.typeSync(dir, followLinks: false) !=
          FileSystemEntityType.directory) {
        return 'unknown';
      }
    }
    final file = File(p.join(dir, 'setting.json'));
    if (FileSystemEntity.typeSync(file.path, followLinks: false) !=
            FileSystemEntityType.file ||
        file.lengthSync() > 524288) {
      return 'unknown';
    }
    final raw = file.readAsStringSync();
    if (RegExp(r'"modelIoFullRetentionEnabled"\s*:').allMatches(raw).length !=
        1) {
      return 'unknown';
    }
    final data = jsonDecode(raw);
    final value = data is Map ? data['modelIoFullRetentionEnabled'] : null;
    return value is bool ? value.toString() : 'unknown';
  } on FileSystemException {
    return 'unknown';
  } on FormatException {
    return 'unknown';
  }
}

Map<String, Object> localPrivacy(Map<String, String> env) {
  final dirs = (env['PATH'] ?? '').split(':').where(p.isAbsolute);
  final tools = {
    for (final d in HarnessCatalog.definitions) d.id: d.executable,
    'hermes': 'hermes',
    'kimi': 'kimi',
    'deepseek': 'dsh',
    'gemini': 'gemini',
    'aider': 'aider',
    'zed': 'zed',
    'grok-bot': 'grok-bot',
    'claude-desktop': 'claude-desktop',
    'deepseek-lab': 'deepseek-lab',
    'ollama': 'ollama',
    'openclaw-status': 'openclaw-status',
    'code': 'code',
  };
  return {
    'scope': 'Local PATH file presence and CLI config flags',
    'environment': {for (final k in _switches) k: privacyValue(env[k])},
    'codex': _codexSettings(env),
    if (Platform.isLinux)
      'desktopVersions': {'zcode': zcodeDesktopVersion(env)},
    if (Platform.isLinux)
      'desktopSettings': {
        'zcodeFullRetention': zcodeFullRetention(env['HOME']),
      },
    'commands': {
      for (final e in tools.entries)
        e.key: dirs.any((dir) => File(p.join(dir, e.value)).existsSync()),
    },
  };
}

// No command lines, addresses, identifiers or process names from ss leave
// this function. Do not attribute a shared Node or Python runtime to an app.
Map<String, int> tcpCounts(String rows, Iterable<String> commands) {
  final counts = {for (final id in commands) id: 0};
  for (final line in const LineSplitter().convert(rows)) {
    final fields = line.trim().split(RegExp(r'\s+'));
    if (fields.length < 5) continue;
    final peer = fields[3];
    if (RegExp(r'^(127\.|\[::1\]:|\[::ffff:127\.)').hasMatch(peer)) continue;
    for (final id in counts.keys) {
      if (line.contains('("$id",pid=')) counts[id] = counts[id]! + 1;
    }
  }
  return counts;
}

Future<Map<String, Object>> _localSnapshot() async {
  final snapshot = localPrivacy(Platform.environment);
  if (Platform.isLinux) {
    snapshot['scope'] =
        'Local PATH, desktop launcher filename, config and visible established non-loopback TCP by exact process name. Missing attribution is common for scripts.';
    snapshot['tcpByProcessName'] = 'unknown';
    try {
      final r = await Process.run('/usr/bin/ss', [
        '-Htnp',
        'state',
        'established',
      ]).timeout(const Duration(seconds: 5));
      if (r.exitCode == 0) {
        snapshot['tcpByProcessName'] = tcpCounts(r.stdout as String, {
          ...HarnessCatalog.definitions.map((d) => d.executable),
          'hermes',
          'dsh',
          'kimi',
          'gemini',
          'aider',
          'openclaw',
          'zed',
          'grok-bot',
          'claude-desktop',
          'code',
          'ollama',
        });
      }
    } on ProcessException {
      /* optional on minimal systems */
    } on TimeoutException {
      /* keep unknown */
    }
  }
  return snapshot;
}

Future<int> runPrivacyCommand(
  List<String> args, {
  required StringSink out,
  required StringSink err,
}) async {
  final rest = [...args];
  final json = rest.remove('--json');
  String? baseline;
  final index = rest.indexOf('--compare');
  if (index >= 0 &&
      index + 1 < rest.length &&
      !rest[index + 1].startsWith('-')) {
    baseline = rest[index + 1];
    rest.removeRange(index, index + 2);
  }
  final remote =
      rest.length == 2 &&
      rest.first == '--windows-device' &&
      RegExp(r'^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$').hasMatch(rest.last);
  if (rest.isNotEmpty && !remote) {
    err.writeln(
      'Usage: fluttairbar-cli privacy [--windows-device NAME] [--compare FILE.json] [--json]',
    );
    return 64;
  }
  try {
    final snapshot = remote || Platform.isWindows
        ? await windowsPrivacy(remote ? rest.last : null)
        : await _localSnapshot();
    final report = {
      'schema': 'fluttairbar.privacy.v1',
      'observedAt': DateTime.now().toUtc().toIso8601String(),
      ...snapshot,
      'review': remote || Platform.isWindows
          ? {
              'Gemini':
                  'Check Gemini History and model training on the signed-in account. Crash handler presence does not establish a report.',
              'Hermes':
                  'Check inference routing and provider retention separately from shared metrics.',
              'DeepSeek Harness':
                  'Check session-log upload, feedback and product analytics independently.',
              'Kimi':
                  'Verify desktop data-use terms and workspace permissions. CLI switches may not apply.',
            }
          : {
              'Codex':
                  'Check account training settings separately from analytics and the active sandbox.',
              'Other tools':
                  'PATH presence does not establish use. Check provider and plugin settings.',
            },
      'limits':
          'Snapshot only. No payload, account consent, training or retention verification.',
    };
    if (baseline != null) {
      try {
        report['changes'] = privacyChanges(
          readPrivacyBaseline(baseline),
          report,
        );
      } catch (_) {
        err.writeln(
          'Invalid privacy baseline. Use a single compatible snapshot from the same device.',
        );
        return 65;
      }
    }
    if (json) {
      out.writeln(jsonEncode(report));
    } else {
      final lines = StringBuffer();
      for (final entry in report.entries) {
        if (entry.key == 'schema') continue;
        final v = entry.value;
        if (v is Map) {
          lines.writeln(
            entry.key == 'changes' && v.isEmpty
                ? 'No tracked changes'
                : entry.key,
          );
          for (final field in v.entries) {
            lines.writeln('  ${field.key}  ${field.value}');
          }
        } else {
          lines.writeln(v);
        }
      }
      out.write(lines.toString());
    }
    return 0;
  } catch (_) {
    err.writeln(
      'Privacy snapshot unavailable. Check access and the target platform.',
    );
    return 1;
  }
}
