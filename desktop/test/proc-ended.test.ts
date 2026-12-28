import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { processEnded } from '../src/proc-ended.ts';

const child = () => spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });

test('processEnded waits for the process, not for the kill', async () => {
  const p = child();
  await once(p, 'spawn');
  const ended = processEnded(p, 30_000);
  assert.equal(p.exitCode ?? p.signalCode, null, 'still there');
  p.kill();
  await ended;
  assert.notEqual(p.exitCode ?? p.signalCode, null, 'gone when it settles');
  await processEnded(p, 30_000); // already gone: nothing to wait for
});

test('processEnded does not wait for ever', async () => {
  const p = child();
  await once(p, 'spawn');
  try {
    await processEnded(p, 50);
    assert.equal(p.exitCode ?? p.signalCode, null);
  } finally {
    p.kill();
  }
});
