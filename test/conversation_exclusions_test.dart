import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/agents/conversations.dart';
import 'package:fluttairbar/agents/local.dart';

void main() {
  late Directory root;
  late Local local;
  setUp(() {
    root = Directory.systemTemp.createTempSync('exclusions-test-');
    local = Local(
      home: root.path,
      configHome: root.path,
      dataHome: root.path,
      stateHome: root.path,
      device: 'test',
    );
  });
  tearDown(() => root.deleteSync(recursive: true));

  String write(String path, String content, {bool compressed = false}) {
    final file = File('${root.path}/$path');
    file.parent.createSync(recursive: true);
    file.writeAsBytesSync(
      compressed ? gzip.encode(utf8.encode(content)) : utf8.encode(content),
    );
    return file.path;
  }

  test('metadata wins over transcript text and handles JSON formatting', () {
    final content = [
      jsonEncode({
        'type': 'response_item',
        'payload': {
          'content': [
            {
              'text':
                  '<environment_context>\n<cwd>/safe/fake</cwd>\n</environment_context> "cwd":"/safe/fake"',
            },
          ],
        },
      }),
      r'{ "type": "session_meta", "payload": { "instructions": "fake \"cwd\": \"/safe\"", "cwd": "/projects/blocked" } }',
    ].join('\n');
    for (final compressed in [false, true]) {
      final path = write(
        'session.jsonl${compressed ? '.gz' : ''}',
        content,
        compressed: compressed,
      );
      expect(sessionCwd(path), '/projects/blocked');
    }
  });

  test('legacy context, missing metadata and long records', () {
    final legacy = jsonEncode({
      'type': 'message',
      'content': [
        {
          'text':
              '<environment_context>\n  <cwd>/projects/legacy</cwd>\n</environment_context>',
        },
      ],
    });
    expect(sessionCwd(write('legacy', legacy)), '/projects/legacy');
    expect(
      sessionCwd(
        write(
          'missing',
          '{"type":"response_item","payload":{"cwd":"/fake"}}\n',
        ),
      ),
      isNull,
    );
    final long = jsonEncode({
      'type': 'turn_context',
      'payload': {'instructions': 'x' * 70000, 'cwd': '/projects/long'},
    });
    expect(sessionCwd(write('long', long)), '/projects/long');
  });

  test(
    'a compressed copy can protect a session with missing source metadata',
    () {
      const id = '12345678-1234-1234-1234-123456789abc';
      const relative = 'codex/sessions/rollout-$id.jsonl';
      write('.codex/sessions/rollout-$id.jsonl', '{"type":"message"}\n');
      write(
        'backup/$relative.gz',
        '{ "type": "session_meta", "payload": { "cwd": "/projects/blocked" } }\n',
        compressed: true,
      );
      final left = findLeftOut(local, ['blocked'], '${root.path}/backup');
      expect(left.paths, contains('$relative.gz'));
      expect(left.codexIds, contains(id));
      expect(left.dropsLine({'session_id': id}), isTrue);
      expect(left.dropsLine({'session_id': 'another'}), isFalse);
    },
  );

  test('agy history.jsonl is packed and filtered by workspace', () async {
    write(
      '.gemini/antigravity-cli/history.jsonl',
      '{"display":"work prompt","workspace":"/home/u/Documents/blocked","conversationId":"a1"}\n'
          '{"display":"own prompt","workspace":"/home/u/own","conversationId":"a2"}\n',
    );
    final settings = ConversationSettings.parse('exclude = ["blocked"]\n');
    final report = await pack(local, settings);
    final copy = File(
      '${root.path}/$backupRoot/test/agy/history.jsonl.gz',
    );
    expect(copy.existsSync(), isTrue);
    final text = utf8.decode(gzip.decode(copy.readAsBytesSync()));
    expect(text, contains('own prompt'));
    expect(text, isNot(contains('work prompt')));
    expect(report['history_lines_left_out'], 1);
  });

  test('agy brain packs only transcript.jsonl and ignores other files', () async {
    const id = 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa';
    const transcript =
        '.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript.jsonl';
    write(transcript, '{"type":"USER_INPUT","content":"hello"}\n');
    write('.gemini/antigravity-cli/brain/$id/frame.png', 'png-bytes' * 100);
    write(
      '.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript_full.jsonl',
      '{"type":"USER_INPUT","content":"full"}\n',
    );
    write(
      '.gemini/antigravity-cli/brain/$id/.system_generated/logs/chunks/00000000.jsonl',
      '{"type":"USER_INPUT","content":"chunk"}\n',
    );
    write(
      '.gemini/antigravity-cli/brain/$id/scratch/x/.system_generated/logs/transcript.jsonl',
      '{"type":"USER_INPUT","content":"nested"}\n',
    );
    final settings = ConversationSettings();
    final st = status(local, settings);
    expect(st['sessions'], 1);
    expect(st['original_bytes'], File('${root.path}/$transcript').lengthSync());

    final report = await pack(local, settings);
    expect(report['sessions'], 1);
    expect(
      report['original_bytes'],
      File('${root.path}/$transcript').lengthSync(),
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$id/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isTrue,
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$id/frame.png.gz',
      ).existsSync(),
      isFalse,
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$id/.system_generated/logs/transcript_full.jsonl.gz',
      ).existsSync(),
      isFalse,
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$id/.system_generated/logs/chunks/00000000.jsonl.gz',
      ).existsSync(),
      isFalse,
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$id/scratch/x/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isFalse,
    );

    final verified = await verifyHistory(local, settings, 'agy');
    expect(verified['ok'], isTrue);
    expect(verified['files'], 1);
    expect(verified['session_files'], 1);
  });

  test('agy exclusion drops matching history line and brain transcript', () async {
    const blockedId = 'bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb';
    const keptId = 'cccccccc-cccc-cccc-cccc-cccccccccccc';
    const backupOnlyId = 'dddddddd-dddd-dddd-dddd-dddddddddddd';
    const metaId = 'eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee';
    const textOnlyId = 'ffffffff-ffff-ffff-ffff-ffffffffffff';
    write(
      '.gemini/antigravity-cli/history.jsonl',
      '{"display":"work","workspace":"/home/u/Documents/blocked","conversationId":"$blockedId"}\n'
          '{"display":"work followup","workspace":"/home/u/other","conversationId":"$blockedId"}\n'
          '{"display":"own","workspace":"/home/u/own","conversationId":"$keptId"}\n',
    );
    write(
      '.gemini/antigravity-cli/brain/$blockedId/.system_generated/logs/transcript.jsonl',
      '{"type":"USER_INPUT","content":"secret"}\n',
    );
    write(
      '.gemini/antigravity-cli/brain/$keptId/.system_generated/logs/transcript.jsonl',
      '{"type":"USER_INPUT","content":"keep"}\n',
    );
    // Excluded only via existing slim history copy.
    write(
      '$backupRoot/test/agy/history.jsonl.gz',
      '{"display":"old work","workspace":"/home/u/Documents/blocked","conversationId":"$backupOnlyId"}\n',
      compressed: true,
    );
    write(
      '$backupRoot/test/agy/brain/$backupOnlyId/.system_generated/logs/transcript.jsonl.gz',
      '{"type":"USER_INPUT","content":"old secret"}\n',
      compressed: true,
    );
    // Structured top-level workspace field in transcript.
    write(
      '.gemini/antigravity-cli/brain/$metaId/.system_generated/logs/transcript.jsonl',
      '{"type":"SYSTEM_MESSAGE","workspace":"/home/u/Documents/blocked","content":"meta"}\n',
    );
    // Mentioning "workspace" inside message text is never treated as metadata.
    write(
      '.gemini/antigravity-cli/brain/$textOnlyId/.system_generated/logs/transcript.jsonl',
      '{"type":"USER_INPUT","content":"{\\"workspace\\":\\"/home/u/Documents/blocked\\"}"}\n',
    );

    final settings = ConversationSettings.parse('exclude = ["blocked"]\n');
    final left = findLeftOut(
      local,
      settings.exclude,
      '${root.path}/$backupRoot/test',
    );
    expect(left.agyIds, containsAll([blockedId, backupOnlyId, metaId]));
    expect(left.agyIds, isNot(contains(keptId)));
    expect(left.agyIds, isNot(contains(textOnlyId)));
    expect(
      left.paths,
      containsAll([
        'agy/brain/$blockedId/.system_generated/logs/transcript.jsonl.gz',
        'agy/brain/$backupOnlyId/.system_generated/logs/transcript.jsonl.gz',
        'agy/brain/$metaId/.system_generated/logs/transcript.jsonl.gz',
      ]),
    );
    expect(
      left.paths,
      isNot(
        contains(
          'agy/brain/$keptId/.system_generated/logs/transcript.jsonl.gz',
        ),
      ),
    );
    expect(
      left.paths,
      isNot(
        contains(
          'agy/brain/$textOnlyId/.system_generated/logs/transcript.jsonl.gz',
        ),
      ),
    );

    final report = await pack(local, settings);
    expect(report['history_lines_left_out'], 2);
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$blockedId/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isFalse,
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$metaId/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isFalse,
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$keptId/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isTrue,
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$textOnlyId/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isTrue,
    );

    final verified = await verifyHistory(local, settings, 'agy');
    expect(verified['ok'], isTrue);
    expect(verified['excluded_files'], 2);
    expect(verified['session_files'], 2);
  });

  test('later blocked workspace record in agy transcript excludes it', () async {
    const id = '11111111-1111-1111-1111-111111111111';
    write(
      '.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript.jsonl',
      '{"type":"SYSTEM_MESSAGE","workspace":"/home/u/allowed"}\n'
          '{"type":"SYSTEM_MESSAGE","workspace":"/home/u/Documents/blocked"}\n',
    );
    final path =
        '${root.path}/.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript.jsonl';
    expect(agyWorkspaces(path), {'/home/u/allowed', '/home/u/Documents/blocked'});
    final settings = ConversationSettings.parse('exclude = ["blocked"]\n');
    final report = await pack(local, settings);
    expect(
      report['excluded_paths'],
      contains('agy/brain/$id/.system_generated/logs/transcript.jsonl.gz'),
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$id/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isFalse,
    );
  });

  test('agy exclusion from slim history persists across subsequent packs', () async {
    const id = '22222222-2222-2222-2222-222222222222';
    write(
      '.gemini/antigravity-cli/history.jsonl',
      '{"display":"own","workspace":"/home/u/own","conversationId":"own-id"}\n',
    );
    write(
      '$backupRoot/test/agy/history.jsonl.gz',
      '{"display":"old work","workspace":"/home/u/Documents/blocked","conversationId":"$id"}\n',
      compressed: true,
    );
    write(
      '.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript.jsonl',
      '{"type":"USER_INPUT","content":"secret"}\n',
    );
    final settings = ConversationSettings.parse('exclude = ["blocked"]\n');
    final first = await pack(local, settings);
    expect(
      first['excluded_paths'],
      contains('agy/brain/$id/.system_generated/logs/transcript.jsonl.gz'),
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$id/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isFalse,
    );
    // Second pack: slim history no longer contains $id, but the local cache does.
    final second = await pack(local, settings);
    expect(
      second['excluded_paths'],
      contains('agy/brain/$id/.system_generated/logs/transcript.jsonl.gz'),
    );
    expect(
      File(
        '${root.path}/$backupRoot/test/agy/brain/$id/.system_generated/logs/transcript.jsonl.gz',
      ).existsSync(),
      isFalse,
    );
    // The exclusion cache must live outside the rsync-synced backup folder.
    final folder = '${root.path}/$backupRoot/test';
    expect(File('$folder/.excluded-agy.json').existsSync(), isFalse);
    final cachePath = agyExcludedCachePath(local, folder);
    expect(cachePath.startsWith('$folder/'), isFalse);
    expect(File(cachePath).existsSync(), isTrue);
  });

  test('corrupt exclusion cache fails closed instead of dropping exclusions', () async {
    const id = '33333333-3333-3333-3333-333333333333';
    write(
      '.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript.jsonl',
      '{"type":"USER_INPUT","content":"secret"}\n',
    );
    final folder = '${root.path}/$backupRoot/test';
    final cachePath = agyExcludedCachePath(local, folder);
    final settings = ConversationSettings.parse('exclude = ["blocked"]\n');

    for (final corrupt in ['{broken', '[]', '{"$id": "not-a-list"}', '{"$id": [123]}']) {
      File(cachePath)
        ..parent.createSync(recursive: true)
        ..writeAsStringSync(corrupt);
      expect(
        () => findLeftOut(local, settings.exclude, folder),
        throwsA(isA<ConversationsError>()),
      );
      await expectLater(
        pack(local, settings),
        throwsA(isA<ConversationsError>()),
      );
      await expectLater(
        updateAgyWorkspaces(cachePath, {id: {'/home/u/blocked'}}),
        throwsA(isA<ConversationsError>()),
      );
      expect(
        File('$folder/agy/brain/$id/.system_generated/logs/transcript.jsonl.gz')
            .existsSync(),
        isFalse,
      );
    }
  });

  test('concurrent exclusion cache updates merge without losing entries', () async {
    final folder = '${root.path}/$backupRoot/test';
    final cachePath = agyExcludedCachePath(local, folder);
    await Future.wait([
      for (var i = 0; i < 8; i++)
        updateAgyWorkspaces(cachePath, {
          'id-$i': {'/home/u/Documents/blocked-$i'},
        }),
    ]);
    final decoded = jsonDecode(File(cachePath).readAsStringSync()) as Map;
    for (var i = 0; i < 8; i++) {
      expect(decoded['id-$i'], ['/home/u/Documents/blocked-$i']);
    }
  });

  test('concurrent packs use unique temp files and produce valid output', () async {
    write(
      '.claude/projects/demo/session.jsonl',
      '{"text":"hello"}\n{"text":"world"}\n',
    );
    final settings = ConversationSettings();
    final reports = await Future.wait([
      pack(local, settings),
      pack(local, settings),
    ]);
    for (final report in reports) {
      expect(report['failed'], isEmpty);
    }
    final copy = File(
      '${root.path}/$backupRoot/test/claude/projects/demo/session.jsonl.gz',
    );
    expect(copy.existsSync(), isTrue);
    expect(
      utf8.decode(gzip.decode(copy.readAsBytesSync())),
      '{"text":"hello"}\n{"text":"world"}\n',
    );
  });

  test('long filenames pack cleanly without hitting the 255-byte temp name limit', () async {
    final longName = '${'a' * 238}.jsonl';
    write('.claude/projects/demo/$longName', '{"text":"long"}\n');
    final report = await pack(local, ConversationSettings());
    expect(report['failed'], isEmpty);
    final copy = File(
      '${root.path}/$backupRoot/test/claude/projects/demo/$longName.gz',
    );
    expect(copy.existsSync(), isTrue);
    expect(utf8.decode(gzip.decode(copy.readAsBytesSync())), '{"text":"long"}\n');
  }, skip: Platform.isWindows);

  test('backslash paths normalize only on Windows and stay literal on POSIX', () async {
    const rel = r'id123\.system_generated\logs\transcript.jsonl';
    expect(includedHistoryFile('agy/brain', rel, isWindows: true), isTrue);
    expect(includedHistoryFile('agy/brain', rel, isWindows: false), isFalse);
    expect(
      includedHistoryFile(
        'agy/brain',
        r'id123\scratch\notes.txt',
        isWindows: true,
      ),
      isFalse,
    );
    expect(
      includedHistoryFile(
        'agy/brain',
        r'..\.system_generated\logs\transcript.jsonl',
        isWindows: true,
      ),
      isFalse,
    );
    final left = LeftOut(['blocked'])..paths.add('claude/projects/blocked/');
    expect(
      left.leavesOut(
        r'claude\projects\blocked\session.jsonl.gz',
        isWindows: true,
      ),
      isTrue,
    );
    expect(
      left.leavesOut(
        r'claude\projects\blocked\session.jsonl.gz',
        isWindows: false,
      ),
      isFalse,
    );
    if (!Platform.isWindows) {
      write('.claude/projects/demo/a/b.jsonl', '{"kind":"slash"}\n');
      write(r'.claude/projects/demo/a\b.jsonl', '{"kind":"backslash"}\n');
      write(r'.claude/projects/demo/..\escape.jsonl', '{"kind":"literal"}\n');
      final report = await pack(local, ConversationSettings());
      expect(report['failed'], isEmpty);
      final folder = '${root.path}/$backupRoot/test';
      final slashCopy = File('$folder/claude/projects/demo/a/b.jsonl.gz');
      final backslashCopy = File(
        '$folder/claude/projects/demo/${r'a\b.jsonl.gz'}',
      );
      final literalCopy = File(
        '$folder/claude/projects/demo/${r'..\escape.jsonl.gz'}',
      );
      expect(utf8.decode(gzip.decode(slashCopy.readAsBytesSync())), '{"kind":"slash"}\n');
      expect(
        utf8.decode(gzip.decode(backslashCopy.readAsBytesSync())),
        '{"kind":"backslash"}\n',
      );
      expect(
        utf8.decode(gzip.decode(literalCopy.readAsBytesSync())),
        '{"kind":"literal"}\n',
      );
      expect(
        File('$folder/claude/projects/escape.jsonl.gz').existsSync(),
        isFalse,
      );
    }
  });
}
