// The window that asks for an encrypted folder's password (ui/unlock.html).
//
// Run:  node --experimental-strip-types --test desktop/test/unlock-window.test.ts

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

import { CONTROL_CODES } from '../src/drive-control.ts';
import { UNLOCK_WORDS } from '../src/unlock-words.ts';

const html = readFileSync(new URL('../ui/unlock.html', import.meta.url), 'utf8');

test('every word the page asks for is there, and every refusal has a sentence', () => {
  const asked = [...html.matchAll(/\bT\(([^)]*)/g)].flatMap((m) => [...m[1]!.matchAll(/'(\w+)'/g)].map((k) => k[1]!));
  assert.ok(asked.length > 10);
  for (const k of asked) assert.ok(UNLOCK_WORDS[k], k);
  // Not of unlocking: the rest reads as `failed`.
  const elsewhere = ['busy', 'outside', 'account', 'locked', 'changed', 'editing', 'unreadable', 'unfinished', 'exists', 'readable', 'none', 'cannot'];
  for (const c of CONTROL_CODES) if (!elsewhere.includes(c)) assert.ok(UNLOCK_WORDS[c], c);
});

test('the page keeps nothing and reaches nothing', () => {
  assert.match(html, /default-src 'none'/);
  assert.match(html, /form-action 'none'/);
  assert.match(html, /type="password" autocomplete="off"/);
  assert.doesNotMatch(html, /localStorage|sessionStorage|console\.|fetch\(/);
  // What was typed is gone from the field once it is answered.
  assert.match(html, /submit\(secret, recovery\)[\s\S]*at\('secret'\)\.value = '';/);
});
