/// Hook trust for an agent that runs a hook only once its exact definition is
/// trusted (Codex: https://developers.openai.com/codex/hooks, "Review and
/// trust hooks"). Codex skips a new or changed hook in `~/.codex/hooks.json`
/// until it is trusted, and records the trust as `[hooks.state."KEY"]
/// trusted_hash` in its config.toml.
///
/// This asks the agent itself, through its app server (`codex app-server`,
/// JSON-RPC lines on standard input and output): `hooks/list` for each
/// hook's key, hash and trust, `config/batchWrite` to record a trust. The
/// hash is the agent's own; nothing here computes or guesses one.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:path/path.dart' as p;

import 'local.dart';

/// One hook as the agent lists it.
class TrustedHook {
  TrustedHook({
    required this.key,
    required this.command,
    required this.source,
    required this.hash,
    required this.status,
  });

  final String key;
  final String command;

  /// The file it comes from, absolute.
  final String source;
  final String hash;

  /// `trusted`, `untrusted`, `modified`, ... as the agent says it.
  final String status;

  bool get trusted => status == 'trusted';
}

class HookTrustError implements Exception {
  HookTrustError(this.message);
  final String message;
  @override
  String toString() => message;
}

/// One session with the agent's app server.
class _AppServer {
  _AppServer(this._process) {
    _process.stdout
        .transform(utf8.decoder)
        .transform(const LineSplitter())
        .listen(_line, onDone: _done);
    _process.stderr.transform(utf8.decoder).listen(_stderr.write);
  }

  final Process _process;
  final _pending = <int, Completer<Map<String, Object?>>>{};
  final _stderr = StringBuffer();
  var _next = 1;
  String codexHome = '';

  static Future<_AppServer> start(
    List<String> command,
    Map<String, String> environment,
  ) async {
    final Process process;
    try {
      process = await Process.start(
        command.first,
        command.sublist(1),
        environment: environment,
      );
    } on ProcessException catch (error) {
      throw HookTrustError('${command.join(' ')}: ${error.message}');
    }
    final server = _AppServer(process);
    final hello = await server.call('initialize', {
      'clientInfo': {'name': 'fluttairbar', 'version': '1'},
    });
    server.codexHome = '${hello['codexHome'] ?? ''}';
    server._send({'method': 'initialized'});
    return server;
  }

  void _send(Map<String, Object?> message) =>
      _process.stdin.writeln(jsonEncode(message));

  void _line(String line) {
    final Object? message;
    try {
      message = jsonDecode(line);
    } on FormatException {
      return; // Not a reply: a log line.
    }
    if (message is! Map<String, Object?>) return;
    final id = message['id'];
    if (id is! int ||
        !message.containsKey('result') && !message.containsKey('error')) {
      return; // A notification.
    }
    final waiting = _pending.remove(id);
    if (waiting == null) return;
    final error = message['error'];
    if (error is Map) {
      waiting.completeError(HookTrustError('${error['message'] ?? error}'));
    } else {
      final result = message['result'];
      waiting.complete(
        result is Map<String, Object?> ? result : <String, Object?>{},
      );
    }
  }

  void _done() {
    for (final waiting in _pending.values) {
      waiting.completeError(
        HookTrustError(
          'the app server ended${_stderr.isEmpty ? '' : ': ${_stderr.toString().trim()}'}',
        ),
      );
    }
    _pending.clear();
  }

  Future<Map<String, Object?>> call(
    String method,
    Map<String, Object?> params, {
    Duration timeout = const Duration(seconds: 60),
  }) {
    final id = _next++;
    final waiting = Completer<Map<String, Object?>>();
    _pending[id] = waiting;
    _send({'method': method, 'id': id, 'params': params});
    return waiting.future.timeout(
      timeout,
      onTimeout: () {
        _pending.remove(id);
        throw HookTrustError('$method: no answer in ${timeout.inSeconds} s');
      },
    );
  }

  Future<void> close() async {
    await _process.stdin.close();
    final ended = await _process.exitCode.timeout(
      const Duration(seconds: 10),
      onTimeout: () => -1,
    );
    if (ended == -1) _process.kill();
  }
}

/// The agent's app server for [hooksFile] (absolute): its home is the
/// hooks file's folder, so it reads exactly that file.
Map<String, String> _environment(Local local, String hooksFile) => {
  'HOME': local.home,
  'CODEX_HOME': p.dirname(hooksFile),
};

List<TrustedHook> _hooksOf(Map<String, Object?> listed) => [
  for (final cwd in (listed['data'] as List? ?? const []).whereType<Map>())
    for (final hook in (cwd['hooks'] as List? ?? const []).whereType<Map>())
      TrustedHook(
        key: '${hook['key'] ?? ''}',
        command: '${hook['command'] ?? ''}',
        source: '${hook['sourcePath'] ?? ''}',
        hash: '${hook['currentHash'] ?? ''}',
        status: '${hook['trustStatus'] ?? ''}',
      ),
];

Future<List<TrustedHook>> _list(
  _AppServer server,
  Local local,
  String file,
) async {
  final listed = await server.call('hooks/list', {
    'cwds': [local.home],
  });
  final seen = <String>{};
  return [
    for (final hook in _hooksOf(listed))
      if (hook.source == file && seen.add(hook.key)) hook,
  ];
}

/// The hooks the agent reads from [hooksFile] (absolute), with their trust.
/// Read-only.
Future<List<TrustedHook>> listHookTrust(
  List<String> server,
  Local local,
  String hooksFile,
) async {
  final session = await _AppServer.start(
    server,
    _environment(local, hooksFile),
  );
  try {
    return await _list(session, local, hooksFile);
  } finally {
    await session.close();
  }
}

/// Has the agent trust each hook in [hooksFile] whose command is one of
/// [commands], as its definition is now; keeps a dated copy of the agent's
/// config.toml first ([backup] names it). Returns the hooks trusted now and
/// the copy, and throws when one of them does not read back as trusted.
Future<({List<TrustedHook> trusted, String? backup})> trustHooks(
  List<String> server,
  Local local,
  String hooksFile,
  Set<String> commands, {
  required String Function(String path) backup,
}) async {
  final session = await _AppServer.start(
    server,
    _environment(local, hooksFile),
  );
  try {
    final hooks = await _list(session, local, hooksFile);
    final todo = [
      for (final hook in hooks)
        if (commands.contains(hook.command) && !hook.trusted) hook,
    ];
    final missing = commands.where(
      (command) => !hooks.any((hook) => hook.command == command),
    );
    if (missing.isNotEmpty) {
      throw HookTrustError(
        '${missing.join(', ')}: not among the hooks the agent reads from $hooksFile',
      );
    }
    if (todo.isEmpty) return (trusted: <TrustedHook>[], backup: null);
    String? copy;
    final config = File(p.join(session.codexHome, 'config.toml'));
    if (session.codexHome.isNotEmpty && config.existsSync()) {
      copy = backup(config.path);
      config.copySync(copy);
    }
    await session.call('config/batchWrite', {
      'edits': [
        {
          'keyPath': 'hooks.state',
          'value': {
            for (final hook in todo) hook.key: {'trusted_hash': hook.hash},
          },
          'mergeStrategy': 'upsert',
        },
      ],
    });
    final after = await _list(session, local, hooksFile);
    final still = [
      for (final hook in after)
        if (commands.contains(hook.command) && !hook.trusted) hook.command,
    ];
    if (still.isNotEmpty) {
      throw HookTrustError(
        'still not trusted after writing the trust: ${still.join(', ')}',
      );
    }
    return (trusted: todo, backup: copy);
  } finally {
    await session.close();
  }
}
