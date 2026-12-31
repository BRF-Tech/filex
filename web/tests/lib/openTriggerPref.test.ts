// The web app's open gesture: the viewer's stored choice, else the server's
// default (`default_open_trigger`), else 'double'.
import { afterEach, describe, expect, it } from 'vitest';
import { computed } from 'vue';

import { applyServerDefaultOpenTrigger, openTriggerPref, setOpenTriggerPref } from '@/lib/explorerConfig';

afterEach(() => {
  localStorage.clear();
  applyServerDefaultOpenTrigger(undefined);
});

describe('openTriggerPref', () => {
  // Fails if the server default overrides a stored choice (a stored 'double'
  // included), or is ignored when nothing is stored.
  it.each([
    ['single', 'single', 'single'],
    ['single', 'double', 'single'],
    ['single', undefined, 'single'],
    ['double', 'single', 'double'],
    ['double', 'double', 'double'],
    ['double', undefined, 'double'],
    [null, 'single', 'single'],
    [null, 'double', 'double'],
    [null, undefined, 'double'],
  ] as const)('stored %s with server default %s gives %s', (stored, server, want) => {
    if (stored) localStorage.setItem('filex.openTrigger', stored);
    applyServerDefaultOpenTrigger(server);
    expect(openTriggerPref()).toBe(want);
  });

  // Fails if the default stops being reactive: capabilities answer after the
  // explorer page has drawn.
  it('re-runs a computed when the server default arrives, until the viewer picks', () => {
    const gesture = computed(() => openTriggerPref());
    expect(gesture.value).toBe('double');
    applyServerDefaultOpenTrigger('single');
    expect(gesture.value).toBe('single');
    setOpenTriggerPref('double');
    expect(gesture.value).toBe('double');
  });
});
