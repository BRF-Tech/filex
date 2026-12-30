<script setup lang="ts">
/**
 * When things changed in the chosen place: one bar per hour (per six hours or
 * per day over a longer time), so the moment a lot of files were rewritten
 * shows by itself. Pressing a bar chooses its START - the state just before
 * those changes.
 *
 * What the record does not cover is hatched, never drawn as "nothing
 * happened": before the record began, and where it has a gap.
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { useI18n } from 'vue-i18n';

import { RewindApi, type RewindTimeline } from '@/api/rewind';
import { extractError } from '@/api/client';
import { formatInZone, zonedPeriods } from '@/lib/zonedTime';
import { formatNumber } from '@/lib/format';
import Select from '@/components/ui/Select.vue';
import Spinner from '@/components/ui/Spinner.vue';

const props = defineProps<{ storageId: number; path: string; zone: string; at: Date | null }>();
const emit = defineEmits<{ (e: 'pick', at: Date): void; (e: 'since', at: string | null): void }>();

const { t, locale } = useI18n();

const KINDS = ['modified', 'deleted', 'created', 'renamed'] as const;
type Kind = (typeof KINDS)[number];
/** The spans, each with the length of one bar in hours. */
const SPANS = { '1': 1, '3': 1, '7': 6, '30': 24 } as const;
type Span = keyof typeof SPANS;

const span = ref<Span>('3');
const spanOptions = computed(() =>
  (Object.keys(SPANS) as Span[]).map((d) => ({ value: d, label: t('rewind.timeline.span', { count: Number(d) }, Number(d)) })),
);

const data = ref<RewindTimeline | null>(null);
const loading = ref(false);
const error = ref('');
const now = ref(new Date());

const starts = computed(() =>
  zonedPeriods(new Date(now.value.getTime() - Number(span.value) * 86_400_000), now.value, SPANS[span.value], props.zone),
);

let asked = 0;
async function load() {
  const mine = ++asked;
  now.value = new Date();
  loading.value = true;
  error.value = '';
  try {
    const got = await RewindApi.timeline(props.storageId, props.path, starts.value[0]!, now.value);
    if (mine !== asked) return;
    data.value = got;
    emit('since', got.record_since);
  } catch (e: unknown) {
    if (mine !== asked) return;
    data.value = null;
    error.value = extractError(e, t('errors.loadFailed'));
  } finally {
    if (mine === asked) loading.value = false;
  }
}
watch(() => [props.storageId, props.path, props.zone, span.value], load, { immediate: true });
onBeforeUnmount(() => asked++);

type Bar = { start: Date; end: Date; total: number } & Record<Kind, number>;

const bars = computed<Bar[]>(() => {
  const list = starts.value.map(
    (start, i): Bar => ({ start, end: starts.value[i + 1] ?? now.value, total: 0, modified: 0, deleted: 0, created: 0, renamed: 0 }),
  );
  for (const h of data.value?.hours ?? []) {
    const ms = Date.parse(h.at);
    // An hour that began before the first bar still ends in it.
    let i = 0;
    while (i + 1 < list.length && list[i + 1]!.start.getTime() <= ms) i++;
    const bar = list[i];
    if (!bar) continue;
    for (const k of KINDS) {
      bar[k] += h[k] ?? 0;
      bar.total += h[k] ?? 0;
    }
  }
  return list;
});
const most = computed(() => Math.max(1, ...bars.value.map((b) => b.total)));

/** Where an instant lies along the bars, 0-100. Bars are equally wide, so it
 *  is measured inside its own bar (a day of 23 hours is as wide as any). */
function along(ms: number): number {
  const list = bars.value;
  if (!list.length || ms <= list[0]!.start.getTime()) return 0;
  const i = list.findIndex((b) => ms < b.end.getTime());
  if (i < 0) return 100;
  const b = list[i]!;
  return ((i + (ms - b.start.getTime()) / Math.max(1, b.end.getTime() - b.start.getTime())) / list.length) * 100;
}

const since = computed(() => (data.value?.record_since ? Date.parse(data.value.record_since) : null));
const gaps = computed(() => data.value?.gaps ?? []);
/** The stretches the record says nothing about. */
const unknown = computed(() => {
  if (!data.value) return [];
  const out = gaps.value.map((g) => [along(Date.parse(g.from)), along(Date.parse(g.to))]);
  out.push([0, since.value === null ? 100 : along(since.value)]);
  return out.filter(([a, b]) => b! > a!).map(([a, b]) => ({ insetInlineStart: `${a}%`, width: `max(2px, ${b! - a!}%)` }));
});
const marker = computed(() => {
  const ms = props.at?.getTime();
  const first = bars.value[0]?.start.getTime();
  return ms === undefined || first === undefined || ms < first || ms > now.value.getTime() ? null : `${along(ms)}%`;
});

function say(at: Date | string): string {
  return formatInZone(at, locale.value, props.zone);
}
function sayBar(b: Bar): string {
  const what = KINDS.filter((k) => b[k] > 0).map((k) => t(`rewind.timeline.n.${k}`, { count: formatNumber(b[k], locale.value) }, b[k]));
  return `${say(b.start)}: ${what.length ? what.join(', ') : t('rewind.timeline.nothing')}`;
}

/* One Tab stop for the whole chart; the arrow keys walk along it. */
const focused = ref(-1);
const shown = ref(-1);
const row = ref<HTMLElement | null>(null);
watch(bars, (b) => {
  if (focused.value < 0 || focused.value >= b.length) focused.value = b.length - 1;
  shown.value = -1;
});
function onKey(ev: KeyboardEvent, i: number) {
  const rtl = getComputedStyle(row.value!).direction === 'rtl' ? -1 : 1;
  const to = { ArrowRight: i + rtl, ArrowLeft: i - rtl, Home: 0, End: bars.value.length - 1 }[ev.key];
  if (to === undefined) return;
  ev.preventDefault();
  focused.value = Math.min(bars.value.length - 1, Math.max(0, to));
  row.value?.querySelectorAll<HTMLElement>('button')[focused.value]?.focus();
}
const readout = computed(() => {
  const b = bars.value[shown.value];
  return b ? sayBar(b) : t('rewind.timeline.hint');
});
</script>

<template>
  <section class="space-y-2" aria-labelledby="rewind-timeline-title" data-testid="rewind-timeline">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h3 id="rewind-timeline-title" class="text-sm font-medium">{{ t('rewind.timeline.title') }}</h3>
      <div class="flex items-center gap-2">
        <Spinner v-if="loading" size="xs" />
        <Select
          v-model="span"
          :options="spanOptions"
          :aria-label="t('rewind.timeline.spanLabel')"
          size="sm"
          class="w-40"
          data-testid="rewind-span"
        />
      </div>
    </div>

    <p v-if="error" class="error-text" role="alert">{{ error }}</p>
    <template v-else-if="data">
      <ul class="flex flex-wrap gap-x-4 gap-y-1 text-xs rwt__muted">
        <li v-for="k in KINDS" :key="k" class="flex items-center gap-1.5">
          <span class="rwt__key" :data-kind="k" aria-hidden="true" />{{ t(`rewind.timeline.kind.${k}`) }}
        </li>
        <li v-if="unknown.length" class="flex items-center gap-1.5">
          <span class="rwt__key rwt__unknown" aria-hidden="true" />{{ t('rewind.timeline.kind.unknown') }}
        </li>
      </ul>
      <div class="rwt__plot">
        <span class="rwt__most" aria-hidden="true">{{ formatNumber(most, locale) }}</span>
        <div v-for="(u, i) in unknown" :key="i" class="rwt__unknown rwt__area" :style="u" aria-hidden="true" data-testid="rewind-unknown" />
        <div ref="row" class="rwt__bars" role="group" :aria-label="t('rewind.timeline.title')" @mouseleave="shown = -1">
          <button
            v-for="(b, i) in bars"
            :key="b.start.getTime()"
            type="button"
            class="rwt__bar"
            :class="{ 'is-shown': i === shown }"
            :tabindex="i === focused ? 0 : -1"
            :aria-label="sayBar(b)"
            :data-at="b.start.toISOString()"
            @mouseenter="shown = i"
            @focus="((shown = i), (focused = i))"
            @blur="shown = -1"
            @keydown="onKey($event, i)"
            @click="emit('pick', b.start)"
          >
            <template v-for="k in KINDS" :key="k">
              <span v-if="b[k]" class="rwt__part" :data-kind="k" :style="{ height: `max(2px, ${(b[k] / most) * 100}%)` }" />
            </template>
          </button>
        </div>
        <div v-if="marker" class="rwt__marker" :style="{ insetInlineStart: marker }" aria-hidden="true" data-testid="rewind-marker" />
      </div>
      <div class="flex justify-between gap-2 text-xs rwt__muted">
        <span>{{ bars[0] ? say(bars[0].start) : '' }}</span>
        <span>{{ t('rewind.timeline.now') }}</span>
      </div>
      <p class="min-h-8 text-xs tabular-nums sm:min-h-4" data-testid="rewind-readout">{{ readout }}</p>
      <p class="text-xs font-medium" data-testid="rewind-since">
        {{ data.record_since ? t('rewind.timeline.since', { when: say(data.record_since) }) : t('rewind.timeline.noRecord') }}
      </p>
      <p v-for="(g, i) in gaps" :key="i" class="text-xs" data-testid="rewind-gap">
        {{ t('rewind.timeline.gap', { from: say(g.from), to: say(g.to) }) }}
      </p>
    </template>
  </section>
</template>

<style scoped>
/* Four kinds of change, told apart by their hue, the gap between the parts,
   the legend and the line under the chart that names each count. Validated
   for colour blindness as this set, one step per theme. */
[data-kind='modified'] {
  --kind: #257de0;
}
[data-kind='deleted'] {
  --kind: #f47230;
}
[data-kind='created'] {
  --kind: #00b894;
}
[data-kind='renamed'] {
  --kind: #f2a600;
}
.dark [data-kind='modified'] {
  --kind: #338ced;
}
.dark [data-kind='deleted'] {
  --kind: #e76624;
}
.dark [data-kind='created'] {
  --kind: #00a888;
}
.dark [data-kind='renamed'] {
  --kind: #d28e05;
}
.rwt__muted {
  color: var(--fe-text-muted);
}
.rwt__key {
  width: 10px;
  height: 10px;
  border-radius: 2px;
  background-color: var(--kind);
}
.rwt__plot {
  position: relative;
  height: 112px;
  border-bottom: 1px solid var(--fe-border-strong);
}
.rwt__most {
  position: absolute;
  top: 0;
  inset-inline-start: 0;
  z-index: 1;
  padding-inline-end: 4px;
  background: var(--fe-bg);
  color: var(--fe-text-muted);
  font-size: 11px;
  line-height: 1.2;
  pointer-events: none;
}
.rwt__bars {
  position: absolute;
  inset: 0;
  display: flex;
  border-top: 1px dashed var(--fe-border);
}
.rwt__bar {
  flex: 1 1 0;
  min-width: 0;
  display: flex;
  flex-direction: column-reverse;
  gap: 1px;
  padding: 0 0.5px;
  outline: none;
}
.rwt__bar.is-shown {
  background: color-mix(in srgb, var(--fe-text) 10%, transparent);
}
.rwt__bar:focus-visible {
  box-shadow: inset 0 0 0 2px var(--fe-primary);
}
.rwt__part {
  display: block;
  width: 100%;
  max-width: 24px;
  margin-inline: auto;
  flex: 0 1 auto;
  background-color: var(--kind);
}
.rwt__part:last-child {
  border-start-start-radius: 2px;
  border-start-end-radius: 2px;
}
.rwt__unknown {
  background-image: repeating-linear-gradient(
    135deg,
    color-mix(in srgb, var(--fe-text-muted) 45%, transparent) 0 1px,
    transparent 1px 5px
  );
}
.rwt__key.rwt__unknown {
  background-color: transparent;
  border: 1px solid var(--fe-border-strong);
}
.rwt__area {
  position: absolute;
  top: 0;
  bottom: 0;
}
.rwt__marker {
  position: absolute;
  top: -4px;
  bottom: 0;
  width: 2px;
  margin-inline-start: -1px;
  background: var(--fe-text);
  pointer-events: none;
}
</style>
