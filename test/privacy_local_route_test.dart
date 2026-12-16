import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/privacy_command.dart';

void main() {
  test('only root settings and allowlisted choices are reported', () {
    final v = codexSignals('''model_provider="openai"
sandbox_mode="workspace-write"
approval_policy="never"
[profiles.demo]
sandbox_mode="read-only"''');
    expect(v['model_provider'], 'openai');
    expect(v['sandbox_mode'], 'workspace-write');
    expect(v['approval_policy'], 'never');
    final hidden = codexSignals('model_provider="private.example"');
    expect(hidden['model_provider'], 'other');
    expect(hidden['approval_policy'], 'unset');
    expect(hidden.toString(), isNot(contains('private.example')));
  });
}
