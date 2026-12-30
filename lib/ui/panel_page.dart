import 'package:flutter/material.dart';

import '../models/usage_snapshot.dart';
import '../providers/codex_capability_store.dart';
import '../providers/codex_shortcut_store.dart';
import '../providers/harness_store.dart';
import '../providers/theme_store.dart';
import '../providers/usage_store.dart';
import 'codex_capability_panel.dart';
import 'harness_panel.dart';
import 'usage_settings_panel.dart';
import 'widgets/usage_meter.dart';

enum _PanelView { usage, harnesses, capabilities, settings }

class PanelPage extends StatefulWidget {
  const PanelPage({
    super.key,
    required this.store,
    required this.themeStore,
    required this.harnessStore,
    required this.codexCapabilityStore,
    required this.codexShortcutStore,
  });

  final UsageStore store;
  final ThemeStore themeStore;
  final HarnessStore harnessStore;
  final CodexCapabilityStore codexCapabilityStore;
  final CodexShortcutStore codexShortcutStore;

  @override
  State<PanelPage> createState() => _PanelPageState();
}

class _PanelPageState extends State<PanelPage> {
  _PanelView _view = _PanelView.usage;

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: Listenable.merge([
        widget.store,
        widget.themeStore,
        widget.harnessStore,
        widget.codexCapabilityStore,
        widget.codexShortcutStore,
      ]),
      builder: (context, _) {
        final snap = widget.store.snapshot;
        final theme = Theme.of(context);
        final showingHarnesses = _view == _PanelView.harnesses;
        final showingCapabilities = _view == _PanelView.capabilities;
        final showingSettings = _view == _PanelView.settings;
        final refreshing = showingHarnesses
            ? widget.harnessStore.loading
            : showingCapabilities
            ? widget.codexCapabilityStore.loading
            : showingSettings
            ? false
            : widget.store.loading;
        final refreshDisabled = showingHarnesses
            ? widget.harnessStore.loading || widget.harnessStore.updating
            : showingCapabilities
            ? widget.codexCapabilityStore.busy
            : showingSettings
            ? true
            : widget.store.loading || widget.store.redeeming;
        final refreshedAt = showingHarnesses
            ? widget.harnessStore.checkedAt
            : showingCapabilities
            ? widget.codexCapabilityStore.checkedAt
            : showingSettings
            ? null
            : snap.refreshedAt;
        final statusMessage = showingHarnesses
            ? widget.harnessStore.statusMessage
            : showingCapabilities
            ? widget.codexCapabilityStore.statusMessage
            : showingSettings
            ? null
            : widget.store.statusMessage;
        return Scaffold(
          backgroundColor: theme.colorScheme.surface,
          body: Padding(
            padding: const EdgeInsets.fromLTRB(16, 10, 12, 12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                _Header(
                  refreshing: refreshing,
                  refreshDisabled: refreshDisabled,
                  refreshedAt: refreshedAt,
                  isDark: widget.themeStore.isDark,
                  view: _view,
                  showRefresh: !showingSettings,
                  onRefresh: showingHarnesses
                      ? widget.harnessStore.refresh
                      : showingCapabilities
                      ? widget.codexCapabilityStore.refresh
                      : showingSettings
                      ? () {}
                      : widget.store.refresh,
                  onToggleTheme: widget.themeStore.toggle,
                  onViewChanged: _setView,
                ),
                if (statusMessage != null) ...[
                  const SizedBox(height: 6),
                  Text(
                    statusMessage,
                    style: theme.textTheme.labelSmall?.copyWith(
                      color: theme.colorScheme.primary,
                    ),
                  ),
                ],
                const SizedBox(height: 8),
                if (showingHarnesses)
                  Expanded(child: HarnessPanel(store: widget.harnessStore))
                else if (showingCapabilities)
                  Expanded(
                    child: CodexCapabilityPanel(
                      store: widget.codexCapabilityStore,
                    ),
                  )
                else if (showingSettings)
                  Expanded(
                    child: UsageSettingsPanel(
                      store: widget.store,
                      codexShortcutStore: widget.codexShortcutStore,
                    ),
                  )
                else ...[
                  Expanded(
                    child: SingleChildScrollView(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          _CodexBlock(
                            usage: snap.codex,
                            loading: widget.store.loading,
                            redeeming: widget.store.redeeming,
                            onRetryResets: () => widget.store.refresh(force: true),
                            onRedeem: (credit) =>
                                _confirmRedeem(context, credit),
                          ),
                          if (widget.store.claudeEnabled) ...[
                            const SizedBox(height: 10),
                            _ClaudeBlock(
                              usage: snap.claude,
                              loading: widget.store.loading,
                            ),
                          ],
                          if (widget.store.cursorEnabled) ...[
                            const SizedBox(height: 10),
                            _CursorBlock(
                              usage: snap.cursor,
                              loading: widget.store.loading,
                            ),
                          ],
                        ],
                      ),
                    ),
                  ),
                  const SizedBox(height: 6),
                  Text(
                    'Local auth only · resets need double confirm',
                    style: theme.textTheme.labelSmall?.copyWith(
                      color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
                    ),
                  ),
                ],
              ],
            ),
          ),
        );
      },
    );
  }

  void _setView(_PanelView view) {
    if (_view == view) return;
    setState(() => _view = view);
  }

  Future<void> _confirmRedeem(BuildContext context, ResetCredit credit) async {
    final theme = Theme.of(context);
    final expiry = credit.expiresAt == null
        ? 'unknown expiry'
        : '${credit.expiresAt!.year}-'
              '${credit.expiresAt!.month.toString().padLeft(2, '0')}-'
              '${credit.expiresAt!.day.toString().padLeft(2, '0')}';

    final first = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        scrollable: true,
        title: const Text('Use a reset?'),
        content: Text(
          'This spends one banked Codex reset '
          '(${credit.title ?? 'Full reset'}, expires $expiry).\n\n'
          'Your usage window will reset immediately. This cannot be undone.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('Cancel'),
          ),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('Continue'),
          ),
        ],
      ),
    );
    if (first != true || !context.mounted) return;

    final second = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        scrollable: true,
        title: Text(
          'Confirm redeem',
          style: TextStyle(color: theme.colorScheme.error),
        ),
        content: const Text(
          'Really redeem this reset credit now?\n\n'
          'Tap Redeem only if you mean it.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: theme.colorScheme.error,
            ),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('Redeem'),
          ),
        ],
      ),
    );
    if (second != true || !context.mounted) return;

    final result = await widget.store.redeemResetCredit(credit.id);
    if (!context.mounted) return;
    final messenger = ScaffoldMessenger.of(context);
    final message = result.ok
        ? 'Reset redeemed · usage refreshed'
        : result.code == 'uncertain'
        ? 'Redeem status uncertain · refresh and check resets before retrying'
        : 'Redeem failed: ${result.code}';
    messenger.showSnackBar(SnackBar(content: Text(message)));
  }
}

String _viewLabel(_PanelView view) {
  return switch (view) {
    _PanelView.usage => 'Usage',
    _PanelView.harnesses => 'Harnesses',
    _PanelView.capabilities => 'Capabilities',
    _PanelView.settings => 'Settings',
  };
}

IconData _viewIcon(_PanelView view) {
  return switch (view) {
    _PanelView.usage => Icons.data_usage_outlined,
    _PanelView.harnesses => Icons.developer_mode_outlined,
    _PanelView.capabilities => Icons.extension_outlined,
    _PanelView.settings => Icons.settings_outlined,
  };
}

class _Header extends StatelessWidget {
  const _Header({
    required this.refreshing,
    required this.refreshDisabled,
    required this.refreshedAt,
    required this.isDark,
    required this.view,
    required this.showRefresh,
    required this.onRefresh,
    required this.onToggleTheme,
    required this.onViewChanged,
  });

  final bool refreshing;
  final bool refreshDisabled;
  final DateTime? refreshedAt;
  final bool isDark;
  final _PanelView view;
  final bool showRefresh;
  final VoidCallback onRefresh;
  final VoidCallback onToggleTheme;
  final ValueChanged<_PanelView> onViewChanged;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    String updated = '';
    if (refreshedAt != null) {
      final t = refreshedAt!;
      updated =
          '${t.hour.toString().padLeft(2, '0')}:${t.minute.toString().padLeft(2, '0')}';
    }
    return Row(
      children: [
        Expanded(
          child: Row(
            children: [
              Flexible(
                child: Text(
                  'fluttAIrbar',
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.titleMedium?.copyWith(
                    fontWeight: FontWeight.w700,
                    letterSpacing: -0.3,
                  ),
                ),
              ),
              if (updated.isNotEmpty) ...[
                const SizedBox(width: 8),
                Text(
                  updated,
                  style: theme.textTheme.labelSmall?.copyWith(
                    color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
                  ),
                ),
              ],
            ],
          ),
        ),
        PopupMenuButton<_PanelView>(
          tooltip: 'Switch view',
          onSelected: onViewChanged,
          itemBuilder: (context) => [
            for (final option in _PanelView.values)
              PopupMenuItem<_PanelView>(
                value: option,
                child: Row(
                  children: [
                    Icon(_viewIcon(option), size: 18),
                    const SizedBox(width: 8),
                    Text(_viewLabel(option)),
                    if (option == view) ...[
                      const Spacer(),
                      const Icon(Icons.check, size: 17),
                    ],
                  ],
                ),
              ),
          ],
          child: DecoratedBox(
            decoration: BoxDecoration(
              color: theme.colorScheme.secondaryContainer,
              borderRadius: BorderRadius.circular(20),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Icon(_viewIcon(view), size: 17),
                  const SizedBox(width: 6),
                  Text(_viewLabel(view)),
                  const SizedBox(width: 2),
                  const Icon(Icons.expand_more, size: 16),
                ],
              ),
            ),
          ),
        ),
        IconButton(
          visualDensity: VisualDensity.compact,
          tooltip: isDark ? 'Light mode' : 'Dark mode',
          onPressed: onToggleTheme,
          icon: Icon(
            isDark ? Icons.light_mode_outlined : Icons.dark_mode_outlined,
            size: 20,
          ),
        ),
        if (showRefresh)
          IconButton(
            visualDensity: VisualDensity.compact,
            tooltip: view == _PanelView.harnesses
                ? 'Refresh harness checks'
                : view == _PanelView.capabilities
                ? 'Scan Codex capabilities'
                : 'Refresh usage',
            onPressed: refreshDisabled ? null : onRefresh,
            icon: refreshing
                ? const SizedBox(
                    width: 16,
                    height: 16,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : const Icon(Icons.refresh, size: 20),
          ),
      ],
    );
  }
}

class _CodexBlock extends StatelessWidget {
  const _CodexBlock({
    required this.usage,
    required this.loading,
    required this.redeeming,
    required this.onRetryResets,
    required this.onRedeem,
  });

  final CodexUsage? usage;
  final bool loading;
  final bool redeeming;
  final VoidCallback onRetryResets;
  final ValueChanged<ResetCredit> onRedeem;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          'Codex',
          style: theme.textTheme.titleSmall?.copyWith(
            fontWeight: FontWeight.w700,
          ),
        ),
        if (usage == null)
          Text(
            loading ? 'Loading…' : 'Press Refresh to load',
            style: theme.textTheme.bodySmall,
          )
        else if (usage!.hasError)
          _ErrorLine(message: usage!.error!)
        else ...[
          Text(
            '${usage!.planType ?? '?'} · ${usage!.email}',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: theme.textTheme.labelSmall?.copyWith(
              color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
            ),
          ),
          // Show only windows that exist (weekly-only plans skip 5h).
          if (usage!.primary != null)
            UsageMeter(
              provider: 'Codex',
              label: usage!.primary!.label ?? '5h',
              window: usage!.primary,
              compact: true,
            ),
          if (usage!.secondary != null)
            UsageMeter(
              provider: 'Codex',
              label: usage!.secondary!.label ?? 'Weekly',
              window: usage!.secondary,
              compact: true,
            ),
          if (usage!.primary == null && usage!.secondary == null)
            Text(
              'No rate windows',
              style: theme.textTheme.bodySmall?.copyWith(
                color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
              ),
            ),
          const SizedBox(height: 6),
          _ResetsRow(
            usage: usage!,
            loading: loading,
            redeeming: redeeming,
            onRetry: onRetryResets,
            onRedeem: onRedeem,
          ),
        ],
      ],
    );
  }
}

class _ResetsRow extends StatelessWidget {
  const _ResetsRow({
    required this.usage,
    required this.loading,
    required this.redeeming,
    required this.onRetry,
    required this.onRedeem,
  });

  final CodexUsage usage;
  final bool loading;
  final bool redeeming;
  final VoidCallback onRetry;
  final ValueChanged<ResetCredit> onRedeem;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final credits = usage.resetCredits;
    final unavailable = usage.resetCreditsUnavailable;
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.fromLTRB(10, 8, 8, 8),
      decoration: BoxDecoration(
        border: Border.all(
          color: theme.colorScheme.outlineVariant.withValues(alpha: 0.55),
        ),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  unavailable
                      ? 'Resets · Unavailable'
                      : 'Resets · ${usage.availableResetCount} available',
                  style: theme.textTheme.labelLarge?.copyWith(
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ),
              if (unavailable)
                TextButton(
                  onPressed: loading || redeeming ? null : onRetry,
                  style: TextButton.styleFrom(
                    visualDensity: VisualDensity.compact,
                    padding: const EdgeInsets.symmetric(horizontal: 8),
                    minimumSize: const Size(44, 36),
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                  ),
                  child: const Text('Retry'),
                ),
            ],
          ),
          if (unavailable)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text(
                'Could not load banked resets right now.',
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
                ),
              ),
            )
          else if (credits.isEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text(
                'None banked',
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
                ),
              ),
            )
          else
            for (final c in credits)
              Padding(
                padding: const EdgeInsets.only(top: 4),
                child: Row(
                  children: [
                    Expanded(
                      child: Text(
                        '${c.title ?? 'Reset'}'
                        '${c.expiresAt != null ? ' · ${_fmt(c.expiresAt!)}' : ''}',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.bodySmall,
                      ),
                    ),
                    TextButton(
                      onPressed: redeeming ? null : () => onRedeem(c),
                      style: TextButton.styleFrom(
                        visualDensity: VisualDensity.compact,
                        padding: const EdgeInsets.symmetric(horizontal: 8),
                        minimumSize: const Size(44, 36),
                        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                      ),
                      child: const Text('Use'),
                    ),
                  ],
                ),
              ),
        ],
      ),
    );
  }

  String _fmt(DateTime d) {
    const months = [
      'Jan',
      'Feb',
      'Mar',
      'Apr',
      'May',
      'Jun',
      'Jul',
      'Aug',
      'Sep',
      'Oct',
      'Nov',
      'Dec',
    ];
    return '${months[d.month - 1]} ${d.day}';
  }
}

class _ClaudeBlock extends StatelessWidget {
  const _ClaudeBlock({required this.usage, required this.loading});
  final ClaudeUsage? usage;
  final bool loading;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final usage = this.usage;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          'Claude',
          style: theme.textTheme.titleSmall?.copyWith(
            fontWeight: FontWeight.w700,
          ),
        ),
        if (usage == null)
          Text(
            loading ? 'Loading…' : 'Press Refresh to load',
            style: theme.textTheme.bodySmall,
          )
        else if (usage.hasError)
          _ErrorLine(message: usage.error!)
        else ...[
          if (usage.plan != null)
            Text(
              usage.plan!,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: theme.textTheme.labelSmall?.copyWith(
                color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
              ),
            ),
          for (final window in usage.windows)
            UsageMeter(
              provider: 'Claude',
              label: _meterLabel(window),
              window: window,
              compact: true,
            ),
          if (usage.windows.isEmpty)
            Text(
              'No rate windows',
              style: theme.textTheme.bodySmall?.copyWith(
                color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
              ),
            ),
        ],
      ],
    );
  }

  /// Short meter labels in the Codex style; the full label stays in the CLI.
  String _meterLabel(RateWindow window) {
    switch (window.id) {
      case 'session':
        return '5h';
      case 'weekly':
        return 'Weekly';
    }
    final label = window.label ?? 'Window';
    final separator = label.lastIndexOf('· ');
    return separator < 0 ? label : label.substring(separator + 2);
  }
}

class _CursorBlock extends StatelessWidget {
  const _CursorBlock({required this.usage, required this.loading});
  final CursorUsage? usage;
  final bool loading;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          'Cursor',
          style: theme.textTheme.titleSmall?.copyWith(
            fontWeight: FontWeight.w700,
          ),
        ),
        if (usage == null)
          Text(
            loading ? 'Loading…' : 'Press Refresh to load',
            style: theme.textTheme.bodySmall,
          )
        else if (usage!.hasError)
          _ErrorLine(message: usage!.error!)
        else ...[
          if (usage!.planName != null || usage!.email != null)
            Text(
              [
                if (usage!.planName != null) usage!.planName!,
                if (usage!.email != null) usage!.email!,
              ].join(' · '),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: theme.textTheme.labelSmall?.copyWith(
                color: theme.colorScheme.onSurface.withValues(alpha: 0.68),
              ),
            ),
          UsageMeter(
            provider: 'Cursor',
            label: 'Plan',
            compact: true,
            window: usage!.usedPercent != null
                ? RateWindow(
                    usedPercent: usage!.usedPercent!,
                    resetAt: usage!.billingCycleEnd,
                    label: 'Plan',
                  )
                : null,
          ),
        ],
      ],
    );
  }
}

class _ErrorLine extends StatelessWidget {
  const _ErrorLine({required this.message});
  final String message;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Text(
      message,
      maxLines: 3,
      overflow: TextOverflow.ellipsis,
      style: theme.textTheme.bodySmall?.copyWith(
        color: theme.colorScheme.error,
      ),
    );
  }
}
