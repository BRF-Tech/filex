/**
 * useFolderDropTarget - a folder row or card as a drop target, the one copy
 * the list, the grid and the gallery share.
 *
 * Two things happen while something is dragged over a folder:
 *
 *   - an item dragged inside filex (`hasInternalDrag`: a row of this window,
 *     or the desktop app's own OS drag) may be DROPPED on it: the folder is
 *     marked (`.is-droptarget`, `dropTargetPath`) and the drop is handed on
 *     (`onDropInto`), which moves the items into it;
 *   - any drag the pane lets open folders (internal, and on the explorer's
 *     own pane files from the operating system too) counts down to opening
 *     it (useSpringLoad, through the pane's SPRING_LOAD handle;
 *     `.is-springing`).
 *
 * ⚠ Files from the operating system are not dropped ON a folder row: they go
 * into the folder on screen, whatever row the pointer is over, because an
 * upload follows the encryption of the folder on screen (FileExplorer
 * `uploadDrop`) and a row may be an encrypted folder inside a plain one. To
 * put them in a folder, a person holds them over it until it opens. So the
 * row does not take the drop (no preventDefault): it bubbles to the explorer.
 *
 * Before task #230 each view carried its own copy of the first half; the
 * three were identical.
 */
import { inject, ref } from 'vue';
import { hasInternalDrag } from '../lib/dragOut';
import type { FileNode } from '../types/FileNode';
import { SPRING_LOAD } from './useSpringLoad';

export function useFolderDropTarget(onDropInto: (target: FileNode, ev: DragEvent) => void) {
  /** The folder an internal drag is over (`.is-droptarget`). */
  const dropTargetPath = ref<string | null>(null);
  const spring = inject(SPRING_LOAD, null);

  function onDragOver(n: FileNode, ev: DragEvent) {
    if (n.type !== 'dir') return;
    spring?.overFolder(n, ev);
    if (!hasInternalDrag(ev)) return;
    ev.preventDefault();
    ev.stopPropagation();
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'move';
    dropTargetPath.value = n.path;
  }

  function onDragLeave(n: FileNode) {
    spring?.leave(n.path);
    if (dropTargetPath.value === n.path) dropTargetPath.value = null;
  }

  function onDrop(n: FileNode, ev: DragEvent) {
    dropTargetPath.value = null;
    if (n.type !== 'dir') return;
    if (!hasInternalDrag(ev)) return;
    ev.preventDefault();
    ev.stopPropagation();
    onDropInto(n, ev);
  }

  /** This folder is counting down to opening (`.is-springing`). */
  function springing(n: FileNode): boolean {
    return !!spring && spring.armed.value === n.path;
  }

  return { dropTargetPath, onDragOver, onDragLeave, onDrop, springing };
}
