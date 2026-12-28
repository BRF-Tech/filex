import type { ChildProcess } from 'node:child_process';

/**
 * Settles once a child process has ended, or after `ms`. kill() only asks:
 * what the process holds (a pair's lock) is free when it has ended.
 */
export function processEnded(
  proc: Pick<ChildProcess, 'exitCode' | 'signalCode' | 'pid' | 'once'>,
  ms: number,
): Promise<void> {
  if (proc.pid === undefined || proc.exitCode !== null || proc.signalCode !== null) return Promise.resolve();
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    proc.once('exit', () => {
      clearTimeout(timer);
      resolve();
    });
  });
}
