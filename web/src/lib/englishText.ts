/**
 * A message key's English text, '' when the English catalogue has none. The
 * panel's search answers to a page's English name in every language
 * (lib/adminSearch), so it needs the text without switching the interface.
 */
import en from '@/locales/en.json';

export function englishText(key: string): string {
  let node: unknown = en;
  for (const part of key.split('.')) {
    if (!node || typeof node !== 'object') return '';
    node = (node as Record<string, unknown>)[part];
  }
  return typeof node === 'string' ? node : '';
}
