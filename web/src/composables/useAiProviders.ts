/**
 * The provider half of the two AI settings pages (AI assistant, AI search):
 * the choices the server offers and the one picked. What a provider is good
 * for differs between the pages, so each brings its own `help`.
 */
import { computed, type Ref } from 'vue';
import type { ChoiceOption } from '@brftech/filex-core';

/* The provider's name as its maker writes it - a name, not a sentence. */
const NAMES: Record<string, string> = { anthropic: 'Anthropic', openai: 'OpenAI', ollama: 'Ollama' };

export function useAiProviders<P extends { kind: string }>(
  settings: Ref<{ provider: string; providers: P[] } | null>,
  help: (kind: string) => string,
) {
  const providerOptions = computed<ChoiceOption[]>(() =>
    (settings.value?.providers ?? []).map((p) => ({ value: p.kind, label: NAMES[p.kind] ?? p.kind, help: help(p.kind) })),
  );
  const current = computed(() => settings.value?.providers.find((p) => p.kind === settings.value?.provider) ?? null);
  return { providerOptions, current };
}
