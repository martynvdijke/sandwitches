import 'package:flutter/material.dart';
import 'package:package_info_plus/package_info_plus.dart';

/// Quiet footer label with the installed app version.
///
/// The version comes from the platform at runtime, so it always matches the
/// build that was published rather than a value written into the source.
/// While it loads, or if the platform cannot answer, it renders nothing.
class VersionLabel extends StatefulWidget {
  const VersionLabel({super.key});

  @override
  State<VersionLabel> createState() => _VersionLabelState();
}

class _VersionLabelState extends State<VersionLabel> {
  String? _label;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final info = await PackageInfo.fromPlatform();
      if (!mounted) return;
      final version = info.version.trim();
      final build = info.buildNumber.trim();
      if (version.isEmpty) return;
      setState(() {
        _label = build.isEmpty ? 'Version $version' : 'Version $version ($build)';
      });
    } catch (_) {
      // The label is decoration; stay silent when it is unavailable.
    }
  }

  @override
  Widget build(BuildContext context) {
    final label = _label;
    if (label == null) return const SizedBox.shrink();
    final theme = Theme.of(context);
    return Semantics(
      container: true,
      excludeSemantics: true,
      label: label,
      child: Text(
        label,
        textAlign: TextAlign.center,
        style: theme.textTheme.bodySmall?.copyWith(
          color: theme.colorScheme.onSurfaceVariant,
        ),
      ),
    );
  }
}
