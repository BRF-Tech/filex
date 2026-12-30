<script setup lang="ts">
/**
 * RuleMatches - the files a rule fits now: how many, how much, and which. What
 * a person reads before they save a rule, and an administrator before they
 * approve one that deletes (RulesPanel).
 */
import { computed } from 'vue';
import DataTable, { type DataColumn } from './DataTable.vue';
import { useLocale } from '../composables/useLocale';
import type { LocaleCode } from '../types/ExplorerConfig';
import { ruleFile, ruleFolder, rulePlace, type RuleMatch, type RulePreview } from '../lib/rules';

const props = defineProps<{
  seen: RulePreview;
  /** The rule's own folder, which the names begin after. */
  folder: string;
  /** What the preview does not say of itself: when the rule starts. */
  hint: string;
  locale: LocaleCode;
}>();

const { t, formatDate, formatSize } = useLocale(() => props.locale);

const total = computed(() => {
  const { total: n, size } = props.seen;
  return n ? t('rules.matchesSize', { files: t('rules.matches', { n }), size: formatSize(size) }) : t('rules.matchesNone');
});

const does = (m: RuleMatch, place: (wire: string) => string) =>
  m.actions
    .map((a) => (a.dest ? t(`rules.does.${a.type}`, { folder: place(a.dest) }) : a.type === 'tag' ? t('rules.form.do.tag') : t(`rules.does.${a.type}`)))
    .join(', ');

const columns = computed<DataColumn<RuleMatch>[]>(() => [
  { id: 'file', label: t('rules.col.file'), width: 220, format: (m) => ruleFile(m.path, props.folder), title: (m) => ruleFolder(m.path) },
  { id: 'does', label: t('rules.col.does'), width: 170, min: 100, format: (m) => does(m, rulePlace), title: (m) => does(m, ruleFolder) },
  { id: 'size', label: t('rules.col.size'), align: 'right', width: 90, format: (m) => formatSize(m.size) },
  { id: 'modified', label: t('rules.col.modified'), width: 180, min: 145, format: (m) => formatDate(Date.parse(m.modified), { time: true }) },
]);
</script>

<template>
  <p class="fx-rl__total" data-testid="rules-total">{{ total }}</p>
  <p v-if="seen.hidden" class="fx-rl__hint" data-testid="rules-hidden">{{ t('rules.matchesHidden', { n: seen.hidden }) }}</p>
  <p class="fx-rl__hint">{{ hint }}</p>
  <slot />
  <DataTable
    v-if="seen.matches.length"
    table-id="rules.preview"
    :columns="columns"
    :rows="seen.matches"
    row-key="path"
    :locale="locale"
    :foot-note="seen.capped ? t('rules.first', { n: seen.matches.length }) : undefined"
  />
</template>
