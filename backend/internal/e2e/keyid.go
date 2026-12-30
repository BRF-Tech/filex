package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// Which folder key a file was encrypted under, for a save that meets a change
// of the key.
//
// A key file can name its folder key (`key_id`), and an upload can name the one
// it was encrypted under. When the two differ, the key was changed on another
// computer after this one had read it, and the file would be one nobody can
// open once the change is over. The id is eight bytes made from the key one way
// (e2edecrypt.KeyID, e2ecrypto.ts keyIdSlot): it opens nothing.
//
// Both ends are optional. A key file written before there were ids has none,
// and a client from then sends none: such an upload is taken as it always was.

// KeyID is the `key_id` field of a key file.
type KeyID struct {
	ID string `json:"id"`
	// Of is of which password slot it was written with (keySlotOf). ⚠ A program
	// from before ids keeps the fields it does not know when it writes a key
	// file anew, and so an id whose key is not there any more. It cannot keep
	// the password slot, so this no longer fits then, and the id is no id.
	Of string `json:"of"`
}

// NewKeyID is the field for the key called id in a key file whose `verify` is
// verify.
func NewKeyID(id, verify string) *KeyID { return &KeyID{ID: id, Of: keySlotOf(verify)} }

// keySlotOf names a password slot by its `verify` blob, which every change of
// the password seals anew.
func keySlotOf(verify string) string {
	sum := sha256.Sum256([]byte(verify))
	return base64.RawURLEncoding.EncodeToString(sum[:8])
}

// KeyIDOf is the id of the folder key in a key file, "" when it does not say.
func KeyIDOf(marker []byte) string {
	var m struct {
		Verify string `json:"verify"`
		KeyID  *KeyID `json:"key_id"`
	}
	if json.Unmarshal(marker, &m) != nil || m.KeyID == nil || m.KeyID.Of != keySlotOf(m.Verify) {
		return ""
	}
	return m.KeyID.ID
}

// ErrOtherKey: the file was encrypted under a folder key that is not the
// folder's any more.
var ErrOtherKey = errors.New("the folder's key was changed, and the file was encrypted under the one before")

// reader is what SameKey needs of a storage's driver.
type reader interface {
	Read(ctx context.Context, path string) (io.ReadCloser, error)
}

// maxKeyFile is far more than a key file is.
const maxKeyFile = 1 << 20

// SameKey is nil when the key file of the encrypted folder root names the key
// id, or names none. A key file that cannot be read is ErrUnknown.
func SameKey(ctx context.Context, drv reader, root, id string) error {
	rc, err := drv.Read(ctx, path.Join(strings.Trim(root, "/"), MarkerName))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxKeyFile))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	if now := KeyIDOf(b); now != "" && now != id {
		return ErrOtherKey
	}
	return nil
}
