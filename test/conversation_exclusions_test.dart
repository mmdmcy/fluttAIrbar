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
}
