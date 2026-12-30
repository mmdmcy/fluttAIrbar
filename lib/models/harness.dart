enum HarnessUpdateSource { npm, githubRelease, officialChannel }

class HarnessConfigSpec {
  const HarnessConfigSpec({
    required this.label,
    required this.pathTemplate,
    this.sensitive = false,
  });

  final String label;
  final String pathTemplate;
  final bool sensitive;
}

/// An official release channel that answers its latest version as plain text
/// over HTTPS, such as the channel Claude Code's native installer follows.
///
/// [urlTemplate] contains `{channel}`. The channel name is read from one JSON
/// key in the harness's own settings file and must be one of [channels]; any
/// other value falls back to the first entry, so a settings file can never
/// put arbitrary text into the request URL.
class HarnessReleaseChannel {
  const HarnessReleaseChannel({
    required this.urlTemplate,
    required this.channels,
    this.settingsPathTemplate,
    this.settingsKey,
  });

  final String urlTemplate;
  final List<String> channels;
  final String? settingsPathTemplate;
  final String? settingsKey;
}

class HarnessDefinition {
  const HarnessDefinition({
    required this.id,
    required this.displayName,
    required this.executable,
    required this.versionArgs,
    required this.updateArgs,
    required this.updateSource,
    required this.configs,
    this.npmPackage,
    this.npmPackages = const [],
    this.releaseRepository,
    this.releaseChannel,
    this.checkArgs,
    this.description,
    this.supportsUpdate = true,
    this.updatePackageInPlace = false,
    this.updateWithNpmGlobal = false,
    this.npmMinReleaseAgeExempt = false,
    this.daemonVersionArgs,
    this.statusOutput = false,
  });

  final String id;
  final String displayName;
  final String executable;
  final List<String> versionArgs;
  final List<String> updateArgs;
  final HarnessUpdateSource updateSource;
  final List<HarnessConfigSpec> configs;
  final String? npmPackage;
  final List<String> npmPackages;
  final String? releaseRepository;

  /// Release lookup for an official channel without a `--check` command.
  final HarnessReleaseChannel? releaseChannel;
  final List<String>? checkArgs;
  final String? description;
  final bool supportsUpdate;
  final bool updatePackageInPlace;
  final bool updateWithNpmGlobal;
  final bool npmMinReleaseAgeExempt;

  /// Arguments that ask a self-updating background companion (such as Codex's
  /// app-server daemon) for its version. The reply is JSON with the daemon
  /// version in `managedCodexVersion` or `appServerVersion`.
  final List<String>? daemonVersionArgs;

  /// The version command returns a health line rather than a version alone.
  final bool statusOutput;

  List<String> get packageCandidates => [
    if (npmPackage != null && npmPackage!.isNotEmpty) npmPackage!,
    ...npmPackages,
  ];
}

class HarnessConfigFile {
  const HarnessConfigFile({
    required this.label,
    required this.path,
    required this.sensitive,
    required this.exists,
    this.summary,
  });

  final String label;
  final String path;
  final bool sensitive;
  final bool exists;
  final String? summary;
}

class HarnessRelease {
  const HarnessRelease({
    required this.latestVersion,
    required this.source,
    this.publishedAt,
    this.eligibleVersion,
    this.eligiblePublishedAt,
  });

  final String latestVersion;
  final HarnessUpdateSource source;
  final DateTime? publishedAt;

  /// The newest stable release (no prerelease tag, not newer than
  /// [latestVersion]) that was published at least the minimum release age
  /// ago. A project that publishes several times a week rarely has a
  /// [latestVersion] that old, so this is what an age-gated update installs.
  /// Null when no release is old enough or the source gives no dates.
  final String? eligibleVersion;
  final DateTime? eligiblePublishedAt;

  /// Picks [eligibleVersion] from a registry's version → publish time map,
  /// such as npm's `time` field. Keys that are not versions (npm's `created`
  /// and `modified`) and prereleases are ignored.
  static ({String version, DateTime publishedAt})? newestEligible(
    Map<String, DateTime> times, {
    required String latestVersion,
    required DateTime now,
    Duration minimumAge = const Duration(days: 14),
  }) {
    final cutoff = now.toUtc().subtract(minimumAge);
    ({String version, DateTime publishedAt})? best;
    for (final entry in times.entries) {
      final version = entry.key;
      if (!RegExp(r'^v?[0-9]+\.[0-9]+\.[0-9]+$').hasMatch(version)) continue;
      if (compareVersions(version, latestVersion) > 0) continue;
      if (entry.value.toUtc().isAfter(cutoff)) continue;
      if (best == null || compareVersions(version, best.version) > 0) {
        best = (version: version, publishedAt: entry.value);
      }
    }
    return best;
  }

  bool isNewerThan(String currentVersion) =>
      compareVersions(latestVersion, currentVersion) > 0;

  bool ageGateSatisfied({
    DateTime? now,
    Duration minimumAge = const Duration(days: 14),
  }) {
    final published = publishedAt?.toUtc();
    if (published == null) return false;
    final reference = (now ?? DateTime.now()).toUtc();
    return !published.isAfter(reference.subtract(minimumAge));
  }

  String get ageLabel => ageLabelAt();

  String ageLabelAt({DateTime? now}) {
    final published = publishedAt;
    if (published == null) return 'release age unavailable';
    final elapsed = (now ?? DateTime.now()).toUtc().difference(
      published.toUtc(),
    );
    if (elapsed.isNegative) return 'release is dated in the future';
    final days = elapsed.inDays;
    if (days == 0) return 'released today';
    if (days == 1) return 'released 1 day ago';
    return 'released $days days ago';
  }
}

class HarnessStatus {
  const HarnessStatus({
    required this.definition,
    required this.configs,
    this.executablePath,
    this.additionalExecutablePaths = const [],
    this.currentVersion,
    this.daemonVersion,
    this.release,
    this.checkError,
    this.health,
    this.installSource,
    this.additionalExecutableVersions = const {},
    this.otherCopies = const [],
    this.checkedAt,
  });

  final HarnessDefinition definition;
  final List<HarnessConfigFile> configs;
  final String? executablePath;
  final List<String> additionalExecutablePaths;
  final String? currentVersion;
  final String? daemonVersion;
  final HarnessRelease? release;
  final String? checkError;
  final String? health;

  /// How this particular installation updates, when it differs from the
  /// definition. Claude Code's native install follows its official channel,
  /// while an npm install of the same CLI is updated through npm.
  final HarnessUpdateSource? installSource;

  /// The version each of [additionalExecutablePaths] reported at discovery.
  final Map<String, String> additionalExecutableVersions;

  /// Another installation of the same CLI in npm's configured global prefix
  /// that is not the one PATH runs: a self-updater that installs through npm
  /// writes there while the binary that runs lives elsewhere. Reported only.
  final List<HarnessCopy> otherCopies;

  /// Reference time used when discovery evaluated release-age eligibility.
  final DateTime? checkedAt;

  HarnessUpdateSource get updateSource =>
      installSource ?? definition.updateSource;

  bool get requiresReleaseAge =>
      updateSource == HarnessUpdateSource.npm ||
      updateSource == HarnessUpdateSource.githubRelease;

  bool get installed => executablePath != null;

  bool get updateAvailable =>
      installed &&
      currentVersion != null &&
      release != null &&
      release!.isNewerThan(currentVersion!);

  /// True when a release that has passed the release-age gate is newer than
  /// the installed version.
  bool get eligibleUpdateAvailable {
    final eligible = release?.eligibleVersion;
    return installed &&
        currentVersion != null &&
        eligible != null &&
        compareVersions(eligible, currentVersion!) > 0;
  }

  /// The version an update installs: for an age-gated source the newest
  /// eligible release, else the latest release only when [allowEarlyRelease]
  /// (the GUI offers an early update only when no eligible one exists);
  /// otherwise the latest release. Null when nothing is to be installed.
  String? updateTargetVersion({bool allowEarlyRelease = false}) {
    if (!updateAvailable) return null;
    if (!requiresReleaseAge) return release!.latestVersion;
    if (eligibleUpdateAvailable) return release!.eligibleVersion;
    return allowEarlyRelease ? release!.latestVersion : null;
  }

  bool get updateCandidate =>
      definition.supportsUpdate &&
      checkError == null &&
      updateAvailable &&
      (!requiresReleaseAge || release!.publishedAt != null);

  /// True when the self-updating background daemon runs a newer version than
  /// the installed CLI.
  bool get daemonAhead =>
      installed &&
      currentVersion != null &&
      daemonVersion != null &&
      compareVersions(daemonVersion!, currentVersion!) > 0;

  /// True when the daemon is ahead and this harness can be synced to it.
  bool get daemonSyncCandidate =>
      daemonAhead &&
      definition.supportsUpdate &&
      definition.updateWithNpmGlobal &&
      definition.npmPackage != null &&
      definition.daemonVersionArgs != null;

  /// True when this harness can either be updated or synced to its daemon.
  bool get hasUpdateAction => updateCandidate || daemonSyncCandidate;

  /// True when the update on offer respects the release-age gate: a release
  /// newer than the installed one is old enough, or the latest release is.
  bool ageGateSatisfied({DateTime? now}) {
    if (!requiresReleaseAge) return true;
    if (eligibleUpdateAvailable) return true;
    return release?.ageGateSatisfied(now: now ?? checkedAt) ?? false;
  }
}

class HarnessCopy {
  const HarnessCopy({required this.path, this.version});

  final String path;
  final String? version;
}

enum HarnessUpdateOutcome { updated, skipped, upToDate, failed }

enum HarnessUpdatePhase {
  idle,
  queued,
  updating,
  updated,
  upToDate,
  skipped,
  failed,
}

class HarnessUpdateResult {
  const HarnessUpdateResult({
    required this.status,
    required this.outcome,
    required this.message,
    this.exitCode,
  });

  final HarnessStatus status;
  final HarnessUpdateOutcome outcome;
  final String message;
  final int? exitCode;
}

class HarnessUpdateReport {
  const HarnessUpdateReport(this.results);

  final List<HarnessUpdateResult> results;

  int get updatedCount => results
      .where((result) => result.outcome == HarnessUpdateOutcome.updated)
      .length;

  int get skippedCount => results
      .where((result) => result.outcome == HarnessUpdateOutcome.skipped)
      .length;

  int get upToDateCount => results
      .where((result) => result.outcome == HarnessUpdateOutcome.upToDate)
      .length;

  int get failedCount => results
      .where((result) => result.outcome == HarnessUpdateOutcome.failed)
      .length;
}

int compareVersions(String left, String right) {
  final leftVersion = _Version.parse(left);
  final rightVersion = _Version.parse(right);
  if (leftVersion == null || rightVersion == null) {
    return left.compareTo(right);
  }

  for (var index = 0; index < 3; index++) {
    final comparison = leftVersion.core[index].compareTo(
      rightVersion.core[index],
    );
    if (comparison != 0) return comparison;
  }

  if (leftVersion.prerelease == null && rightVersion.prerelease == null) {
    return 0;
  }
  if (leftVersion.prerelease == null) return 1;
  if (rightVersion.prerelease == null) return -1;

  final leftParts = leftVersion.prerelease!.split('.');
  final rightParts = rightVersion.prerelease!.split('.');
  final length = leftParts.length < rightParts.length
      ? leftParts.length
      : rightParts.length;
  for (var index = 0; index < length; index++) {
    final leftPart = leftParts[index];
    final rightPart = rightParts[index];
    final leftNumber = int.tryParse(leftPart);
    final rightNumber = int.tryParse(rightPart);
    final comparison = leftNumber != null && rightNumber != null
        ? leftNumber.compareTo(rightNumber)
        : leftNumber != null
        ? -1
        : rightNumber != null
        ? 1
        : leftPart.compareTo(rightPart);
    if (comparison != 0) return comparison;
  }
  return leftParts.length.compareTo(rightParts.length);
}

class _Version {
  const _Version(this.core, this.prerelease);

  final List<int> core;
  final String? prerelease;

  static _Version? parse(String value) {
    final match = RegExp(
      r'^\s*[v=]?([0-9]+)(?:\.([0-9]+))?(?:\.([0-9]+))?(?:-([0-9A-Za-z.-]+))?',
    ).firstMatch(value);
    if (match == null) return null;
    return _Version([
      int.parse(match.group(1)!),
      int.tryParse(match.group(2) ?? '') ?? 0,
      int.tryParse(match.group(3) ?? '') ?? 0,
    ], match.group(4));
  }
}
