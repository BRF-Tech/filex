// What the AI search offers on the screen is what the server's capabilities
// say, and off is what everything else means (docs/AI-SEARCH.md).
import { afterEach, describe, expect, it } from 'vitest';

import { meaningOffered, tagSuggestionsOffered, takeAiSearch } from '@brftech/filex-core/src/lib/aiSearch';
import { advSearchEmpty, emptyAdvSearch, type AdvSearchRequest } from '@brftech/filex-core/src/lib/advSearch';
import { en } from '@brftech/filex-core/src/locales/en';
import { tr } from '@brftech/filex-core/src/locales/tr';

afterEach(() => takeAiSearch(null));

describe('aiSearch', () => {
  it('is off until the server says on, and off again when it stops saying so', () => {
    expect([meaningOffered(), tagSuggestionsOffered()]).toEqual([false, false]);
    takeAiSearch({ ai_search: { meaning: true, tags: false } });
    expect([meaningOffered(), tagSuggestionsOffered()]).toEqual([true, false]);
    takeAiSearch({ ai_search: { tags: true } });
    expect([meaningOffered(), tagSuggestionsOffered()]).toEqual([false, true]);
    // An older server, and an anonymous caller.
    takeAiSearch({});
    expect([meaningOffered(), tagSuggestionsOffered()]).toEqual([false, false]);
  });

  it('a search by meaning needs words: a tag alone is no question', () => {
    const req = (over: Partial<AdvSearchRequest>): AdvSearchRequest => ({ ...emptyAdvSearch(), scope: 'meaning', ...over });
    expect(advSearchEmpty(req({ tags: ['invoice'] }))).toBe(true);
    expect(advSearchEmpty(req({ text: '  ' }))).toBe(true);
    expect(advSearchEmpty(req({ text: 'what do I owe' }))).toBe(false);
    expect(advSearchEmpty(req({ scope: 'all', tags: ['invoice'] }))).toBe(false);
  });

  it('every string is there in both languages', () => {
    for (const k of Object.keys(en).filter((x) => /^(tags\.suggest|advsearch\.(scope|count)\.meaning)/.test(x))) {
      expect(tr[k], k).toBeTruthy();
    }
  });
});
