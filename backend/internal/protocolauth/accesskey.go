package protocolauth

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/secretbox"
)

// Errors the issuing surface distinguishes. Authentication still collapses to
// ErrUnauthorized — these are for the person creating a key, who is already
// authenticated and deserves to know what went wrong.
var (
	// ErrNoSecretBox means no FILEX_SECRET_KEY is configured. Issuing fails
	// rather than storing the secret in the clear, because a credential
	// created "temporarily unencrypted" is one nobody goes back for.
	ErrNoSecretBox = errors.New("protocolauth: no secret key configured; set FILEX_SECRET_KEY to issue S3 access keys")
	// ErrWidensParent means the requested confinement is not inside the
	// confinement of the credential it is being minted from.
	ErrWidensParent = errors.New("protocolauth: an access key may narrow its parent's scope, never widen it")
	// ErrChrootNeedsFolder means "Show folder as root" (IssueRequest.Chroot)
	// was asked for without a folder to be the root: no bucket, or a bucket
	// and no folder in it. ⚠ Its own error, not ErrWidensParent's: nothing
	// was widened, and the person was told "an access key may narrow its
	// parent's scope, never widen it" about a form that has no parent.
	ErrChrootNeedsFolder = errors.New("protocolauth: showing a folder as the root needs a bucket and a folder in it")
	// ErrInvalidVirtualBucket means the virtual bucket name a key was asked
	// to answer to is not a name a bucket may be given — see
	// validateVirtualBucket for what one is.
	ErrInvalidVirtualBucket = errors.New("protocolauth: invalid virtual bucket name")
)

// maxVirtualBucketBytes is the length the mysql column holds
// (VARCHAR(190)); the other dialects store TEXT, and keeping one ceiling
// across all three is what lets a key move between them without changing
// meaning. It is also far past anything a client will actually type.
const maxVirtualBucketBytes = 190

// accessKeyIDAlphabet is uppercase base32 without padding: what every S3 client
// and every example in the world shows, and safe in a URL, an .ini file and a
// shell variable alike.
var accessKeyIDAlphabet = base32.StdEncoding.WithPadding(base32.NoPadding)

// IssueRequest describes a key to mint.
type IssueRequest struct {
	// User is the account the key belongs to. Required.
	User *model.User
	// Token, when set, is the API token the key inherits from. The key then
	// carries that token's scopes, its confinement and its expiry ceiling — it
	// is the token projected into a protocol that cannot carry a bearer value,
	// not a second, independent credential.
	Token *model.APIToken
	Label string
	// Bucket/Prefix optionally narrow the key further, in the shape S3 clients
	// already understand.
	Bucket string
	Prefix string
	// Chroot roots the key at Prefix mount-style: the client addresses
	// objects relative to it and never sees the prefix (s3api/chroot.go).
	Chroot bool
	// VirtualBucket optionally names the bucket the key answers to, in place
	// of the backing bucket's own name (s3api/virtual.go). It is a rename,
	// not a second confinement: the backing stays Bucket/Prefix/Chroot, and
	// while the name is set it is the ONLY one the key accepts — the backing
	// bucket's name, its storage uid and every foreign bucket answer
	// NoSuchBucket. Without chroot it is a pure bucket rename; with chroot
	// the client sees exactly one bucket of exactly its own namespace.
	VirtualBucket string
	// ExpiresAt optionally expires the key. It is clamped to the parent
	// token's expiry when there is one — a projection outliving its original
	// would be a way to launder a short-lived credential into a long-lived one.
	ExpiresAt *time.Time
}

// IssuedKey is what the caller shows the user exactly once.
type IssuedKey struct {
	Key *model.S3AccessKey
	// Secret is the plaintext. It exists only in this struct, only in memory,
	// and only until the response is written: the stored copy is sealed, and no
	// listing endpoint can ever recover it.
	Secret string
}

// Issue mints an S3 access key.
//
// The permission rule is enforced here rather than at the HTTP boundary,
// because "every credential we issue can connect, at exactly its permission"
// is a property of the credential, not of the form that created it. A key
// minted from a token cannot outlive it, cannot escape its confinement, and
// dies with it (the FK cascades).
func (r *Resolver) Issue(ctx context.Context, req IssueRequest) (*IssuedKey, error) {
	if req.User == nil {
		return nil, ErrUnauthorized
	}
	if r.Secrets == nil || !r.Secrets.Enabled() {
		return nil, ErrNoSecretBox
	}

	parent, hasParent := confine.Root{}, false
	if req.Token != nil {
		parent, hasParent = tokenRoot(req.Token)
	}

	bucket := strings.TrimSpace(req.Bucket)
	prefix := strings.Trim(strings.TrimSpace(req.Prefix), "/")
	if bucket == "" && prefix != "" {
		// A prefix with no bucket cannot be evaluated: prefixes are relative to
		// one storage. Refusing beats guessing which storage was meant.
		return nil, fmt.Errorf("%w: a prefix needs a bucket", ErrWidensParent)
	}
	if hasParent {
		if bucket == "" {
			// Inherit the parent's confinement verbatim rather than leaving the
			// key unconfined — the whole point is that it cannot widen.
			bucket, prefix = parent.Adapter, parent.Rel
		} else if !parent.Within(bucket, prefix) {
			return nil, ErrWidensParent
		}
	}
	if req.Chroot && prefix == "" {
		// A chroot with no prefix is the whole bucket — indistinguishable
		// from the unconfined key it would masquerade as. Refusing keeps the
		// flag meaningful: it always narrows. Asked after the parent's
		// folder is inherited, so a key minted from a confined token roots
		// at that token's folder.
		return nil, ErrChrootNeedsFolder
	}
	if req.Chroot && !plainFolder(prefix) {
		// ⚠ The root is joined in front of every key the client sends, and
		// the listing's walk starts in it (s3api/chroot.go): a root that is
		// a second spelling of a folder (`a/../b`, `a//b`) would hand the
		// driver, which cleans, a folder the checks above it compare as
		// written. The grant set's bound still refuses everything then -
		// the key would only ever see nothing - so it is refused here, where
		// the person can still be told why.
		return nil, fmt.Errorf("%w: %q is not a plain folder path", ErrChrootNeedsFolder, prefix)
	}

	virtual := strings.TrimSpace(req.VirtualBucket)
	if virtual != "" {
		if err := validateVirtualBucket(virtual, bucket); err != nil {
			return nil, err
		}
	}

	expires := req.ExpiresAt
	if req.Token != nil && req.Token.ExpiresAt != nil {
		if expires == nil || expires.After(*req.Token.ExpiresAt) {
			expires = req.Token.ExpiresAt
		}
	}

	id, err := newAccessKeyID()
	if err != nil {
		return nil, err
	}
	secret, err := newAccessKeySecret()
	if err != nil {
		return nil, err
	}
	sealed, err := r.Secrets.Seal(secret)
	if err != nil {
		return nil, err
	}

	k := &model.S3AccessKey{
		AccessKeyID:   id,
		SecretEnc:     sealed,
		UserID:        req.User.ID,
		Label:         strings.TrimSpace(req.Label),
		Bucket:        bucket,
		Prefix:        prefix,
		Chroot:        req.Chroot,
		VirtualBucket: virtual,
		ExpiresAt:     expires,
	}
	if req.Token != nil {
		tid := req.Token.ID
		k.APITokenID = &tid
	}
	saved, err := r.Store.CreateS3AccessKey(ctx, k)
	if err != nil {
		return nil, err
	}
	return &IssuedKey{Key: saved, Secret: secret}, nil
}

// AccessKey resolves an access key id into its caller and the secret a
// signature must be verified against.
//
// ⚠ It returns the plaintext secret, and that is not an oversight: SigV4 gives
// the server a MAC, never the secret, so verification is only possible by
// recomputing the chain locally. The caller must use it for exactly that and
// must not log it, echo it, or keep it past the request.
//
// ⚠ It does NOT verify anything. A caller that forgets to check the signature
// has authenticated nobody — which is why the S3 layer's signature check and
// this lookup live next to each other and are tested together.
func (r *Resolver) AccessKey(ctx context.Context, accessKeyID string) (*Principal, string, error) {
	if strings.TrimSpace(accessKeyID) == "" {
		return nil, "", ErrUnauthorized
	}
	k, err := r.Store.GetS3AccessKey(ctx, accessKeyID)
	if err != nil || k == nil {
		return nil, "", ErrUnauthorized
	}
	if !k.Usable(time.Now()) {
		return nil, "", ErrUnauthorized
	}
	if r.Secrets == nil {
		return nil, "", ErrUnauthorized
	}
	secret, err := r.Secrets.Open(k.SecretEnc)
	if err != nil || secret == "" {
		// A key whose secret cannot be opened (wrong or missing FILEX_SECRET_KEY)
		// authenticates nobody. Reporting the reason on the wire would tell an
		// unauthenticated caller about our configuration.
		return nil, "", ErrUnauthorized
	}

	u, err := r.Store.GetUser(ctx, k.UserID)
	if err != nil || u == nil {
		return nil, "", ErrUnauthorized
	}

	// The parent token still has to be alive and valid: the FK cascade covers
	// deletion, but not expiry, so check it here rather than trusting the row.
	var tok *model.APIToken
	if k.APITokenID != nil {
		tok, err = r.Store.GetAPITokenByID(ctx, *k.APITokenID)
		if err != nil || tok == nil {
			return nil, "", ErrUnauthorized
		}
		if tok.ExpiresAt != nil && tok.ExpiresAt.Before(time.Now()) {
			return nil, "", ErrUnauthorized
		}
	}

	p, err := r.principal(ctx, u, tok)
	if err != nil {
		return nil, "", err
	}
	// The key's own confinement is the narrowest of everything upstream — Issue
	// already refused anything that widened, so what is stored is authoritative.
	if k.Bucket != "" {
		p.Confine = &confine.Root{Adapter: k.Bucket, Rel: k.Prefix, Chroot: k.Chroot}
	} else if tok != nil {
		if root, ok := tokenRoot(tok); ok {
			p.Confine = &root
		}
	}
	p.AccessKey = k

	_ = r.Store.TouchS3AccessKey(ctx, k.ID)
	return p, secret, nil
}

// plainFolder reports whether prefix is one spelling of one folder, the rule
// every key a chrooted client sends is already held to (s3api keyError): no
// part empty, none only dots, no NUL. A backslash is refused in any part, on
// every host: a Windows host reads it as a separator and a Linux one as a
// character, and a root must name the same folder on both.
func plainFolder(prefix string) bool {
	for _, seg := range strings.Split(prefix, "/") {
		if seg == "" || leafname.DotSegment(seg) || strings.ContainsAny(seg, "\x00\\") {
			return false
		}
	}
	return true
}

// newAccessKeyID returns a 20-character uppercase id, the shape AWS uses and
// therefore the shape every client's input validation expects.
// validateVirtualBucket holds a virtual bucket name to what the name has to
// survive: it travels as the first path segment of every request and as a DNS
// label in virtual-hosted addressing, so it is exactly one path segment of
// printable characters. The rules, each with its reason:
//
//   - it needs a backing bucket — the virtual name is a rename OF one, and
//     with none the key would answer to a name backed by nothing;
//   - it may not BE the backing bucket's name — that is no rename at all,
//     and the strict semantics (backing name answers NoSuchBucket) would
//     lock the key out of its own storage;
//   - one path segment: no `/` (the separator itself), no `\` (a separator
//     on a Windows-hosted storage), no `?` or `#` (URL syntax a client may
//     not encode), no whitespace or control characters (a trailing space is
//     a name nobody can type, a newline a header nobody can carry);
//   - not `.` or `..` — the path's own spelling of "here" and "up";
//   - at most maxVirtualBucketBytes, the width of the narrowest column the
//     name is stored in.
func validateVirtualBucket(virtual, backing string) error {
	if backing == "" {
		return fmt.Errorf("%w: a virtual bucket needs a backing bucket", ErrInvalidVirtualBucket)
	}
	if virtual == backing {
		return fmt.Errorf("%w: the virtual bucket is the backing bucket's own name", ErrInvalidVirtualBucket)
	}
	if len(virtual) > maxVirtualBucketBytes {
		return fmt.Errorf("%w: longer than %d bytes", ErrInvalidVirtualBucket, maxVirtualBucketBytes)
	}
	if virtual == "." || virtual == ".." {
		return fmt.Errorf("%w: %q is the path's own spelling, not a name", ErrInvalidVirtualBucket, virtual)
	}
	for _, r := range virtual {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`/\\?#`, r) {
			return fmt.Errorf("%w: %q carries a character a bucket name may not", ErrInvalidVirtualBucket, virtual)
		}
	}
	return nil
}

func newAccessKeyID() (string, error) {
	b := make([]byte, 13) // 13 bytes -> 21 base32 chars, trimmed to 20
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("protocolauth: access key id: %w", err)
	}
	return "FLX" + accessKeyIDAlphabet.EncodeToString(b)[:17], nil
}

// newAccessKeySecret returns a 40-character secret, again matching the shape
// clients expect.
func newAccessKeySecret() (string, error) {
	b := make([]byte, 30)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("protocolauth: access key secret: %w", err)
	}
	return base64.RawStdEncoding.EncodeToString(b)[:40], nil
}

// SecretsFrom builds the box the resolver seals with. Kept here so a caller
// wiring a Resolver does not have to know which package owns the encryption.
func SecretsFrom(key string) (*secretbox.Box, error) { return secretbox.New(key) }
