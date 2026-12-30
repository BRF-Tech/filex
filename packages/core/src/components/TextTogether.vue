<script setup lang="ts">
/**
 * TextTogether - a text file open in filex's editor, by one person or by
 * several at once (#630). The session is lib/textSession; the box is
 * CodeEditor; this puts the two together: what is typed goes to the session,
 * what others type goes into the box, and the bar says who is in it and what
 * the file holds.
 *
 * The same in an ordinary folder and in an end-to-end encrypted one (`e2e`:
 * the folder is open in this tab). There the page seals everything itself.
 *
 * A file that cannot be edited together - an older server, a file over the
 * limit, one that is not UTF-8 - is handed back (`fallback`), for the host's
 * editor for one person.
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import CodeEditor from './CodeEditor.vue';
import Modal from '../modals/Modal.vue';
import type { LocaleCode } from '../types/ExplorerConfig';
import type { AppPlaintextDoor } from '../lib/appPlaintext';
import { useLocale } from '../composables/useLocale';
import { browserOutbox } from '../lib/coeditOutbox';
import { codePoints, utf16At, type TextOp } from '../lib/textOt';
import { TextNotTogether, TextSession, type TextPerson, type TextState, type TextTransport } from '../lib/textSession';
import { applyEdits, changeOfEdits, editsOfChange, textAt, viewOf, type ViewEdit } from '../lib/textView';

const props = defineProps<{
  path: string;
  transport: TextTransport;
  /** The file's bytes as the server has them, never a cached copy. */
  load: (path: string) => Promise<Blob>;
  e2e?: AppPlaintextDoor | null;
  /** The folder's new password: null when it opened, else what to say. */
  unlock?: ((password: string) => Promise<string | null>) | null;
  readOnly?: boolean;
  /** A Monaco language id, and what the bar calls it. */
  language: string;
  label: string;
  name?: string;
  locale: LocaleCode;
  theme?: 'light' | 'dark' | 'auto';
}>();
const emit = defineEmits<{
  /** `why`: the server's code; `message`: its sentence, for somebody to read. */
  fallback: [why: string, message: string];
  /** The text, after a pause in the changes: for a preview beside it. */
  text: [text: string];
  saved: [r: { path: string; size?: number }];
  /** Whether the text holds something its file does not have yet. */
  unsaved: [yes: boolean];
}>();
const { t } = useLocale(() => props.locale);

const outbox = browserOutbox();
const editor = ref<InstanceType<typeof CodeEditor> | null>(null);
const state = ref<TextState | null>(null);
const opened = ref(false);
/** What the editor starts with. */
const first = ref('');
let session: TextSession | null = null;
/** The file's text as the editor shows it: what its edits are counted in. */
let shown = '';
/** And as it is in the file. */
let before = '';
let gone = false;

const editable = computed(() => !!state.value?.canEdit && !props.readOnly);
const theme = computed(() => (props.theme === 'light' || props.theme === 'dark' ? props.theme : undefined));

/* ── who is in it ─────────────────────────────────────────────────────── */

const colours = new Map<string, number>();
function colourOf(p: TextPerson): number {
  // One colour for a person, in however many tabs.
  const key = p.user || p.client;
  if (!colours.has(key)) colours.set(key, colours.size % 6);
  return colours.get(key)!;
}
const people = computed(() => {
  const seen = new Map<string, TextPerson & { colour: number }>();
  for (const p of state.value?.people ?? []) {
    const key = p.user || p.client;
    const was = seen.get(key);
    seen.set(key, { ...p, me: p.me || !!was?.me, canEdit: p.canEdit || !!was?.canEdit, colour: colourOf(p) });
  }
  return [...seen.values()];
});
const nameOf = (p: TextPerson) => (p.me ? t('together.you', { name: p.name }) : p.canEdit ? p.name : t('together.watching', { name: p.name }));
const initials = (name: string) =>
  name.split(/\s+/).filter(Boolean).slice(0, 2).map((w) => Array.from(w)[0].toLocaleUpperCase(props.locale)).join('');

/** The others' cursors, in characters of the text. */
const cursors = new Map<string, { anchor: number; head: number }>();
function drawCursors(): void {
  const at = (text: string, n: number) => {
    const i = utf16At(text, n);
    return viewOf(text.slice(0, i < 0 ? text.length : i)).length;
  };
  const text = session?.text() ?? '';
  editor.value?.setCursors(
    [...cursors].flatMap(([client, c]) => {
      const p = state.value?.people.find((x) => x.client === client);
      return p ? [{ name: p.name, colour: colourOf(p), anchor: at(text, c.anchor), head: at(text, c.head) }] : [];
    }),
  );
}
/** A cursor said against an older text moves with what was written since. */
function moveCursors(op: TextOp): void {
  const move = (n: number) => {
    let at = 0; // in the text before
    let to = n;
    for (const p of op) {
      if (at > n) break;
      if (typeof p === 'string') to += codePoints(p);
      else {
        if (p < 0) to -= Math.min(-p, n - at);
        at += Math.abs(p);
      }
    }
    return Math.max(to, 0);
  };
  for (const [c, x] of cursors) cursors.set(c, { anchor: move(x.anchor), head: move(x.head) });
}

/* ── the editor and the session ───────────────────────────────────────── */

let textTimer: ReturnType<typeof setTimeout> | undefined;
function tellText(): void {
  clearTimeout(textTimer);
  textTimer = setTimeout(() => emit('text', shown), 250);
}

function onEdits(edits: ViewEdit[]): void {
  if (!session) return;
  let op: TextOp;
  try {
    op = changeOfEdits(before, edits);
  } catch {
    // Half an emoji, or edits that do not fit: the editor takes the text back.
    editor.value?.setText(shown);
    return;
  }
  const next = applyEdits(shown, [...edits].sort((a, b) => a.at - b.at));
  session.edit(op);
  before = session.text();
  const now = viewOf(before);
  if (now !== next) editor.value?.setText(now);
  shown = now;
  moveCursors(op);
  tellText();
}

function onCursor(anchor: number, head: number): void {
  if (!session || !editable.value) return;
  const text = session.text();
  const at = (n: number) => codePoints(text, textAt(text, n));
  session.cursor(at(anchor), at(head));
}

/** A change from elsewhere. ⚠ The session's text has it already. */
function onChange(op: TextOp): void {
  const { edits, next } = editsOfChange(before, op);
  before = next;
  shown = viewOf(next);
  editor.value?.applyEdits(edits);
  moveCursors(op);
  drawCursors();
  tellText();
}

async function start(): Promise<void> {
  const door = props.e2e ?? null;
  const path = props.path;
  try {
    const s = await TextSession.open(
      {
        path,
        transport: props.transport,
        readOnly: props.readOnly,
        outbox,
        original: async () => {
          const blob = await props.load(path);
          if (!door) return new Uint8Array(await blob.arrayBuffer());
          const plain = await door.open(path, blob.stream());
          if (!plain) throw new TextNotTogether('locked');
          return plain;
        },
        door: door
          ? {
              keys: () => {
                const k = door.folderKeys?.(path);
                return k ? { fmk: k.fmk, previous: k.previous ?? null } : null;
              },
              seal: async (bytes) => {
                const out = await door.seal(path, bytes as Uint8Array<ArrayBuffer>);
                return out && new Uint8Array(out);
              },
            }
          : null,
      },
      {
        text: (text) => {
          before = text;
          first.value = shown = viewOf(text);
          tellText();
        },
        change: onChange,
        state: (x) => {
          state.value = x;
          for (const c of cursors.keys()) if (!x.people.some((p) => p.client === c)) cursors.delete(c);
        },
        cursor: (client, at) => {
          if (at) cursors.set(client, at);
          else cursors.delete(client);
          drawCursors();
        },
        saved: (r) => emit('saved', r),
      },
    );
    if (gone) {
      void s.leave();
      return;
    }
    session = s;
    opened.value = true;
  } catch (e) {
    if (gone) return;
    const x = e instanceof TextNotTogether ? e : new TextNotTogether('failed');
    emit('fallback', x.why, x.message === x.why ? '' : x.message);
  }
}
onMounted(() => void start());

function save(): void {
  if (session && editable.value) void session.save();
}

/* ── the new password ─────────────────────────────────────────────────── */

const password = ref('');
const unlocking = ref(false);
const unlockError = ref('');
async function onUnlock(): Promise<void> {
  if (!props.unlock || unlocking.value || !password.value) return;
  unlocking.value = true;
  unlockError.value = '';
  try {
    const wrong = await props.unlock(password.value);
    if (wrong) unlockError.value = wrong;
    else {
      password.value = '';
      session?.keyChanged();
    }
  } finally {
    unlocking.value = false;
  }
}
watch(() => state.value?.phase, (p) => {
  if (p !== 'need_key') password.value = unlockError.value = '';
});

/* ── what the bar says ────────────────────────────────────────────────── */

const notice = computed(() => {
  const s = state.value;
  if (!s) return '';
  switch (s.phase) {
    case 'away':
      return t('together.away');
    case 'locked':
      return [s.message, t('together.locked')].filter(Boolean).join(' ');
    case 'signed_out':
      return t('together.signed_out');
    case 'stopped':
      return [s.message, t('together.stopped')].filter(Boolean).join(' ');
  }
  if (s.saveError !== null) return s.saveError || t('together.save_failed');
  if (s.conflict) return t('together.conflict', { name: s.conflict });
  return '';
});
const restoredShown = ref(true);
/** What the file does not have yet stands out: in the bar here, and by the
 *  document's name, where the host shows it. */
const unsaved = computed(() => editable.value && !!state.value?.unsaved);
watch(unsaved, (yes) => emit('unsaved', yes));
const status = computed(() => {
  const s = state.value;
  if (!s) return '';
  if (!editable.value) return t('viewer.read_only');
  if (s.saving && s.phase === 'live') return t('viewer.saving');
  return s.unsaved ? t('together.unsaved') : t('viewer.saved');
});

/* ── leaving ──────────────────────────────────────────────────────────── */

const asking = ref(false);
let answer: ((close: boolean) => void) | null = null;
/** Before the host closes: saved, or the person said to close anyway. */
async function confirmClose(): Promise<boolean> {
  if (!session || !session.asks()) return true;
  if (await session.leave({ waitMs: 8000 })) return true;
  asking.value = true;
  const close = await new Promise<boolean>((r) => (answer = r));
  asking.value = false;
  return close;
}
function onAnswer(close: boolean): void {
  answer?.(close);
  answer = null;
}
/** Whether the browser should ask before the page goes. */
function asks(): boolean {
  return session?.asks() ?? false;
}
function leaveNow(): void {
  session?.leaveNow();
}
/** The text as its file would hold it now; null while there is none. */
function bytes(): Uint8Array<ArrayBuffer> | null {
  return session ? (new TextEncoder().encode(session.text()) as Uint8Array<ArrayBuffer>) : null;
}
defineExpose({ confirmClose, asks, leaveNow, bytes });

onBeforeUnmount(() => {
  gone = true;
  emit('unsaved', false);
  clearTimeout(textTimer);
  onAnswer(false);
  // The viewer went: the session ends by itself, and saves if it has to.
  const s = session;
  session = null;
  if (s) void s.leave().then((fine) => (fine ? undefined : s.leave({ force: true })));
});
</script>

<template>
  <div class="fe-together" data-testid="together" :data-phase="state?.phase ?? 'opening'">
    <div v-if="!opened" class="fe-preview__fallback" data-testid="together-opening">{{ t('viewer.loading') }}</div>
    <template v-else>
      <div class="fe-together__bar">
        <span class="fe-preview__code-lang" lang="en" data-testid="code-lang">{{ label }}</span>
        <ul class="fe-together__people" :aria-label="t('together.people', { names: people.map(nameOf).join(', ') })" data-testid="together-people">
          <li
            v-for="p in people"
            :key="p.user || p.client"
            class="fe-together__person"
            :class="[`fe-person--${p.colour}`, { 'is-watching': !p.canEdit }]"
            :title="nameOf(p)"
            aria-hidden="true"
          >{{ initials(p.name) }}</li>
        </ul>
        <span
          class="fe-preview__code-status"
          :class="{ 'fe-together__unsaved': unsaved }"
          :title="unsaved ? t('together.unsaved_hint') : undefined"
          role="status"
          data-testid="together-status"
        >{{ status }}</span>
        <button
          v-if="editable"
          type="button"
          class="fe-btn fe-btn--primary fe-btn--sm"
          data-testid="together-save"
          :disabled="!state?.unsaved || state?.saving"
          @click="save"
        >{{ t('viewer.save') }}</button>
      </div>
      <form v-if="state?.phase === 'need_key'" class="fe-together__note" data-testid="together-need-key" @submit.prevent="onUnlock">
        <label class="fe-together__ask">
          <span>{{ t('together.need_key') }}</span>
          <input
            v-if="unlock"
            v-model="password"
            type="password"
            class="fe-input"
            autocomplete="off"
            :placeholder="t('together.password')"
            :aria-label="t('together.password')"
          />
        </label>
        <button v-if="unlock" type="submit" class="fe-btn fe-btn--primary fe-btn--sm" :disabled="unlocking || !password">
          {{ t('together.unlock') }}
        </button>
        <span v-if="unlockError" class="fe-form__error" role="alert">{{ unlockError }}</span>
      </form>
      <p v-else-if="notice" class="fe-together__note" role="alert" data-testid="together-note">{{ notice }}</p>
      <p v-if="state?.restored && restoredShown" class="fe-together__note" role="status" data-testid="together-restored">
        <span>{{ t('together.restored') }}</span>
        <button type="button" class="fe-btn fe-btn--sm" @click="restoredShown = false">{{ t('modal.close') }}</button>
      </p>
      <div class="fe-together__body" :class="{ 'has-side': !!$slots.default }">
        <CodeEditor
          ref="editor"
          live
          fill
          :model-value="first"
          :language="language"
          :theme="theme"
          :read-only="!editable"
          :aria-label="name || label"
          testid="together-editor"
          @edits="onEdits"
          @cursor="onCursor"
          @save="save"
          @undo="session?.undo()"
          @redo="session?.redo()"
        />
        <slot />
      </div>
    </template>
    <Modal :open="asking" :locale="locale" :theme="theme" size="sm" :title="t('together.close_title')" @close="onAnswer(false)">
      <p data-testid="together-close-question">{{ t('together.close_text') }}</p>
      <template #actions>
        <button type="button" class="fe-btn" @click="onAnswer(true)">{{ t('together.close_anyway') }}</button>
        <button type="button" class="fe-btn fe-btn--primary" @click="onAnswer(false)">{{ t('together.close_stay') }}</button>
      </template>
    </Modal>
  </div>
</template>
