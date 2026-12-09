package s3api

import (
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// Virtual buckets: a key minted with virtual_bucket answers to a bucket name
// of its own instead of the backing storage's name. The backing is unchanged
// — the same (bucket, prefix, chroot) triple the key already carried — so
// with backing bucket `apps`, prefix `agp` and chroot, a client that writes
// `/agp/request_logs/x` has the name `agp` translated back to `apps` right
// after authentication, and the ordinary chroot join then lands the key at
// `agp/request_logs/x` in the storage. One rename at the edge; everything
// downstream speaks storage terms exactly as before.
//
// The semantics are STRICT, and deliberately so: while the name is set it is
// the only bucket the key accepts. The backing bucket's own name, its storage
// uid (storageref resolves both, so both must be refused) and every foreign
// bucket answer NoSuchBucket — the virtual name is the key's whole namespace,
// and answering to the backing name too would tell the client the rename is
// one. What the key holder cannot learn, it cannot be made to care about:
// an application pointed at bucket `agp` never discovers it is one prefix of
// a shared storage.
//
// The translation happens after signature verification (server.go), so the
// signature stays bound to the spelling the client used, and before every
// resolution, so nothing downstream ever sees the virtual name.

// virtualOf returns the bucket name the caller's key answers to, or "" when
// the credential has no virtual bucket — including every caller that did not
// authenticate with an access key at all.
func virtualOf(p *protocolauth.Principal) string {
	if p == nil || p.AccessKey == nil {
		return ""
	}
	return p.AccessKey.VirtualBucket
}

// backingBucket maps the bucket a client addressed onto the backing bucket it
// means, or reports ok=false when the name is not the key's to answer to.
// Without a virtual bucket every name passes through unchanged — the shape
// every existing key keeps. With one, exactly the virtual name translates and
// everything else is refused: strict, exclusive, on purpose (above).
func backingBucket(p *protocolauth.Principal, bucket string) (string, bool) {
	vb := virtualOf(p)
	if vb == "" {
		return bucket, true
	}
	// ⚠ A virtual name with no bucket behind it is refused too, never
	// translated to "": an empty bucket is ListBuckets to the dispatcher, so
	// `PUT /<virtual>/x` would have been answered with a bucket listing.
	// protocolauth.Issue never mints such a key; a row edited by hand or a
	// future path that forgets the rule must still not reach that branch
	// (task #430).
	if bucket != vb || p.AccessKey.Bucket == "" {
		return "", false
	}
	return p.AccessKey.Bucket, true
}

// clientBucket maps a backing bucket name back to what the client calls it,
// for everything the endpoint answers: listings, multipart echoes, Location
// headers. A key without a virtual bucket — or an answer about a bucket the
// key is not backed by — reads unchanged.
func clientBucket(p *protocolauth.Principal, backing string) string {
	if vb := virtualOf(p); vb != "" && p.AccessKey.Bucket == backing {
		return vb
	}
	return backing
}
