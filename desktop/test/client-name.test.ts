// The name a pairing is listed under on the server's API keys page (task #454).
//
// Run:  node --experimental-strip-types --test desktop/test/client-name.test.ts

import assert from 'node:assert/strict';
import test from 'node:test';

import { desktopClientName } from '../src/client-name.ts';

test('the operating system and the computer name a pairing', () => {
  assert.equal(desktopClientName('win32', 'OFFICE-PC'), 'filex desktop - Windows (OFFICE-PC)');
  assert.equal(desktopClientName('darwin', 'Alices-MacBook-Air'), 'filex desktop - macOS (Alices-MacBook-Air)');
  assert.equal(desktopClientName('linux', 'workstation'), 'filex desktop - Linux (workstation)');
});

test('without a computer name, the operating system alone', () => {
  assert.equal(desktopClientName('linux', ''), 'filex desktop - Linux');
  assert.equal(desktopClientName('win32', '   '), 'filex desktop - Windows');
});

test('an unknown platform is named as Node names it', () => {
  assert.equal(desktopClientName('aix', 'box'), 'filex desktop - aix (box)');
  assert.equal(desktopClientName('', ''), 'filex desktop - unknown');
});

test('a long or spaced computer name is kept short and on one line', () => {
  const name = desktopClientName('linux', '  a  very\tlong ' + 'n'.repeat(80));
  assert.ok(name.startsWith('filex desktop - Linux (a very long '), name);
  assert.ok(name.length <= 'filex desktop - Linux ()'.length + 40, name);
});
