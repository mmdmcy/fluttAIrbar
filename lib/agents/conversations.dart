/// `fluttairbar-cli conversations`: Claude Code and Codex conversation
/// history, kept on two devices. History is kept, always: nothing here
/// deletes or prunes a session, only the projects the settings exclude are
/// left out, and a copy never touches its source.
///
/// `pack` makes a slim copy of this device's history in
/// `~/Backups/conversations/DEVICE/`: every session's text is kept, the
/// screenshots inside it are left out (a note says how big each was), and
/// each file is gzip-compressed, about a fifth of the original. It only
/// handles files that changed since the last pack and never deletes a copy,
/// so a session removed on the device stays here.
///
/// `copy` packs both devices of each pair in the settings and copies each
/// side's slim folder to the other with rsync over SSH, without `--delete`:
///
/// ```toml
/// [[pair]]
/// devices = ["laptop", "desktop"]
///
/// # A folder copied (compressed, as it is) with that device's history.
/// [[extra]]
/// device = "desktop"
/// path = "/srv/backups/old-sessions"
///
/// # Upload cap per copy in KB/s (0 = none).
/// bwlimit_kbps = 1000
///
/// # Projects never packed or copied, in either direction: a project whose
/// # path contains one of these (see [LeftOut]).
/// exclude = ["/Documents/acme", "acme-intern"]
/// ```
///
/// What is read: Claude's `~/.claude/projects` and `history.jsonl`; Codex's
/// `~/.codex/sessions`, `archived_sessions`, `history.jsonl` and
/// `session_index.jsonl`; Antigravity's `~/.gemini/antigravity-cli/history.jsonl`
/// and `~/.gemini/antigravity-cli/brain/*/.system_generated/logs/transcript.jsonl`.
/// Never sign-ins, caches, media, scratch files or packages.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

import 'local.dart';
import 'skill_settings.dart' show SettingsStore;
import 'toml_lite.dart';

const conversationsSchema = 'fluttairbar.conversations.v1';
const backupRoot = 'Backups/conversations';
const _manifestName = '.manifest.json';
const _agyExcludedName = '.excluded-agy.json';
const _longTimeout = Duration(hours: 4);

var _tempCounter = 0;

String _posixRelative(String path, {bool? isWindows}) =>
    (isWindows ?? Platform.pathSeparator == '\\')
    ? path.replaceAll('\\', '/')
    : path;

bool _isSafeRelative(String relative, {bool? isWindows}) {
  final win = isWindows ?? Platform.pathSeparator == '\\';
  final normalized = _posixRelative(relative, isWindows: win);
  if (normalized.isEmpty) return true;
  if (normalized.startsWith('/')) return false;
  if (win && RegExp(r'^[A-Za-z]:').hasMatch(normalized)) return false;
  final parts = normalized.split('/');
  return !parts.contains('..') && !parts.contains('.');
}

String _uniqueTempPath(String path) {
  final parent = File(path).parent..createSync(recursive: true);
  final nonce = _tempCounter++;
  final rand = Random.secure().nextInt(1 << 30).toRadixString(36);
  return '${parent.path}/.tmp.$pid.$nonce.$rand.part';
}

void _writeTempAtomically(String path, String content) {
  final temporary = _uniqueTempPath(path);
  try {
    File(temporary).writeAsStringSync(content);
    File(temporary).renameSync(path);
  } on Object {
    try {
      if (File(temporary).existsSync()) File(temporary).deleteSync();
    } on FileSystemException {
      // Best-effort cleanup.
    }
    rethrow;
  }
}

/// History folders and files, relative to the home folder, and where their
/// copies go inside the device's slim folder.
const historySources = [
  ('.claude/projects', 'claude/projects'),
  ('.claude/history.jsonl', 'claude/history.jsonl'),
  ('.codex/sessions', 'codex/sessions'),
  ('.codex/archived_sessions', 'codex/archived_sessions'),
  ('.codex/history.jsonl', 'codex/history.jsonl'),
  ('.codex/session_index.jsonl', 'codex/session_index.jsonl'),
  ('.gemini/antigravity-cli/history.jsonl', 'agy/history.jsonl'),
  ('.gemini/antigravity-cli/brain', 'agy/brain'),
];

final _agyTranscriptRelative = RegExp(
  r'^[^/]+/\.system_generated/logs/transcript\.jsonl(\.gz)?$',
);

/// Whether a file at [relative] (inside history source [to]) is backed up.
/// For `agy/brain`, only `<id>/.system_generated/logs/transcript.jsonl` (or
/// its `.gz` copy) is kept; images, videos, logs, scratch files, and other
/// `.jsonl` files are left out.
bool includedHistoryFile(String to, String relative, {bool? isWindows}) {
  if (to != 'agy/brain') return true;
  final normalized = _posixRelative(relative, isWindows: isWindows);
  if (!_isSafeRelative(normalized, isWindows: isWindows)) return false;
  return _agyTranscriptRelative.hasMatch(normalized);
}

class ConversationsError implements Exception {
  ConversationsError(this.message);
  final String message;
  @override
  String toString() => message;
}

class ConversationSettings {
  ConversationSettings({
    this.pairs = const [],
    this.extras = const [],
    this.bwlimitKbps,
    this.exclude = const [],
  });

  final List<(String, String)> pairs;
  final List<(String device, String path)> extras;
  final int? bwlimitKbps;

  /// Parts of a project's path: a project that contains one is never packed
  /// or copied.
  final List<String> exclude;

  /// These settings with [more] exclude entries (from the command line, or
  /// from the device that runs the copy).
  ConversationSettings excluding(Iterable<String> more) => ConversationSettings(
    pairs: pairs,
    extras: extras,
    bwlimitKbps: bwlimitKbps,
    exclude: {...exclude, ...more}.toList(),
  );

  factory ConversationSettings.parse(String text) {
    final toml = parseToml(text);
    final pairs = <(String, String)>[];
    for (final pair in _tables(toml['pair'], 'pair')) {
      final devices = tomlStrings(pair['devices'], 'pair devices');
      if (devices.length != 2 || devices[0] == devices[1]) {
        throw TomlError('a [[pair]] names two different devices');
      }
      pairs.add((devices[0], devices[1]));
    }
    final extras = [
      for (final extra in _tables(toml['extra'], 'extra'))
        (
          tomlText(extra['device'], 'extra device'),
          tomlText(extra['path'], 'extra path'),
        ),
    ];
    final limit = toml['bwlimit_kbps'];
    if (limit != null && (limit is! int || limit < 0)) {
      throw TomlError('bwlimit_kbps should be a number of KB/s (0 = none)');
    }
    final exclude = tomlStrings(toml['exclude'], 'exclude');
    for (final text in exclude) {
      if (!excludeText(text)) throw TomlError(excludeRefused(text));
    }
    return ConversationSettings(
      pairs: pairs,
      extras: extras,
      bwlimitKbps: limit as int?,
      exclude: exclude.toSet().toList(),
    );
  }
}

/// Whether [text] can be an exclude entry: a part of a path with a letter or
/// a digit in it (`/` alone would leave out every project).
bool excludeText(String text) => RegExp('[A-Za-z0-9]').hasMatch(text);

String excludeRefused(String text) =>
    'exclude "$text" names no project: give a part of its path with a letter or digit, such as "/Documents/acme"';

/// A path spelled the way Claude Code names a project's folder: every
/// character other than a letter or digit becomes `-`.
String claudeName(String path) => path.replaceAll(RegExp('[^A-Za-z0-9]'), '-');

/// The history files with a line per prompt or session of every project.
const _historyFiles = {
  'claude/history.jsonl',
  'codex/history.jsonl',
  'codex/session_index.jsonl',
  'agy/history.jsonl',
};

/// What the exclude list leaves out: the Claude project folders, Codex
/// sessions, and Antigravity conversations of every project whose path
/// contains one of its entries, found in this device's history and in its
/// slim copy (a copy made before the entry was added stays where it is, and
/// is not sent on), and their lines in the history files.
///
/// A project's path is compared the way Claude Code spells it in a folder
/// name, which cannot tell `/`, `.`, `_` and `-` apart, and without regard to
/// case: an entry leaves out at least the projects it names. Claude's project
/// folder name is its path; a Codex session names its own (`cwd`), and a
/// Codex session that names none is copied; an Antigravity conversation is
/// mapped to its `workspace` via `history.jsonl` (live or slim copy) or an
/// optional structured top-level `workspace` field in `transcript.jsonl`, and
/// one with neither is copied.
class LeftOut {
  LeftOut(this.exclude);

  final List<String> exclude;

  /// Left out of the copy, relative to the slim folder: a Claude project as
  /// `claude/projects/NAME/`, a Codex or Antigravity session as the name of
  /// its copy.
  final paths = <String>{};

  /// The Codex sessions left out, by id: their history lines go too.
  final codexIds = <String>{};

  /// The Antigravity conversations left out, by lowercased id: their
  /// history lines and brain transcript copies go too.
  final agyIds = <String>{};

  /// Matched Antigravity conversationId -> workspace paths, persisted
  /// independently of filtered history so exclusions survive subsequent packs.
  final agyWorkspaces = <String, Set<String>>{};

  final _projects = <String, Set<String>>{};
  final _sessions = <String, Set<String>>{};

  late final _spelled = [
    for (final text in exclude) (text, claudeName(text).toLowerCase()),
  ];

  /// The exclude entry that leaves out the project at [path] (a path, or a
  /// Claude project folder's name), or null.
  String? matchOf(String path) {
    final spelled = claudeName(path).toLowerCase();
    for (final (text, part) in _spelled) {
      if (spelled.contains(part)) return text;
    }
    return null;
  }

  /// Whether the copy named [relative] (inside the slim folder) is left out.
  bool leavesOut(String relative, {bool? isWindows}) {
    final normalized = _posixRelative(relative, isWindows: isWindows);
    if (paths.contains(normalized)) return true;
    final parts = normalized.split('/');
    return parts.length > 3 &&
        parts[0] == 'claude' &&
        parts[1] == 'projects' &&
        paths.contains('claude/projects/${parts[2]}/');
  }

  /// Whether a history record belongs to a project left out: Claude's history
  /// names its project, Antigravity's its workspace or conversation id,
  /// Codex's its session.
  bool dropsLine(Object? record) {
    if (record is! Map) return false;
    bool session(Object? id) =>
        id is String && codexIds.contains(id.toLowerCase());
    bool agy(Object? id) => id is String && agyIds.contains(id.toLowerCase());
    final project = record['project'];
    final workspace = record['workspace'];
    return (project is String && matchOf(project) != null) ||
        (workspace is String && matchOf(workspace) != null) ||
        session(record['session_id']) ||
        session(record['id']) ||
        agy(record['conversationId']);
  }

  void _project(String match, String project) =>
      _projects.putIfAbsent(match, () => {}).add(project);

  void _session(String match, String relative) =>
      _sessions.putIfAbsent(match, () => {}).add(relative);

  /// Per entry, how many projects and sessions it leaves out (0 for an entry
  /// that names nothing here, which is worth a look).
  List<Map<String, Object?>> toJson() => [
    for (final text in exclude)
      {
        'match': text,
        'projects': _projects[text]?.length ?? 0,
        'sessions': _sessions[text]?.length ?? 0,
      },
  ];
}

final _sessionId = RegExp(
  r'([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\.jsonl(\.gz)?$',
);

List<String> _folders(String path) {
  try {
    return [
      for (final entry in Directory(path).listSync(followLinks: false))
        if (entry is Directory) _posixRelative(entry.path).split('/').last,
    ];
  } on FileSystemException {
    return const [];
  }
}

String _shortHash(String text) {
  var h1 = 0x811c9dc5;
  var h2 = 0x01000193;
  for (final byte in utf8.encode(text)) {
    h1 = ((h1 ^ byte) * 0x01000193) & 0xffffffff;
    h2 = ((h2 ^ (byte + 31)) * 0x85ebca6b) & 0xffffffff;
  }
  return '${h1.toRadixString(16).padLeft(8, '0')}${h2.toRadixString(16).padLeft(8, '0')}';
}

/// Local cache path for persisted Antigravity conversation exclusions.
/// Stored under `stateHome` (outside the rsync-synced backup folder) so
/// peers never transfer excluded workspace paths or conversation IDs.
String agyExcludedCachePath(Local local, String folder) {
  var normalized = Directory(folder).absolute.path;
  if (Platform.pathSeparator == '\\') {
    normalized = normalized.replaceAll('\\', '/').toLowerCase();
  }
  normalized = normalized.replaceAll(RegExp(r'/+$'), '');
  final safeDevice = local.device.replaceAll(RegExp(r'[^A-Za-z0-9._-]'), '_');
  final label = safeDevice.length > 48 ? safeDevice.substring(0, 48) : safeDevice;
  return '${local.stateHome}/fluttairbar/excluded-agy/$label-${_shortHash(normalized)}.json';
}

Map<String, List<String>> _readAgyWorkspaces(String cachePath) {
  final file = File(cachePath);
  if (!file.existsSync()) return {};
  final String raw;
  try {
    raw = file.readAsStringSync();
  } on FileSystemException catch (error) {
    throw ConversationsError(
      'cannot read Antigravity exclusion cache $cachePath: ${error.message}',
    );
  }
  final Object? decoded;
  try {
    decoded = jsonDecode(raw);
  } on FormatException catch (error) {
    throw ConversationsError(
      'corrupt Antigravity exclusion cache $cachePath: ${error.message}',
    );
  }
  if (decoded is! Map) {
    throw ConversationsError(
      'corrupt Antigravity exclusion cache $cachePath: expected JSON object',
    );
  }
  final result = <String, List<String>>{};
  for (final entry in decoded.entries) {
    final key = entry.key;
    final value = entry.value;
    if (key is! String || value is! List) {
      throw ConversationsError(
        'corrupt Antigravity exclusion cache $cachePath: expected string -> list of strings',
      );
    }
    final workspaces = <String>[];
    for (final item in value) {
      if (item is! String || item.isEmpty) {
        throw ConversationsError(
          'corrupt Antigravity exclusion cache $cachePath: invalid workspace entry for "$key"',
        );
      }
      workspaces.add(item);
    }
    result[key] = workspaces;
  }
  return result;
}

final _agyCacheQueues = <String, Future<void>>{};

void _withFileLock(String lockPath, void Function() action) {
  final file = File(lockPath);
  file.parent.createSync(recursive: true);
  final handle = file.openSync(mode: FileMode.append);
  try {
    handle.lockSync(FileLock.blockingExclusive);
    try {
      action();
    } finally {
      handle.unlockSync();
    }
  } finally {
    handle.closeSync();
  }
}

/// Merges [discovered] conversationId -> workspace mappings into [cachePath]
/// while holding both an in-process queue and an OS file lock so concurrent
/// packs never drop each other's exclusions. Fails closed on corrupt JSON.
Future<void> updateAgyWorkspaces(
  String cachePath,
  Map<String, Set<String>> discovered,
) async {
  if (discovered.isEmpty) return;
  final previous = _agyCacheQueues[cachePath] ?? Future<void>.value();
  final done = Completer<void>();
  _agyCacheQueues[cachePath] = done.future;
  await previous;
  try {
    _withFileLock('$cachePath.lock', () {
      final merged = <String, Set<String>>{
        for (final entry in _readAgyWorkspaces(cachePath).entries)
          entry.key: entry.value.toSet(),
      };
      var changed = false;
      for (final entry in discovered.entries) {
        final target = merged.putIfAbsent(entry.key, () => <String>{});
        for (final workspace in entry.value) {
          if (target.add(workspace)) changed = true;
        }
      }
      if (!changed) return;
      final sorted = {
        for (final key in merged.keys.toList()..sort())
          key: merged[key]!.toList()..sort(),
      };
      _writeTempAtomically(cachePath, jsonEncode(sorted));
    });
  } finally {
    done.complete();
    if (identical(_agyCacheQueues[cachePath], done.future)) {
      _agyCacheQueues.remove(cachePath);
    }
  }
}

/// What [exclude] leaves out of this device's history and of its slim copy
/// in [folder].
LeftOut findLeftOut(Local local, List<String> exclude, String folder) {
  final left = LeftOut(exclude);
  if (exclude.isEmpty) return left;
  // Claude: the project folder's name is its path.
  final names = {
    ..._folders('${local.home}/.claude/projects'),
    ..._folders('$folder/claude/projects'),
  };
  for (final name in names) {
    final match = left.matchOf(name);
    if (match == null) continue;
    left.paths.add('claude/projects/$name/');
    left._project(match, name);
    for (final base in [
      '${local.home}/.claude/projects/$name',
      '$folder/claude/projects/$name',
    ]) {
      for (final file in filesBelow(base)) {
        if (!file.endsWith('.jsonl') && !file.endsWith('.jsonl.gz')) continue;
        final rest = _posixRelative(file.substring(base.length + 1));
        left._session(
          match,
          '$name/${rest.replaceFirst(RegExp(r'\.gz$'), '')}',
        );
      }
    }
  }
  // Codex: each session names the folder it ran in; a copy whose session is
  // gone here is read for it.
  void codex(String relative, String path) {
    final cwd = sessionCwd(path);
    final match = cwd == null ? null : left.matchOf(cwd);
    if (match == null) return;
    left.paths.add('$relative.gz');
    left._project(match, claudeName(cwd!));
    left._session(match, relative);
    final id = _sessionId.firstMatch(path)?.group(1);
    if (id != null) left.codexIds.add(id.toLowerCase());
  }

  for (final from in ['sessions', 'archived_sessions']) {
    final base = '${local.home}/.codex/$from';
    for (final source in filesBelow(base)) {
      if (!source.endsWith('.jsonl')) continue;
      final relative =
          'codex/$from/${_posixRelative(source.substring(base.length + 1))}';
      codex(relative, source);
    }
    final copies = '$folder/codex/$from';
    for (final copy in filesBelow(copies)) {
      if (!copy.endsWith('.jsonl.gz')) continue;
      final relative =
          'codex/$from/${_posixRelative(copy.substring(copies.length + 1, copy.length - 3))}';
      codex(relative, copy);
    }
  }
  // Antigravity: history.jsonl maps conversationId to workspace (read the
  // live file, any existing slim copy, and previously persisted exclusions).
  // Transcripts without an entry there are checked for every structured
  // top-level `workspace` field; transcript text is never treated as metadata.
  final agyMatches = <String, (String match, String workspace)>{};
  void recordAgyWorkspace(String id, String workspace) {
    final match = left.matchOf(workspace);
    if (match == null) return;
    final key = id.toLowerCase();
    left.agyIds.add(key);
    left.agyWorkspaces.putIfAbsent(key, () => <String>{}).add(workspace);
    agyMatches.putIfAbsent(key, () => (match, workspace));
  }

  void scanAgyHistory(String path) {
    for (final record in _jsonlRecords(path)) {
      final workspace = record['workspace'];
      final id = record['conversationId'];
      if (workspace is! String || id is! String || id.isEmpty) continue;
      recordAgyWorkspace(id, workspace);
    }
  }

  scanAgyHistory('${local.home}/.gemini/antigravity-cli/history.jsonl');
  scanAgyHistory('$folder/agy/history.jsonl.gz');
  for (final entry
      in _readAgyWorkspaces(agyExcludedCachePath(local, folder)).entries) {
    for (final workspace in entry.value) {
      recordAgyWorkspace(entry.key, workspace);
    }
  }
  for (final base in [
    '${local.home}/.gemini/antigravity-cli/brain',
    '$folder/agy/brain',
  ]) {
    for (final file in filesBelow(base)) {
      final rest = _posixRelative(file.substring(base.length + 1));
      if (!includedHistoryFile('agy/brain', rest)) continue;
      final id = rest.split('/').first.toLowerCase();
      for (final workspace in agyWorkspaces(file)) {
        recordAgyWorkspace(id, workspace);
      }
      final found = agyMatches[id];
      if (found == null) continue;
      final clean = rest.replaceFirst(RegExp(r'\.gz$'), '');
      left.paths.add('agy/brain/$clean.gz');
      left._project(found.$1, claudeName(found.$2));
      left._session(found.$1, 'agy/brain/$clean');
    }
  }
  return left;
}

/// Reads JSON object records from a plain or gzip JSONL file, skipping
/// unreadable or malformed lines.
Iterable<Map<Object?, Object?>> _jsonlRecords(String path) sync* {
  final file = File(path);
  if (!file.existsSync()) return;
  try {
    final bytes = file.readAsBytesSync();
    final text = utf8.decode(
      path.endsWith('.gz') ? gzip.decode(bytes) : bytes,
      allowMalformed: true,
    );
    for (final line in const LineSplitter().convert(text)) {
      if (line.trim().isEmpty) continue;
      try {
        final decoded = jsonDecode(line);
        if (decoded is Map) yield decoded;
      } on Object {
        // Malformed line cannot supply reliable metadata.
      }
    }
  } on Object {
    // Unreadable or corrupt file supplies no records.
  }
}

final _workspaceKey = ascii.encode('"workspace"');

/// Finds every structured top-level `workspace` field in an Antigravity
/// transcript. Transcript text is never treated as metadata.
class _AgyWorkspaceFinder implements Sink<List<int>> {
  final workspaces = <String>{};
  final _line = BytesBuilder(copy: false);

  void _record() {
    try {
      final raw = _line.takeBytes();
      if (!_contains(raw, _workspaceKey)) return;
      final record = jsonDecode(utf8.decode(raw));
      if (record is! Map) return;
      final value = record['workspace'];
      if (value is String && value.isNotEmpty) workspaces.add(value);
    } on Object {
      // A malformed line cannot supply reliable metadata.
    }
  }

  @override
  void add(List<int> chunk) {
    var start = 0;
    for (var i = 0; i < chunk.length; i++) {
      if (chunk[i] != 10) continue;
      _line.add(chunk.sublist(start, i));
      _record();
      start = i + 1;
    }
    _line.add(chunk.sublist(start));
  }

  @override
  void close() {
    _record();
  }
}

/// All structured top-level `workspace` fields from an Antigravity transcript
/// (JSONL or gzip copy); empty when none are present.
Set<String> agyWorkspaces(String path) {
  final found = _AgyWorkspaceFinder();
  RandomAccessFile? file;
  try {
    file = File(path).openSync();
    final Sink<List<int>> input = path.endsWith('.gz')
        ? gzip.decoder.startChunkedConversion(found)
        : found;
    while (true) {
      final chunk = file.readSync(1 << 16);
      if (chunk.isEmpty) break;
      input.add(chunk);
    }
    input.close();
  } on Object {
    found.close();
  } finally {
    file?.closeSync();
  }
  return found.workspaces;
}

/// First structured top-level `workspace` field from an Antigravity
/// transcript (JSONL or gzip copy); null when none is present.
String? agyWorkspace(String path) => agyWorkspaces(path).firstOrNull;

/// Finds a folder in JSONL records, preferring session metadata over older
/// environment context text. Transcript text is never treated as metadata.
class _CwdFinder implements Sink<List<int>> {
  String? cwd;
  String? _environmentCwd;
  final _line = BytesBuilder(copy: false);

  void _record() {
    try {
      final record = jsonDecode(utf8.decode(_line.takeBytes()));
      if (record is! Map) return;
      final type = record['type'];
      final payload = record['payload'];
      if ((type == 'session_meta' || type == 'turn_context' || type == null) &&
          payload is Map &&
          payload['cwd'] is String &&
          (payload['cwd'] as String).isNotEmpty) {
        cwd = payload['cwd'] as String;
        return;
      }
      if (type != 'message' || record['content'] is! List) return;
      for (final item in record['content'] as List) {
        if (item is! Map || item['text'] is! String) continue;
        final text = item['text'] as String;
        final environment = RegExp(
          r'<environment_context>\s*<cwd>([^<]+)</cwd>',
        ).firstMatch(text);
        _environmentCwd ??= environment?.group(1);
      }
    } on Object {
      // A malformed line cannot supply reliable metadata.
    }
  }

  @override
  void add(List<int> chunk) {
    var start = 0;
    for (var i = 0; i < chunk.length; i++) {
      if (chunk[i] != 10) continue;
      _line.add(chunk.sublist(start, i));
      _record();
      if (cwd != null) return;
      start = i + 1;
    }
    _line.add(chunk.sublist(start));
  }

  @override
  void close() {
    if (cwd == null) _record();
    cwd ??= _environmentCwd;
  }
}

/// The folder a Codex session ran in, from its metadata or older environment
/// context. Reads JSONL and gzip copies; null when neither names a folder.
String? sessionCwd(String path) {
  final found = _CwdFinder();
  RandomAccessFile? file;
  try {
    file = File(path).openSync();
    final Sink<List<int>> input = path.endsWith('.gz')
        ? gzip.decoder.startChunkedConversion(found)
        : found;
    while (found.cwd == null) {
      final chunk = file.readSync(1 << 16);
      if (chunk.isEmpty) break;
      input.add(chunk);
    }
    input.close();
  } on Object {
    // Unreadable or broken: valid records read so far still count.
    found.close();
  } finally {
    file?.closeSync();
  }
  return found.cwd;
}

List<Map<String, Object?>> _tables(Object? value, String name) {
  if (value == null) return const [];
  if (value is List<Map<String, Object?>>) return value;
  throw TomlError('$name should be [[$name]] tables');
}

/// The state kept between copies: the last run of each direction.
class CopyState {
  CopyState(this.local);
  final Local local;

  String get ownPath => '${local.stateHome}/fluttairbar/conversations.json';

  List<Map<String, Object?>> read() {
    for (final path in [ownPath]) {
      final file = File(path);
      if (!file.existsSync()) continue;
      try {
        return (jsonDecode(file.readAsStringSync()) as List)
            .cast<Map<String, Object?>>();
      } on Object {
        return [];
      }
    }
    return [];
  }

  void write(List<Map<String, Object?>> runs) => writeAtomically(
    ownPath,
    const JsonEncoder.withIndent('  ').convert(runs),
  );
}

// ------------------------------------------------------------------ pack

/// Every regular file below [path] (or [path] itself), sorted; links are
/// not followed and unreadable folders are skipped.
List<String> filesBelow(String path, {bool strict = false}) {
  final out = <String>[];
  final stack = [path];
  while (stack.isNotEmpty) {
    final next = stack.removeLast();
    final type = FileSystemEntity.typeSync(next, followLinks: false);
    if (type == FileSystemEntityType.file) {
      out.add(next);
    } else if (type == FileSystemEntityType.directory) {
      try {
        stack.addAll(
          Directory(next).listSync(followLinks: false).map((e) => e.path),
        );
      } on FileSystemException {
        if (strict) rethrow;
        // An unreadable folder: what can be read is still copied.
      }
    }
  }
  return out..sort();
}

/// (size, mtime in microseconds) of a file.
(int, int)? fileState(String path) {
  try {
    final stat = File(path).statSync();
    if (stat.type == FileSystemEntityType.notFound) return null;
    return (stat.size, stat.modified.microsecondsSinceEpoch);
  } on FileSystemException {
    return null;
  }
}

const _note = 'screenshot left out of this copy';

/// Replaces screenshots inside one transcript record with a short note.
/// Claude stores them as `{"type":"base64","media_type":"image/…",
/// "data":…}`, Codex as `data:image/…;base64,…` strings.
Object? stripImages(Object? value, List<int> count) {
  if (value is Map<String, Object?>) {
    final type = value['type'];
    final media = value['media_type'];
    final data = value['data'];
    if (type == 'base64' &&
        media is String &&
        media.startsWith('image/') &&
        data is String) {
      count[0]++;
      value['data'] = '[$_note: ${data.length * 3 ~/ 4 ~/ 1024} KB]';
      return value;
    }
    if ((type == 'input_image' || type == 'image') &&
        value['image_url'] is String &&
        (value['image_url'] as String).startsWith('data:image/')) {
      final data = value['image_url'] as String;
      count[0]++;
      value['image_url'] = '[$_note: ${data.length * 3 ~/ 4 ~/ 1024} KB]';
    }
    for (final key in value.keys.toList()) {
      value[key] = stripImages(value[key], count);
    }
    return value;
  }
  if (value is List<Object?>) {
    for (var i = 0; i < value.length; i++) {
      value[i] = stripImages(value[i], count);
    }
    return value;
  }
  return value;
}

final _base64Word = ascii.encode('base64');

int _indexOf(List<int> haystack, List<int> needle) {
  outer:
  for (var i = 0; i + needle.length <= haystack.length; i++) {
    for (var j = 0; j < needle.length; j++) {
      if (haystack[i + j] != needle[j]) continue outer;
    }
    return i;
  }
  return -1;
}

bool _contains(List<int> haystack, List<int> needle) =>
    _indexOf(haystack, needle) >= 0;

/// One transcript line without its screenshots; a line that is not JSON is
/// kept as it is.
List<int> slimLine(List<int> line, List<int> count) {
  if (!_contains(line, _base64Word)) return line;
  try {
    final value = jsonDecode(utf8.decode(line));
    final before = count[0];
    final slim = stripImages(value, count);
    return count[0] == before ? line : utf8.encode(jsonEncode(slim));
  } on Object {
    return line;
  }
}

bool alreadyCompressed(String path) =>
    RegExp(r'\.(gz|zst|xz|bz2|zip)$').hasMatch(path);

/// The copy's path for a source file: `.gz` added unless it is compressed.
String copyName(String relative, String source) =>
    alreadyCompressed(source) ? relative : '$relative.gz';

/// Folder-safe name for an extra folder: `/srv/x/y` → `srv-x-y`.
String extraName(String path) => path
    .replaceAll(RegExp(r'^/+|/+$'), '')
    .replaceAll(RegExp(r'[^A-Za-z0-9._]'), '-');

// Older packers reordered object keys. Message and content arrays stay ordered.
bool _sameJson(Object? a, Object? b) {
  if (a is Map && b is Map) {
    return a.length == b.length &&
        a.keys.every((k) => b.containsKey(k) && _sameJson(a[k], b[k]));
  }
  if (a is List && b is List) {
    if (a.length != b.length) return false;
    for (var i = 0; i < a.length; i++) {
      if (!_sameJson(a[i], b[i])) return false;
    }
    return true;
  }
  return a == b;
}

/// Compare every included JSONL record in order, without printing its contents.
/// Only the same structured image fields that pack removes may differ.
Future<Map<String, Object?>> verifyHistory(
  Local local,
  ConversationSettings settings,
  String provider,
) async {
  final folder = '${local.home}/$backupRoot/${local.device}';
  final left = findLeftOut(local, settings.exclude, folder);
  var files = 0, records = 0, failed = 0, skipped = 0, sessions = 0, opaque = 0;
  final errors = <String, int>{};
  for (final (from, to) in historySources) {
    if (!to.startsWith('$provider/')) continue;
    final root = '${local.home}/$from';
    for (final path in filesBelow(root, strict: true)) {
      final rest = path == root
          ? ''
          : _posixRelative(path.substring(root.length + 1));
      if (!_isSafeRelative(rest)) {
        errors.update('unsafe relative path', (n) => n + 1, ifAbsent: () => 1);
        failed++;
        continue;
      }
      if (!includedHistoryFile(to, rest) || !path.endsWith('.jsonl')) continue;
      final relative = rest.isEmpty ? to : '$to/$rest';
      final name = copyName(relative, path);
      if (left.leavesOut(name)) {
        skipped++;
        continue;
      }
      files++;
      final history = _historyFiles.contains(relative);
      final lines = StreamIterator(
        File('$folder/$name')
            .openRead()
            .transform(gzip.decoder)
            .transform(utf8.decoder)
            .transform(const LineSplitter()),
      );
      try {
        final before = fileState(path);
        var count = 0;
        await for (final line in File(
          path,
        ).openRead().transform(utf8.decoder).transform(const LineSplitter())) {
          Object? value;
          try {
            value = jsonDecode(line);
          } on FormatException {
            // Preserve a damaged source line verbatim, but never count it as JSON.
            if (!await lines.moveNext() || lines.current != line) rethrow;
            opaque++;
            continue;
          }
          if (history && left.dropsLine(value)) continue;
          if (!await lines.moveNext()) throw const FormatException('short');
          if (lines.current != line) {
            final archived = jsonDecode(lines.current);
            if (!_sameJson(value, archived) &&
                !_sameJson(stripImages(value, [0]), archived)) {
              throw const FormatException('changed');
            }
          }
          count++;
        }
        if (await lines.moveNext() ||
            before == null ||
            before != fileState(path)) {
          throw const FormatException('extra or unstable');
        }
        records += count;
        if (!history && count > 0) sessions++;
      } on Object catch (error) {
        final reason =
            error is FormatException &&
                const {
                  'changed',
                  'short',
                  'extra or unstable',
                }.contains(error.message)
            ? error.message
            : error.runtimeType.toString();
        errors.update(reason, (n) => n + 1, ifAbsent: () => 1);
        failed++;
      } finally {
        await lines.cancel();
      }
    }
  }
  return {
    'schema_version': conversationsSchema,
    'provider': provider,
    'files': files,
    'session_files': sessions,
    'unparsed_lines': opaque,
    'records': records,
    'excluded_files': skipped,
    'failed': failed,
    'errors': errors,
    'ok': failed == 0 && sessions > 0,
  };
}

/// Writes the slim copy of [source] to [target] (through a temporary file).
/// A line whose record [drop] says no to is left out and counted in
/// [dropped].
Future<void> packFile(
  String source,
  String target,
  List<int> images, {
  bool Function(Object? record)? drop,
  List<int>? dropped,
}) async {
  final temporary = _uniqueTempPath(target);
  if (alreadyCompressed(source)) {
    try {
      File(source).copySync(temporary);
    } on Object {
      try {
        if (File(temporary).existsSync()) File(temporary).deleteSync();
      } on FileSystemException {
        // Best-effort cleanup.
      }
      rethrow;
    }
  } else {
    final sink = File(temporary).openWrite();
    final gzipped = GZipCodec(level: 6).encoder.startChunkedConversion(sink);
    final transcript = source.endsWith('.jsonl');
    final pending = BytesBuilder(copy: false);
    bool drops(List<int> line) {
      try {
        return drop!(jsonDecode(utf8.decode(line)));
      } on Object {
        return false; // not a record: kept as it is
      }
    }

    void emit(List<int> line, bool newline) {
      if (drop != null && drops(line)) {
        if (dropped != null) dropped[0]++;
        return;
      }
      gzipped.add(transcript ? slimLine(line, images) : line);
      if (newline) gzipped.add(const [10]);
    }

    try {
      await for (final read in File(source).openRead()) {
        final chunk = read is Uint8List ? read : Uint8List.fromList(read);
        var start = 0;
        for (var i = 0; i < chunk.length; i++) {
          if (chunk[i] != 10) continue;
          if (pending.isEmpty) {
            emit(Uint8List.sublistView(chunk, start, i), true);
          } else {
            pending.add(Uint8List.sublistView(chunk, start, i));
            emit(pending.takeBytes(), true);
          }
          start = i + 1;
        }
        if (start < chunk.length) {
          pending.add(Uint8List.sublistView(chunk, start));
        }
      }
      if (pending.isNotEmpty) emit(pending.takeBytes(), false);
      gzipped.close();
      await sink.done;
    } on Object {
      gzipped.close();
      await sink.done.catchError((_) {});
      if (File(temporary).existsSync()) File(temporary).deleteSync();
      rethrow;
    }
  }
  File(temporary).renameSync(target);
}

/// This device's slim copy, brought up to date. The projects the exclude
/// list names are not packed, and their lines are left out of the history
/// files (rewritten then at every pack); their copies made before stay, and
/// `excluded_paths` names them so a copy leaves them where they are.
Future<Map<String, Object?>> pack(
  Local local,
  ConversationSettings settings,
) async {
  final folder = '${local.home}/$backupRoot/${local.device}';
  Directory(folder).createSync(recursive: true);
  final left = findLeftOut(local, settings.exclude, folder);
  await updateAgyWorkspaces(
    agyExcludedCachePath(local, folder),
    left.agyWorkspaces,
  );
  final manifestPath = '$folder/$_manifestName';
  final manifest = <String, Object?>{};
  try {
    manifest.addAll(
      (jsonDecode(File(manifestPath).readAsStringSync()) as Map)
          .cast<String, Object?>(),
    );
  } on Object {
    // No manifest yet, or a broken one: every file is packed again.
  }
  final report = <String, Object?>{
    'schema_version': conversationsSchema,
    'device': local.device,
    'folder': folder,
    'packed': 0,
    'unchanged': 0,
    'failed': <String>[],
    'original_bytes': 0,
    'copy_bytes': 0,
    'images_left_out': 0,
    'sessions': 0,
    'exclude': settings.exclude,
    'excluded': left.toJson(),
    'excluded_paths': left.paths.toList()..sort(),
    'history_lines_left_out': 0,
  };
  void add(String key, int amount) =>
      report[key] = (report[key] as int) + amount;
  final roots = [
    for (final (from, to) in historySources) ('${local.home}/$from', to),
    for (final (device, path) in settings.extras)
      if (device == local.device) (path, 'extra/${extraName(path)}'),
  ];
  final images = [0];
  final dropped = [0];
  for (final (root, into) in roots) {
    if (FileSystemEntity.typeSync(root) == FileSystemEntityType.notFound) {
      continue;
    }
    for (final source in filesBelow(root)) {
      final rest = source == root
          ? ''
          : _posixRelative(source.substring(root.length + 1));
      if (!_isSafeRelative(rest)) {
        (report['failed'] as List<String>).add(
          '${rest.isEmpty ? into : '$into/$rest'}: unsafe relative path',
        );
        continue;
      }
      if (!includedHistoryFile(into, rest)) continue;
      final relative = rest.isEmpty ? into : '$into/$rest';
      if (left.leavesOut(copyName(relative, source))) continue;
      final state = fileState(source);
      if (state == null) continue;
      if (source.endsWith('.jsonl')) add('sessions', 1);
      add('original_bytes', state.$1);
      final target = '$folder/${copyName(relative, source)}';
      final known = manifest[relative];
      // With an exclude list the history files are written again each
      // time: which lines go depends on the list, not only on the file.
      final filtered =
          settings.exclude.isNotEmpty && _historyFiles.contains(relative);
      final unchanged =
          !filtered &&
          known is List &&
          known.length == 2 &&
          known[0] == state.$1 &&
          known[1] == state.$2 &&
          File(target).existsSync();
      if (unchanged) {
        add('unchanged', 1);
      } else {
        try {
          await packFile(
            source,
            target,
            images,
            drop: filtered ? left.dropsLine : null,
            dropped: dropped,
          );
          manifest[relative] = [state.$1, state.$2];
          add('packed', 1);
        } on Object catch (error) {
          (report['failed'] as List<String>).add('$relative: $error');
        }
      }
      try {
        add('copy_bytes', File(target).lengthSync());
      } on FileSystemException {
        // Not packed: nothing to count.
      }
    }
  }
  report['images_left_out'] = images[0];
  report['history_lines_left_out'] = dropped[0];
  _writeTempAtomically(manifestPath, jsonEncode(manifest));
  return report;
}

// ------------------------------------------------------------------ copy

/// How to reach a device: the SSH command (shell words, as rsync's `-e`
/// takes them), the host to give it, and what packs there where this CLI is
/// not installed (a shell command that writes the same slim copy and prints
/// the same JSON report; a device this CLI has no build for).
class Reach {
  const Reach(this.rsh, this.host, {this.pack});
  final String rsh;
  final String host;
  final String? pack;

  /// Runs [command] there with this SSH.
  Future<ProcessResult> run(String command, {Duration? timeout}) => runShell(
    '$rsh ${shellQuote(host)} ${shellQuote(command)}',
    timeout: timeout ?? _longTimeout,
  );
}

/// The default SSH: the user's own configuration, never a password prompt.
const defaultRsh = 'ssh -o BatchMode=yes -o ConnectTimeout=10';

/// Finds fluttairbar-cli on the other device and runs it there; where it
/// is not installed, [otherwise] runs instead, if given.
String remoteCli(String args, {String? otherwise}) =>
    'for f in "\$HOME/.local/bin/fluttairbar-cli" "\$(command -v fluttairbar-cli 2>/dev/null)" /opt/homebrew/bin/fluttairbar-cli /usr/local/bin/fluttairbar-cli; do [ -n "\$f" ] && [ -x "\$f" ] && exec "\$f" $args; done; ${otherwise ?? 'echo "error=fluttairbar-cli is not installed there"; exit 127'}';

/// Copies [from] to [to], leaving out [leaveOut] (paths inside [from], as a
/// pack's `excluded_paths` names them).
Future<String> _rsync(
  Reach reach,
  int limit,
  String from,
  String to, {
  Iterable<String> leaveOut = const [],
}) async {
  final patterns = [
    for (final path in leaveOut)
      if (path.isNotEmpty && !path.contains('\n') && !path.contains('\r'))
        '/$path',
  ];
  final scratch = patterns.isEmpty
      ? null
      : Directory.systemTemp.createTempSync('fluttairbar-exclude-');
  final ProcessResult result;
  try {
    if (scratch != null) {
      File(
        '${scratch.path}/list',
      ).writeAsStringSync('${patterns.join('\n')}\n');
    }
    final words = [
      'rsync',
      '-a',
      '--partial',
      '--exclude=.*.part',
      '--exclude=$_agyExcludedName',
      if (scratch != null) '--exclude-from=${scratch.path}/list',
      '--stats',
      if (limit > 0) '--bwlimit=$limit',
      '-e',
      reach.rsh,
      from,
      to,
    ];
    result = await runShell(
      words.map(shellQuote).join(' '),
      timeout: _longTimeout,
    );
  } finally {
    scratch?.deleteSync(recursive: true);
  }
  if (result.exitCode != 0) {
    final lines = '${result.stderr}'.trim().split('\n');
    throw ConversationsError(
      'rsync: ${lines.last.isEmpty ? 'failed' : lines.last}',
    );
  }
  return '${result.stdout}'
      .split('\n')
      .firstWhere(
        (line) =>
            line.startsWith('Total transferred file size') ||
            line.startsWith('Total bytes sent'),
        orElse: () => '',
      )
      .trim();
}

Map<String, Object?> _run(
  String from,
  String to,
  String result,
  String detail,
) => {
  'from': from,
  'to': to,
  'result': result,
  'detail': detail,
  'at_unix_seconds': unixNow(),
  'failing_since_unix_seconds': 0,
};

/// The exclude entries a pack report does not say it applied.
List<String> _notApplied(List<String> exclude, Map<String, Object?> report) {
  final applied = report['exclude'];
  return [
    for (final text in exclude)
      if (applied is! List || !applied.contains(text)) text,
  ];
}

List<String> _excludedPaths(Map<String, Object?>? report) => [
  ...?(report?['excluded_paths'] as List?)?.whereType<String>(),
];

/// Both sides of every pair this device is in, packed and copied to each
/// other. Never deletes anything. [reach] says how to get to a device
/// (default: `ssh NAME`) and what packs there without this CLI.
///
/// The exclude list holds in both directions: the other side packs with it
/// too (`--exclude`, added to its own), a side whose report does not say it
/// applied it is not copied from, and each side's `excluded_paths` stay
/// where they are.
Future<Map<String, Object?>> copy({
  required Local local,
  required ConversationSettings settings,
  required bool execute,
  Map<String, Reach> reach = const {},
  int? bwlimit,
}) async {
  final me = local.device;
  final pairs = settings.pairs.where((p) => p.$1 == me || p.$2 == me).toList();
  if (pairs.isEmpty) {
    throw ConversationsError(
      '$me is in no pair; add [[pair]] devices = ["$me", "OTHER"] to the conversations settings',
    );
  }
  final limit = settings.bwlimitKbps ?? bwlimit ?? 0;
  final exclude = settings.exclude;
  final withExclude = [
    for (final text in exclude) ' --exclude ${shellQuote(text)}',
  ].join();
  final runs = <Map<String, Object?>>[];
  for (final pair in pairs) {
    final peer = pair.$1 == me ? pair.$2 : pair.$1;
    if (!execute) {
      runs
        ..add(
          _run(
            peer,
            me,
            'planned',
            'would pack $peer and copy its history here',
          ),
        )
        ..add(
          _run(
            me,
            peer,
            'planned',
            'would pack $me and copy its history to $peer',
          ),
        );
      continue;
    }
    final via = reach[peer] ?? Reach(defaultRsh, peer);
    // Here first: a failure on the other side does not stop this one.
    Object? localError;
    Map<String, Object?>? mine;
    try {
      mine = await pack(local, settings);
    } on Object catch (error) {
      localError = error;
    }
    var pullUnreachable = false;
    try {
      final remote = await via.run(
        remoteCli(
          'conversations pack --format json$withExclude',
          otherwise: via.pack == null ? null : '${via.pack}$withExclude',
        ),
      );
      final out = '${remote.stdout}';
      if (remote.exitCode == 255) {
        pullUnreachable = true;
        final detail = '${remote.stderr}'.trim();
        throw ConversationsError(
          detail.isEmpty ? '$peer did not answer over SSH' : detail,
        );
      }
      if (remote.exitCode == 64) {
        throw ConversationsError(
          'packing on $peer: the fluttairbar-cli there is older than conversations${exclude.isEmpty ? '' : ' exclude'}; update it',
        );
      }
      final theirs = _report(out);
      if (theirs == null) {
        final last = '$out${remote.stderr}'.trim().split('\n').last;
        throw ConversationsError(
          'packing on $peer: ${last.isEmpty ? 'no answer' : last.replaceFirst('error=', '')}',
        );
      }
      final missing = _notApplied(exclude, theirs);
      if (missing.isNotEmpty) {
        throw ConversationsError(
          'packing on $peer did not apply exclude ${missing.map((t) => '"$t"').join(', ')} (its packer is older than exclude): nothing copied from $peer; update it',
        );
      }
      if (theirs['failed'] is List && (theirs['failed'] as List).isNotEmpty) {
        throw ConversationsError(
          'packing on $peer failed: ${(theirs['failed'] as List).join(', ')}',
        );
      }
      final target = '${local.home}/$backupRoot/$peer';
      Directory(target).createSync(recursive: true);
      runs.add(
        _run(
          peer,
          me,
          'ok',
          await _rsync(
            via,
            limit,
            '${via.host}:$backupRoot/$peer/',
            '$target/',
            leaveOut: _excludedPaths(theirs),
          ),
        ),
      );
    } on Object catch (error) {
      final run = _run(peer, me, 'failed', '$error');
      if (pullUnreachable) {
        run['unreachable'] = true;
      }
      runs.add(run);
    }
    if (localError != null) {
      runs.add(_run(me, peer, 'failed', 'packing here: $localError'));
      continue;
    }
    if (mine?['failed'] is List && (mine!['failed'] as List).isNotEmpty) {
      runs.add(
        _run(
          me,
          peer,
          'failed',
          'packing here: ${(mine['failed'] as List).join(', ')}',
        ),
      );
      continue;
    }
    var pushUnreachable = false;
    try {
      final made = await via.run(
        'mkdir -p "\$HOME"/${shellQuote('$backupRoot/$me')}',
        timeout: const Duration(minutes: 1),
      );
      if (made.exitCode != 0) {
        if (made.exitCode == 255) {
          pushUnreachable = true;
        }
        final detail = '${made.stderr}'.trim();
        throw ConversationsError(
          detail.isEmpty ? '$peer did not answer over SSH' : detail,
        );
      }
      runs.add(
        _run(
          me,
          peer,
          'ok',
          await _rsync(
            via,
            limit,
            '${local.home}/$backupRoot/$me/',
            '${via.host}:$backupRoot/$me/',
            leaveOut: _excludedPaths(mine),
          ),
        ),
      );
    } on Object catch (error) {
      final run = _run(me, peer, 'failed', '$error');
      if (pushUnreachable) {
        run['unreachable'] = true;
      }
      runs.add(run);
    }
  }
  if (execute) {
    final state = CopyState(local);
    final previous = state.read();
    for (final run in runs.where((run) => run['result'] == 'failed')) {
      final before = previous
          .where(
            (p) =>
                p['from'] == run['from'] &&
                p['to'] == run['to'] &&
                p['result'] == 'failed',
          )
          .firstOrNull;
      run['failing_since_unix_seconds'] = before == null
          ? run['at_unix_seconds']
          : ((before['failing_since_unix_seconds'] as int? ?? 0) > 0
                ? before['failing_since_unix_seconds']
                : before['at_unix_seconds']);
    }
    state.write(runs);
  }
  return {
    'schema_version': conversationsSchema,
    'executed': execute,
    'runs': runs,
  };
}

/// The pack report in [text], or null when it is none.
Map<String, Object?>? _report(String text) {
  try {
    final value = jsonDecode(text.trim());
    return value is Map && value['schema_version'] != null
        ? value.cast<String, Object?>()
        : null;
  } on Object {
    return null;
  }
}

// ---------------------------------------------------------------- status

/// What is kept here: the originals, the slim copies per device, the pairs,
/// the last copies, each direction that keeps failing with for how many
/// days (from the failures recorded run after run and from the age of the
/// newest copy held here, which covers failures from before they were
/// recorded), and per exclude entry how many projects and sessions it
/// leaves out.
Map<String, Object?> status(Local local, ConversationSettings settings) {
  var sessions = 0;
  var originalBytes = 0;
  for (final (from, to) in historySources) {
    final root = '${local.home}/$from';
    for (final file in filesBelow(root)) {
      final rest = file == root
          ? ''
          : _posixRelative(file.substring(root.length + 1));
      if (!includedHistoryFile(to, rest)) continue;
      if (file.endsWith('.jsonl')) sessions++;
      originalBytes += fileState(file)?.$1 ?? 0;
    }
  }
  final copies = <Map<String, Object?>>[];
  final root = Directory('${local.home}/$backupRoot');
  if (root.existsSync()) {
    for (final entry in root.listSync()) {
      if (entry is! Directory) continue;
      var files = 0, bytes = 0, newest = 0;
      for (final file in filesBelow(entry.path)) {
        if (_posixRelative(file).split('/').last.startsWith('.')) continue;
        final state = fileState(file);
        if (state == null) continue;
        files++;
        bytes += state.$1;
        if (state.$2 ~/ 1000000 > newest) newest = state.$2 ~/ 1000000;
      }
      copies.add({
        'device': _posixRelative(entry.path).split('/').last,
        'files': files,
        'bytes': bytes,
        'newest_unix_seconds': newest,
      });
    }
  }
  copies.sort((a, b) => '${a['device']}'.compareTo('${b['device']}'));
  final runs = CopyState(local).read();
  final now = unixNow();
  final behind = <Map<String, Object?>>[];
  for (final run in runs.where((run) => run['result'] == 'failed')) {
    final failing = run['failing_since_unix_seconds'] as int? ?? 0;
    final since = failing > 0 ? failing : run['at_unix_seconds'] as int? ?? now;
    var days = (now - since) ~/ 86400;
    final held = copies.where((c) => c['device'] == run['from']).firstOrNull;
    final newest = held?['newest_unix_seconds'] as int? ?? 0;
    if (newest > 0 && (now - newest) ~/ 86400 > days) {
      days = (now - newest) ~/ 86400;
    }
    behind.add({
      'from': run['from'],
      'to': run['to'],
      'days': days,
      'detail': run['detail'],
    });
  }
  return {
    'schema_version': conversationsSchema,
    'device': local.device,
    'sessions': sessions,
    'original_bytes': originalBytes,
    'copies': copies,
    'pairs': [
      for (final pair in settings.pairs) [pair.$1, pair.$2],
    ],
    'last_runs': runs,
    'behind': behind,
    'exclude': settings.exclude,
    'excluded': findLeftOut(
      local,
      settings.exclude,
      '${local.home}/$backupRoot/${local.device}',
    ).toJson(),
  };
}

/// Reads the settings, or refuses them with where they are.
ConversationSettings loadConversationSettings(SettingsStore store) {
  try {
    return ConversationSettings.parse(store.read());
  } on TomlError catch (error) {
    throw ConversationsError('${store.path}: $error');
  }
}

// ------------------------------------------------------------------ text

String _mb(int bytes) => '${(bytes / 1e6).toStringAsFixed(0)} MB';

/// One line per exclude entry: what it leaves out, and why.
List<String> _excludedLines(Map<String, Object?> report) => [
  for (final entry
      in (report['excluded'] as List? ?? const []).cast<Map<String, Object?>>())
    '  left out: ${_count(entry['projects'], 'project')} (${_count(entry['sessions'], 'session')}) whose path contains "${entry['match']}" (exclude)',
];

String _count(Object? n, String what) => '$n $what${n == 1 ? '' : 's'}';

String textPack(Map<String, Object?> report) {
  final lines = [
    '${report['device']}: ${report['sessions']} sessions, ${_mb(report['original_bytes'] as int)} → ${_mb(report['copy_bytes'] as int)} in ${report['folder']} (${report['packed']} packed now, ${report['unchanged']} unchanged, ${report['images_left_out']} screenshots left out now)',
    ..._excludedLines(report),
    if ((report['history_lines_left_out'] as int? ?? 0) > 0)
      '  left out: ${_count(report['history_lines_left_out'], 'history line')} of those projects',
    for (final failure in report['failed'] as List) '  failed: $failure',
  ];
  return lines.join('\n');
}

String textCopy(Map<String, Object?> report) => [
  for (final r in (report['runs'] as List).cast<Map<String, Object?>>())
    '${r['from']} → ${r['to']}: ${r['result']} ${r['detail']}',
].join('\n');

String textStatus(Map<String, Object?> report) {
  final now = unixNow();
  final copies = (report['copies'] as List).cast<Map<String, Object?>>();
  final lines = [
    'Conversation history on ${report['device']}: ${report['sessions']} sessions, ${_mb(report['original_bytes'] as int)} (Claude, Codex and Antigravity)',
    ..._excludedLines(report),
    if (copies.isEmpty)
      '  no slim copies here yet: fluttairbar-cli conversations copy',
    for (final copy in copies)
      '  copy of ${'${copy['device']}'.padRight(14)} ${copy['files']} files, ${_mb(copy['bytes'] as int)}, newest ${copy['newest_unix_seconds'] == 0 ? '-' : '${(now - (copy['newest_unix_seconds'] as int)) ~/ 3600} h ago'}',
    for (final run
        in (report['last_runs'] as List).cast<Map<String, Object?>>())
      '  last copy ${run['from']} → ${run['to']}: ${run['result']} ${run['detail']}',
  ];
  return lines.join('\n');
}
