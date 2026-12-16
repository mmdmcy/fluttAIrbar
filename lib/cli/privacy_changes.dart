import 'dart:convert';
import 'dart:io';

// A baseline may be supplied by another machine. Only emit names from
// the current, locally validated probe. Never echo prior values.
Map<String, String> privacyChanges(Map before, Map current) {
  if (before['schema'] != 'fluttairbar.privacy.v1' ||
      before['observedAt'] is! String ||
      DateTime.tryParse(before['observedAt']) == null ||
      before.containsKey('apps') != current.containsKey('apps')) {
    throw const FormatException();
  }
  final changes = <String, String>{};
  for (final section in [
    'commands',
    'desktopVersions',
    'desktopSettings',
    'environment',
    'codex',
    'settings',
    'apps',
  ]) {
    final fields = current[section] as Map?;
    if (fields == null) continue;
    final old =
        (section == 'desktopVersions' || section == 'desktopSettings') &&
            !before.containsKey(section)
        ? const {}
        : before[section] as Map;
    if (old.keys.any((key) => !fields.containsKey(key))) {
      changes[section] = 'prior fields no longer observed';
    }
    for (final key in fields.keys) {
      final label = '$section.$key';
      final value = fields[key];
      if (!old.containsKey(key)) {
        changes[label] = 'new observation';
      } else if (section != 'apps') {
        if (value != old[key]) changes[label] = 'changed';
      } else {
        final prior = old[key] as Map;
        final running = value['processes'] > 0;
        final wasRunning = prior['processes'] > 0;
        if (wasRunning != running) {
          changes[label] = running ? 'now running' : 'no longer observed';
        } else if (running && prior['fileVersion'] != value['fileVersion']) {
          changes['$label.fileVersion'] =
              [prior['fileVersion'], value['fileVersion']].contains('unknown')
              ? 'version visibility changed'
              : 'version changed';
        }
        if (prior['nonLoopbackListeners'] != value['nonLoopbackListeners']) {
          changes['$label.listeners'] = 'count or visibility changed';
        }
      }
    }
  }
  return changes;
}

Map readPrivacyBaseline(String path) {
  final file = File(path);
  if (!path.endsWith('.json') ||
      FileSystemEntity.typeSync(path, followLinks: false) !=
          FileSystemEntityType.file ||
      file.lengthSync() > 262144) {
    throw const FormatException();
  }
  return jsonDecode(file.readAsStringSync()) as Map;
}
