import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/models.dart';
import '../../core/recipe_picture.dart';

/// Saves the recipe picture to the device gallery without triggering the
/// card's navigation tap handler.
class SaveRecipePictureButton extends ConsumerStatefulWidget {
  final Recipe recipe;
  final String tooltip;
  final double iconSize;
  final double buttonSize;

  const SaveRecipePictureButton({
    super.key,
    required this.recipe,
    this.tooltip = 'Save picture to device',
    this.iconSize = 20,
    this.buttonSize = 36,
  });

  @override
  ConsumerState<SaveRecipePictureButton> createState() =>
      _SaveRecipePictureButtonState();
}

class _SaveRecipePictureButtonState
    extends ConsumerState<SaveRecipePictureButton> {
  bool _saving = false;

  Future<void> _save() async {
    if (_saving) return;
    setState(() => _saving = true);
    final messenger = ScaffoldMessenger.maybeOf(context);
    try {
      await ref
          .read(recipePictureServiceProvider)
          .saveRecipePicture(widget.recipe);
      if (!mounted) return;
      messenger?.hideCurrentSnackBar();
      messenger?.showSnackBar(
        const SnackBar(content: Text('Picture saved to gallery')),
      );
    } catch (_) {
      if (!mounted) return;
      messenger?.hideCurrentSnackBar();
      messenger?.showSnackBar(
        const SnackBar(content: Text('Could not save picture')),
      );
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return Tooltip(
      message: _saving ? 'Saving picture' : widget.tooltip,
      child: Semantics(
        button: true,
        enabled: !_saving,
        label: widget.tooltip,
        child: Material(
          color: Colors.black54,
          shape: const CircleBorder(),
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            key: ValueKey('save-picture-${widget.recipe.id}'),
            onTap: _saving ? null : _save,
            child: SizedBox(
              width: widget.buttonSize,
              height: widget.buttonSize,
              child: _saving
                  ? Padding(
                      padding: const EdgeInsets.all(8),
                      child: CircularProgressIndicator(
                        strokeWidth: 2,
                        color: Colors.white,
                      ),
                    )
                  : Icon(
                      Icons.download_rounded,
                      size: widget.iconSize,
                      color: Colors.white,
                    ),
            ),
          ),
        ),
      ),
    );
  }
}
