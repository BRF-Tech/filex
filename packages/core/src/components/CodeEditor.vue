<script setup lang="ts">
/**
 * CodeEditor - a box of source code to edit: filex's Monaco editor (the one
 * the file preview edits code in, useMonacoLoader), with line numbers,
 * syntax colours for `language` and, when the host knows one, an error mark
 * on a line (squiggle, gutter mark, the message on hover; the line is
 * scrolled into view).
 *
 * ⚠ Monaco is an optional peer of this package: a host that does not ship it
 * gets a plain textarea with the same value, events and test id, never an
 * empty box or an "editor loading..." that never ends (PreviewModal learned
 * that the hard way).
 *
 * ⚠ The options are the file preview's (`monacoEditorOptions`): a code box
 * looks the same wherever filex draws one.
 *
 * `live` (#630): the text is edited by several people at once. The host then
 * hears each edit instead of the whole text, makes the others' edits in the
 * box (`applyEdits`), and undoes for this person alone: the editor's own undo
 * would take back what somebody else wrote. The box knows line feeds only.
 */
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { ensureMonaco, monacoEditorOptions } from '../composables/useMonacoLoader';
import { applyEdits as editText, editBetween, viewOf, type OtherCursor, type ViewEdit } from '../lib/textView';

const props = withDefaults(
  defineProps<{
    modelValue: string;
    /** A Monaco language id (`liquid`, `html`, `css`...); `plaintext` for none. */
    language?: string;
    /** The host's paint. Absent: the system's preference. */
    theme?: 'light' | 'dark';
    readOnly?: boolean;
    /** The line (1-based) an error was found on, and what it says. */
    errorLine?: number | null;
    errorMessage?: string;
    ariaLabel?: string;
    /** The box's height in px (the editor scrolls inside it). */
    height?: number;
    /** As high as the box it is in, instead of `height`. */
    fill?: boolean;
    live?: boolean;
    testid?: string;
  }>(),
  { language: 'plaintext', readOnly: false, errorLine: null, errorMessage: '', ariaLabel: '', height: 420, testid: '' },
);
const emit = defineEmits<{
  'update:modelValue': [value: string];
  /** live: what this person just changed, in the text as it was. */
  edits: [edits: ViewEdit[]];
  /** live: where this person's cursor is, and the other end of the selection. */
  cursor: [anchor: number, head: number];
  save: [];
  undo: [];
  redo: [];
}>();

const box = ref<HTMLDivElement | null>(null);
/** Monaco is not in this build: the textarea stands in. */
const plain = ref(false);
/** Monaco mounted (a test reads `data-editor="monaco"`). */
const ready = ref(false);

// eslint-disable-next-line @typescript-eslint/no-explicit-any
let monaco: any = null;
// eslint-disable-next-line @typescript-eslint/no-explicit-any
let editor: any = null;
let glyphs: string[] = [];
let applying = false;
let carets: string[] = [];
/** live, without Monaco: the text the textarea shows. */
const plainText = ref(props.modelValue);

function dark(): boolean {
  if (props.theme) return props.theme === 'dark';
  return typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-color-scheme: dark)').matches;
}

function mark(): void {
  if (!editor || !monaco) return;
  const model = editor.getModel();
  if (!model) return;
  const line = props.errorLine && props.errorLine > 0 && props.errorLine <= model.getLineCount() ? props.errorLine : 0;
  monaco.editor.setModelMarkers(
    model,
    'filex',
    line
      ? [{
          startLineNumber: line,
          endLineNumber: line,
          startColumn: 1,
          endColumn: model.getLineMaxColumn(line),
          message: props.errorMessage || '',
          severity: monaco.MarkerSeverity.Error,
        }]
      : [],
  );
  glyphs = editor.deltaDecorations(
    glyphs,
    line
      ? [{ range: new monaco.Range(line, 1, line, 1), options: { isWholeLine: true, className: 'fe-code-editor__errline', glyphMarginClassName: 'fe-code-editor__errglyph' } }]
      : [],
  );
  if (line) editor.revealLineInCenterIfOutsideViewport(line);
}

onMounted(async () => {
  monaco = await ensureMonaco();
  if (!monaco || !box.value) {
    plain.value = true;
    return;
  }
  editor = monaco.editor.create(
    box.value,
    monacoEditorOptions(
      { value: props.modelValue, language: props.language, readOnly: props.readOnly, dark: dark() },
      { glyphMargin: true, scrollBeyondLastLine: false, wordWrap: 'off', tabSize: 2, ariaLabel: props.ariaLabel },
    ),
  );
  if (props.live) editor.getModel().setEOL(monaco.editor.EndOfLineSequence.LF);
  editor.onDidChangeModelContent((e: { changes: { rangeOffset: number; rangeLength: number; text: string }[] }) => {
    if (applying) return;
    if (props.live) emit('edits', e.changes.map((c) => ({ at: c.rangeOffset, del: c.rangeLength, ins: viewOf(c.text) })));
    else emit('update:modelValue', editor.getValue());
  });
  if (props.live) {
    // What the host wrote while Monaco was loading.
    if (editor.getValue() !== plainText.value) setText(plainText.value);
    editor.onDidChangeCursorSelection(({ selection: s }: { selection: Record<string, () => unknown> }) => {
      const model = editor.getModel();
      const start = model.getOffsetAt(s.getStartPosition());
      const end = model.getOffsetAt(s.getEndPosition());
      const head = model.getOffsetAt(s.getPosition());
      emit('cursor', head === start ? end : start, head);
    });
  }
  ready.value = true;
  await nextTick();
  mark();
});

watch(
  () => props.modelValue,
  (v) => {
    if (props.live || !editor || v === editor.getValue()) return;
    // A value from outside (a reset, another template opened): the editor
    // takes it as one edit, so Undo brings the text back.
    applying = true;
    const model = editor.getModel();
    editor.pushUndoStop();
    editor.executeEdits('filex', [{ range: model.getFullModelRange(), text: v }]);
    editor.pushUndoStop();
    applying = false;
    mark();
  },
);
watch(() => props.language, (l) => {
  if (editor && monaco) monaco.editor.setModelLanguage(editor.getModel(), l || 'plaintext');
});
watch(() => props.theme, () => {
  if (monaco) monaco.editor.setTheme(dark() ? 'vs-dark' : 'vs');
});
watch(() => props.readOnly, (ro) => editor?.updateOptions({ readOnly: ro }));
watch(() => [props.errorLine, props.errorMessage], () => mark());

const plainEl = ref<HTMLTextAreaElement | null>(null);

/** Put text where the cursor is (replacing a selection), and keep the focus there. */
function insert(text: string): void {
  if (editor) {
    const sel = editor.getSelection();
    editor.executeEdits('filex', [{ range: sel, text, forceMoveMarkers: true }]);
    editor.focus();
    return;
  }
  const el = plainEl.value;
  const v = props.modelValue;
  if (!el) {
    emit('update:modelValue', v + text);
    return;
  }
  const { selectionStart: a, selectionEnd: b } = el;
  emit('update:modelValue', v.slice(0, a) + text + v.slice(b));
  requestAnimationFrame(() => {
    el.focus();
    el.selectionStart = el.selectionEnd = a + text.length;
  });
}

/* === live === */

function setText(text: string): void {
  plainText.value = text;
  if (!editor) return;
  applying = true;
  editor.getModel().setValue(text);
  editor.getModel().setEOL(monaco.editor.EndOfLineSequence.LF);
  applying = false;
}

/** Edits made elsewhere, all of the text the box shows now. */
function applyEdits(edits: ViewEdit[]): void {
  if (editor) {
    const model = editor.getModel();
    applying = true;
    model.applyEdits(
      edits.map((e) => ({
        range: monaco.Range.fromPositions(model.getPositionAt(e.at), model.getPositionAt(e.at + e.del)),
        text: e.ins,
      })),
    );
    applying = false;
    return;
  }
  const el = plainEl.value;
  // Where the cursor was, with what was written before it.
  const moved = (at: number) =>
    edits.reduce((n, e) => (e.at + e.del <= at ? n + e.ins.length - e.del : e.at < at ? e.at + e.ins.length + (n - at) : n), at);
  const sel = el ? ([moved(el.selectionStart), moved(el.selectionEnd)] as const) : null;
  plainText.value = editText(plainText.value, edits);
  if (el && sel) {
    el.value = plainText.value;
    el.setSelectionRange(sel[0], sel[1]);
  }
}

/** The others' cursors, over the text the box shows now. */
function setCursors(list: OtherCursor[]): void {
  if (!editor || !monaco) return;
  const model = editor.getModel();
  const size = model.getValueLength();
  carets = editor.deltaDecorations(
    carets,
    list.flatMap((c) => {
      const at = (n: number) => model.getPositionAt(Math.min(n, size));
      const range = (a: number, b: number) => monaco.Range.fromPositions(at(Math.min(a, b)), at(Math.max(a, b)));
      const hoverMessage = { value: c.name.replace(/[\\`*_{}[\]()#+\-.!<>|&]/g, '\\$&') };
      return [
        { range: range(c.head, c.head), options: { beforeContentClassName: `fe-code-editor__caret fe-person--${c.colour}`, hoverMessage } },
        ...(c.anchor === c.head
          ? []
          : [{ range: range(c.anchor, c.head), options: { className: `fe-code-editor__picked fe-person--${c.colour}`, hoverMessage } }]),
      ];
    }),
  );
}

function onPlainInput(e: Event): void {
  const value = (e.target as HTMLTextAreaElement).value;
  if (!props.live) {
    emit('update:modelValue', value);
    return;
  }
  const edits = editBetween(plainText.value, value);
  plainText.value = value;
  if (edits.length > 0) emit('edits', edits);
}

function onPlainSelect(): void {
  const el = plainEl.value;
  if (!props.live || !el) return;
  const back = el.selectionDirection === 'backward';
  emit('cursor', back ? el.selectionEnd : el.selectionStart, back ? el.selectionStart : el.selectionEnd);
}

/** The keys that are the host's in `live`, before the editor sees them. */
function onKey(e: KeyboardEvent): void {
  if (!props.live || !(e.ctrlKey || e.metaKey) || e.altKey) return;
  const key = e.key.toLowerCase();
  if (key === 's' && !e.shiftKey) emit('save');
  else if (key === 'z' && !e.shiftKey) emit('undo');
  else if ((key === 'z' && e.shiftKey) || key === 'y') emit('redo');
  else return;
  e.preventDefault();
  e.stopPropagation();
}

defineExpose({ insert, setText, applyEdits, setCursors });

onBeforeUnmount(() => {
  editor?.dispose();
  editor = null;
});
</script>

<template>
  <div
    class="fe-code-editor"
    :class="{ 'fe-code-editor--fill': fill }"
    :data-testid="testid || undefined"
    :data-editor="ready ? 'monaco' : plain ? 'textarea' : 'loading'"
    :data-error-line="errorLine || undefined"
    @keydown.capture="onKey"
  >
    <textarea
      v-if="plain"
      ref="plainEl"
      class="fe-code-editor__plain"
      :value="live ? plainText : modelValue"
      :readonly="readOnly"
      :style="fill ? undefined : { height: `${height}px` }"
      spellcheck="false"
      autocapitalize="off"
      autocomplete="off"
      wrap="off"
      dir="ltr"
      :aria-label="ariaLabel || undefined"
      @input="onPlainInput"
      @select="onPlainSelect"
      @keyup="onPlainSelect"
      @click="onPlainSelect"
    />
    <div v-else ref="box" class="fe-code-editor__box" dir="ltr" :style="fill ? undefined : { height: `${height}px` }" />
  </div>
</template>
