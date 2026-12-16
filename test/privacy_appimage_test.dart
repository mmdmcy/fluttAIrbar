import 'dart:convert';
import 'dart:io';
import 'package:flutter_test/flutter_test.dart';
import 'package:fluttairbar/cli/privacy_command.dart';
import 'package:fluttairbar/cli/privacy_changes.dart';

void main() {
  test(
    'desktop evidence requires a single executable target and hides paths',
    () {
      final dir = Directory.systemTemp.createTempSync('private home ');
      addTearDown(() => dir.deleteSync(recursive: true));
      final env = {'HOME': dir.path, 'XDG_DATA_HOME': dir.path};
      final launcher = File('${dir.path}/applications/zcode.desktop')
        ..createSync(recursive: true);
      final app = File('${dir.path}/ZCode-4.2.0-linux-x64.AppImage')
        ..writeAsStringSync('not run');
      final exec = 'Exec="${app.path}" %U';
      launcher.writeAsStringSync(exec);
      expect(zcodeDesktopVersion(env), 'unknown');
      Process.runSync('chmod', ['700', app.path]);
      final snapshot = localPrivacy(env);
      expect((snapshot['commands'] as Map)['zcode'], false);
      expect((snapshot['desktopVersions'] as Map)['zcode'], '4.2.0');
      expect(jsonEncode(snapshot), isNot(contains(dir.path)));
      launcher.writeAsStringSync('$exec\nExec=/other');
      expect(zcodeDesktopVersion(env), 'unknown');
      launcher.writeAsStringSync(exec);
      app.deleteSync();
      expect(zcodeDesktopVersion(env), 'unknown');
      Link(app.path).createSync('/bin/sh');
      expect(zcodeDesktopVersion(env), 'unknown');
    },
    skip: !Platform.isLinux,
  );
  test('old snapshots have no desktop field', () {
    final before = {
      'schema': 'fluttairbar.privacy.v1',
      'observedAt': '2026-01-01',
    };
    final after = {
      ...before,
      'desktopVersions': {'zcode': '4.2.0'},
    };
    expect(
      privacyChanges(before, after)['desktopVersions.zcode'],
      'new observation',
    );
    expect(privacyChanges(after, after), isEmpty);
  });
}
