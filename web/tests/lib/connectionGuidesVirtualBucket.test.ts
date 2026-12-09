// The S3 guide for a key with a virtual bucket (PR #162 / GitHub #161, task
// #430). Such a key answers to its own bucket name and no other: the
// storage's name is NoSuchBucket to it. The guide fills in the key's id, so
// it must fill in the key's bucket name too.
//
// RED PROOF (PR #162 as submitted): the guide knew nothing of the name and
// wrote the storage picked above (`s3://photos/...`) beside the virtual
// key's id - every command it printed was refused.
import { describe, it, expect } from 'vitest';
import { buildS3Guide, type GuideContext } from '@brftech/filex-core/src/lib/connectionGuides';

const t = (key: string) => key;

const ctx: GuideContext = {
  origin: 'https://files.example.com',
  user: 'ada@example.com',
  storages: ['depo', 'photos'],
  storage: 'photos',
  s3Endpoint: 'https://s3.example.com',
  s3PathStyle: false,
  s3AccessKeyID: 'FLXEXAMPLEVIRTUAL8RT',
};

const allCode = (g: ReturnType<typeof buildS3Guide>) =>
  g.clients
    .flatMap((c) => c.blocks)
    .map((b) => `${b.code ?? ''}\n${(b.steps ?? []).join('\n')}`)
    .join('\n');

describe('the S3 guide and a virtual bucket', () => {
  it("writes the key's own bucket name, not the storage picked above", () => {
    const g = buildS3Guide({ ...ctx, s3Bucket: 'ratings' }, t);
    const bucket = g.facts.find((f) => f.label === 'conn.guide.s3.fact.bucket');
    expect(bucket?.value).toBe('ratings');
    expect(bucket?.hint).toBe('conn.guide.s3.fact.bucketVirtualHint');
    const code = allCode(g);
    expect(code).toContain('s3://ratings/');
    expect(code).toContain('filex:ratings');
    expect(code).not.toMatch(/s3:\/\/photos|filex:photos|filex\/photos/);
  });

  it('keeps the storage picked above for a key without one', () => {
    const g = buildS3Guide(ctx, t);
    const bucket = g.facts.find((f) => f.label === 'conn.guide.s3.fact.bucket');
    expect(bucket?.value).toBe('photos');
    expect(bucket?.hint).toBe('conn.guide.s3.fact.bucketHint');
    expect(allCode(g)).toContain('s3://photos/');
  });
});
