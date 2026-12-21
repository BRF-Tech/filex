/**
 * useSelection — multi-select state with Ctrl/Shift semantics.
 *
 * click(key, {ctrl, shift})
 *   no-mod  → replace selection with [key]
 *   ctrl    → toggle key in selection
 *   shift   → range select from anchor to key
 *
 * A key is the row's `rowKeyOf` (lib/rowKey): its path, except where a path
 * is on several rows - the Trash, where one file deleted twenty times is
 * twenty entries. Keyed by path, a click on one of them picked all twenty,
 * and Restore or Delete permanently acted on all of them (GitHub #198).
 */

import { ref, computed } from 'vue';
import type { FileNode } from '../types/FileNode';
import { rowKeyOf } from '../lib/rowKey';

export function useSelection(items: () => FileNode[]) {
  const selected = ref<Set<string>>(new Set());
  const anchor = ref<string | null>(null);

  function click(key: string, mod: { ctrl?: boolean; shift?: boolean } = {}) {
    if (mod.shift && anchor.value) {
      const list = items();
      const aIdx = list.findIndex((n) => rowKeyOf(n) === anchor.value);
      const bIdx = list.findIndex((n) => rowKeyOf(n) === key);
      if (aIdx === -1 || bIdx === -1) {
        selected.value = new Set([key]);
        anchor.value = key;
        return;
      }
      const [lo, hi] = aIdx < bIdx ? [aIdx, bIdx] : [bIdx, aIdx];
      const next = new Set<string>();
      for (let i = lo; i <= hi; i++) next.add(rowKeyOf(list[i]));
      selected.value = next;
      return;
    }

    if (mod.ctrl) {
      const next = new Set(selected.value);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      selected.value = next;
      anchor.value = key;
      return;
    }

    selected.value = new Set([key]);
    anchor.value = key;
  }

  function clear() {
    selected.value = new Set();
    anchor.value = null;
  }

  function selectAll() {
    selected.value = new Set(items().map((n) => rowKeyOf(n)));
  }

  function has(key: string): boolean {
    return selected.value.has(key);
  }

  function add(key: string) {
    const next = new Set(selected.value);
    next.add(key);
    selected.value = next;
  }

  function remove(key: string) {
    const next = new Set(selected.value);
    next.delete(key);
    selected.value = next;
  }

  const size = computed(() => selected.value.size);
  const isEmpty = computed(() => selected.value.size === 0);

  const nodes = computed(() => {
    const list = items();
    return list.filter((n) => selected.value.has(rowKeyOf(n)));
  });

  return { selected, anchor, click, clear, selectAll, has, add, remove, size, isEmpty, nodes };
}
