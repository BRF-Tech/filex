// The release's keep-e2e gate (scripts/release/gates/desktop-keep.mjs, #483)
// starts the chain's Playwright image with the release checkout at its own
// path. In the release workspace - a container whose Docker is the build
// host's - that path means nothing to the host, so the gate mounts what the
// workspace has the checkout on. These hold how it finds that mount.

import { describe, expect, it } from 'vitest';

import { LIMIT_MIN, checkoutMount, selfContainerId } from '../../../scripts/release/gates/desktop-keep.mjs';

const ID = 'a'.repeat(64);

describe("the release's keep-e2e gate", () => {
  it('finds its own container in /proc/self/mountinfo, and says so when there is none', () => {
    const info = [
      '1520 1500 0:41 / / rw,relatime - overlay overlay rw,lowerdir=/x',
      `1531 1520 259:2 /var/lib/docker/containers/${ID}/resolv.conf /etc/resolv.conf rw,relatime - ext4 /dev/nvme0n1p2 rw`,
      `1532 1520 259:2 /var/lib/docker/containers/${ID}/hostname /etc/hostname rw,relatime - ext4 /dev/nvme0n1p2 rw`,
    ].join('\n');
    expect(selfContainerId(info)).toBe(ID);
    expect(selfContainerId('1520 1500 0:41 / / rw - overlay overlay rw')).toBeNull();
    expect(selfContainerId(undefined)).toBeNull();
  });

  it("mounts the checkout from the workspace's volume at the checkout's subpath, the deepest mount that holds it", () => {
    const mounts = [
      { Type: 'bind', Source: '/run', Destination: '/host-run' },
      { Type: 'volume', Name: 'home-release', Source: '/var/lib/docker/volumes/home-release/_data', Destination: '/home/coder' },
      { Type: 'bind', Source: '/srv/cache', Destination: '/home/coder/.cache' },
    ];
    expect(checkoutMount('/home/coder/filex', mounts)).toEqual(['--mount', 'type=volume,src=home-release,dst=/home/coder/filex,volume-subpath=filex']);
    expect(checkoutMount('/home/coder', mounts)).toEqual(['--mount', 'type=volume,src=home-release,dst=/home/coder']);
    // A sibling whose name starts the same is not inside it.
    expect(() => checkoutMount('/home/coder2/filex', mounts)).toThrow(/no mount of this container holds/);
  });

  it('mounts a bind at its source, and refuses a tmpfs or a nameless volume', () => {
    expect(checkoutMount('/work/src/filex', [{ Type: 'bind', Source: '/data/work', Destination: '/work' }])).toEqual([
      '--mount',
      'type=bind,src=/data/work/src/filex,dst=/work/src/filex',
    ]);
    expect(() => checkoutMount('/tmp/filex', [{ Type: 'tmpfs', Source: '', Destination: '/tmp' }])).toThrow(/tmpfs mount/);
    expect(() => checkoutMount('/v/filex', [{ Type: 'volume', Source: '/x', Destination: '/v' }])).toThrow(/no name/);
  });

  it('ends a run that hangs', () => {
    expect(LIMIT_MIN).toBeGreaterThanOrEqual(30);
    expect(LIMIT_MIN).toBeLessThanOrEqual(60);
  });
});
