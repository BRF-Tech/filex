package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// DeviceSignOut is what SignOutDevices did.
type DeviceSignOut struct {
	// Devices is how many phones and computers were signed out.
	Devices int
	// KeyIDs are all the keys that ended, a kept folder's included: the
	// caller cuts the SFTP/FTPS connections they opened
	// (protocolauth.KickCredential), after the transaction if it is in one.
	KeyIDs []int64
	// KeysLeft is how many other keys of the person still work: the ones they
	// made themselves, and apps and agents they allowed.
	KeysLeft int
	// SSHKeysLeft is how many SSH public keys still open SFTP for the person.
	SSHKeysLeft int
	// S3KeysLeft and NFSExportsLeft are the S3 access keys and NFS exports
	// that still work.
	S3KeysLeft     int
	NFSExportsLeft int
	// Ended counts what was deleted besides the devices, a switched-off or
	// expired one included: everything when all access was to end, otherwise
	// what was made from a device's own key. SSHKeyIDs, S3KeyIDs and
	// NFSExportIDs are those rows, for the caller to cut the connections they
	// opened.
	Ended        AccessCount
	SSHKeyIDs    []int64
	S3KeyIDs     []int64
	NFSExportIDs []int64
	// What names each of them, the devices and the browsers that got
	// notifications too: the audit row says which, once they are gone.
	What []EndedAccess
}

// EndedAccess is one credential a sign-out ended: what it was, its id and the
// name its owner gave it. Never the secret, nor anything made from it.
type EndedAccess struct {
	Kind  string `json:"kind"`
	ID    int64  `json:"id"`
	Label string `json:"label"`
}

// The kinds of EndedAccess.
const (
	EndedDevice    = "device"
	EndedDeviceKey = "device_key" // made by a device's app for its own use
	EndedKey       = "api_key"
	EndedSSHKey    = "ssh_key"
	EndedS3Key     = "s3_key"
	EndedNFSExport = "nfs_export"
	EndedPush      = "browser_notifications"
)

// AuditDetail is what the audit row of the change says about it, the same
// from the panel, the API and `filex admin`.
func (d DeviceSignOut) AuditDetail(c SignInChange) map[string]any {
	out := map[string]any{}
	if !c.BrowsersOnly {
		out["devices_signed_out"] = d.Devices
	}
	if c.EndAll {
		out["access_ended"] = d.Ended
	}
	if len(d.What) > 0 {
		out["ended"] = d.What
	}
	return out
}

// AccessCount counts a person's standing credentials: what opens the account
// without a sign-in.
type AccessCount struct {
	Keys       int `json:"keys"`
	SSHKeys    int `json:"ssh_keys"`
	S3Keys     int `json:"s3_keys"`
	NFSExports int `json:"nfs_exports"`
}

// SignInStamp changes when the way the account signs in does: a new password,
// or two-factor authentication turned off, on or made anew. A grant that
// outlives the request that made it (a code waiting to be exchanged) carries
// it, and is worth nothing once the account's stamp is another.
func SignInStamp(u *model.User) string {
	if u == nil {
		return ""
	}
	second := ""
	if u.TOTPEnabled {
		second = u.TOTPSecret
	}
	sum := sha256.Sum256([]byte(u.PasswordHash + "\x00" + second))
	return hex.EncodeToString(sum[:])
}

// ErrSignInEnded: the sign-in a key was asked with ended before the key was
// made (MintKey).
var ErrSignInEnded = errors.New("auth: the sign-in that asked for this key has ended")

// MintKey writes row, a new key of row.UserID's account, if the sign-in that
// asks for it still stands: still is asked with the account's row locked, so a
// password change that signs the devices out (SignOutDevices) comes either
// before the key, which is then not made (ErrSignInEnded), or after it, and
// then finds it. Read and written apart, a key made in between stayed open.
func MintKey(ctx context.Context, store db.Store, row *model.APIToken, still func(ctx context.Context, u *model.User) (bool, error)) (*model.APIToken, error) {
	var made *model.APIToken
	err := WhileSignedIn(ctx, store, row.UserID, still, func(ctx context.Context) error {
		var err error
		made, err = store.CreateAPIToken(ctx, row)
		return err
	})
	if err != nil {
		return nil, err
	}
	return made, nil
}

// WhileSignedIn runs write - a credential of userID's being made - under the
// rule MintKey says: with the account's row locked, and only if the sign-in
// that asks still stands (ErrSignInEnded otherwise).
func WhileSignedIn(ctx context.Context, store db.Store, userID int64, still func(ctx context.Context, u *model.User) (bool, error), write func(ctx context.Context) error) error {
	return store.WithTx(ctx, func(ctx context.Context) error {
		u, err := store.LockUser(ctx, userID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSignInEnded
		}
		if err != nil {
			return err
		}
		ok, err := still(ctx, u)
		if err != nil {
			return err
		}
		if !ok {
			return ErrSignInEnded
		}
		return write(ctx)
	})
}

// EndKey ends one key and, when it is a phone's or a computer's sign-in, the
// keys that app made for itself: a lost phone that is disconnected must not go
// on syncing the folders it keeps. It answers every key that ended; the caller
// cuts their open connections (protocolauth.KickCredential).
func EndKey(ctx context.Context, store db.Store, tok *model.APIToken) ([]int64, error) {
	if tok.Source != model.TokenSourceDesktop {
		return []int64{tok.ID}, store.DeleteAPIToken(ctx, tok.ID)
	}
	var ended []int64
	err := store.WithTx(ctx, func(ctx context.Context) error {
		if _, err := store.LockUser(ctx, tok.UserID); err != nil {
			return err
		}
		all, err := store.ListAPITokensByUser(ctx, tok.UserID)
		if err != nil {
			return err
		}
		for _, t := range all {
			if t.DeviceKey() != tok.ID {
				continue
			}
			if err := store.DeleteAPIToken(ctx, t.ID); err != nil {
				return err
			}
			ended = append(ended, t.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ended, nil
}

// SignOutDevices ends the sign-in of every phone and computer connected to
// userID's account (model.TokenSourceDesktop: the desktop app, a phone from a
// QR code, a phone through its browser) and the keys those apps made for
// themselves. It is what a changed password does when the person asks for it,
// and what a password set by somebody else always does.
//
// ⚠ A key the person made by hand is not ended here unless all is set: a
// backup or a script would stop without a word. They are counted, so the
// caller can say that they still work; so are the person's SSH public keys,
// S3 access keys and NFS exports. A desktop pairing from before 0.49 carries
// no source (migration 00069) and is counted as one of them.
//
// all ends every one of those too (a stolen computer, an account somebody else
// was in): they are deleted, a switched-off one included, so that nobody
// switches it back on. A filex-watch key stays: it is the storage's and reads
// nothing.
//
// Run it through ChangeSignIn: the account's row is locked then, and a key
// being made (MintKey) is seen or refused.
//
// keep is the key the request came with, nil for a browser: the device that
// changes the password stays signed in.
func SignOutDevices(ctx context.Context, store db.Store, userID int64, keep *model.APIToken, all bool) (DeviceSignOut, error) {
	var out DeviceSignOut
	tokens, err := store.ListAPITokensByUser(ctx, userID)
	if err != nil {
		return out, err
	}
	kept := keep.DeviceKey()
	ends := map[int64]bool{}
	for _, t := range tokens {
		device := t.DeviceKey()
		switch {
		case t.DoorOnly():
			// A filex-watch key is the storage's, not the person's.
		case device == 0 && (!all || (keep != nil && keep.ID == t.ID)):
			out.KeysLeft++
		case device != 0 && device == kept:
		default:
			ends[t.ID] = true
		}
	}
	// ⚠ Before the keys: the database deletes an S3 key or an NFS export with
	// the key it was made from, and nothing would say that it went.
	if err := protocolCredentials(ctx, store, userID, all, ends, &out); err != nil {
		return out, err
	}
	for _, t := range tokens {
		if !ends[t.ID] {
			continue
		}
		if err := store.DeleteAPIToken(ctx, t.ID); err != nil {
			return out, err
		}
		out.KeyIDs = append(out.KeyIDs, t.ID)
		kind := EndedDeviceKey
		switch t.DeviceKey() {
		case 0:
			kind = EndedKey
			out.Ended.Keys++
		case t.ID:
			kind = EndedDevice
			out.Devices++
		}
		out.What = append(out.What, EndedAccess{Kind: kind, ID: t.ID, Label: t.Label})
	}
	return out, nil
}

// protocolCredentials counts the account's SSH keys, S3 keys and NFS exports
// into out, or deletes them: every one (all), or those made from a key that
// ends. What is deleted is counted whether it was switched off or not.
func protocolCredentials(ctx context.Context, store db.Store, userID int64, all bool, ends map[int64]bool, out *DeviceSignOut) error {
	now := time.Now()
	each := func(what EndedAccess, parent *int64, usable bool, left, ended *int, ids *[]int64, del func(ctx context.Context, id, userID int64) error) error {
		if !all && (parent == nil || !ends[*parent]) {
			if usable {
				*left++
			}
			return nil
		}
		if err := del(ctx, what.ID, userID); err != nil {
			return err
		}
		*ids = append(*ids, what.ID)
		*ended++
		out.What = append(out.What, what)
		return nil
	}
	ssh, err := store.ListSSHPublicKeys(ctx, userID)
	if err != nil {
		return err
	}
	for _, k := range ssh {
		if err := each(EndedAccess{EndedSSHKey, k.ID, k.Name}, nil, k.Usable(), &out.SSHKeysLeft, &out.Ended.SSHKeys, &out.SSHKeyIDs, store.DeleteSSHPublicKey); err != nil {
			return err
		}
	}
	s3, err := store.ListS3AccessKeys(ctx, userID)
	if err != nil {
		return err
	}
	for _, k := range s3 {
		if err := each(EndedAccess{EndedS3Key, k.ID, k.Label}, k.APITokenID, k.Usable(now), &out.S3KeysLeft, &out.Ended.S3Keys, &out.S3KeyIDs, store.DeleteS3AccessKey); err != nil {
			return err
		}
	}
	nfs, err := store.ListNFSExports(ctx, userID)
	if err != nil {
		return err
	}
	for _, e := range nfs {
		if err := each(EndedAccess{EndedNFSExport, e.ID, e.Label}, e.APITokenID, e.Usable(now), &out.NFSExportsLeft, &out.Ended.NFSExports, &out.NFSExportIDs, store.DeleteNFSExport); err != nil {
			return err
		}
	}
	return nil
}

// StandingAccess counts what a sign-out leaves open on userID's account,
// touching nothing: what SignOutDevices would answer as left.
func StandingAccess(ctx context.Context, store db.Store, userID int64) (AccessCount, error) {
	var out DeviceSignOut
	tokens, err := store.ListAPITokensByUser(ctx, userID)
	if err != nil {
		return AccessCount{}, err
	}
	now := time.Now()
	for _, t := range tokens {
		if t.DeviceKey() == 0 && !t.DoorOnly() && (t.ExpiresAt == nil || t.ExpiresAt.After(now)) {
			out.KeysLeft++
		}
	}
	if err := protocolCredentials(ctx, store, userID, false, nil, &out); err != nil {
		return AccessCount{}, err
	}
	return out.Left(), nil
}

// Left is what still opens the account.
func (d DeviceSignOut) Left() AccessCount {
	return AccessCount{Keys: d.KeysLeft, SSHKeys: d.SSHKeysLeft, S3Keys: d.S3KeysLeft, NFSExports: d.NFSExportsLeft}
}

// SignInChange is a change to how an account signs in (ChangeSignIn).
type SignInChange struct {
	UserID int64
	// Session and Keep are the browser session and the key the request came
	// with, when it is the person's own: they stay. Empty for anybody else's.
	Session string
	Keep    *model.APIToken
	// EndAll ends every other credential of the account too (SignOutDevices).
	EndAll bool
	// BrowsersOnly leaves the connected phones and computers signed in, and
	// counts nothing: the person's own change that did not ask for more.
	BrowsersOnly bool
	// Write makes the change: the new password, two-factor turned off.
	Write func(ctx context.Context) error
}

// endBrowserPushes forgets every browser that userID's notifications are pushed
// to: a browser that is signed out must not go on showing them. A phone app's
// belongs to its key and goes with that.
//
// ⚠ Nothing says which browser session a subscription belongs to, so the one
// the change is made in is forgotten too. It subscribes again by itself: the
// web app does so right after the change and on every start (core lib/webPush
// reconcile), which a browser that is signed out cannot.
func endBrowserPushes(ctx context.Context, store db.Store, userID int64) ([]EndedAccess, error) {
	subs, err := store.ListPushSubscriptions(ctx, userID)
	if err != nil {
		return nil, err
	}
	var ended []EndedAccess
	for _, s := range subs {
		if s.TokenID != 0 {
			continue
		}
		if err := store.DropPushSubscription(ctx, s.ID); err != nil {
			return nil, err
		}
		ended = append(ended, EndedAccess{Kind: EndedPush, ID: s.ID, Label: s.Label})
	}
	return ended, nil
}

// ChangeSignIn makes a change to how an account signs in and signs it out
// everywhere with it: every browser session, with the notifications pushed to
// those browsers, and every connected phone and computer, and with EndAll everything else that opens it. All of it or
// nothing: a password that changed while the devices stayed signed in would be
// an answer nobody can read. The one way the panel, the API and `filex admin`
// do it.
//
// Connections already open on this server are asked again at once
// (RecheckSignIns); the caller cuts the protocols' (protocolauth).
func ChangeSignIn(ctx context.Context, store db.Store, c SignInChange) (DeviceSignOut, error) {
	var done DeviceSignOut
	err := store.WithTx(ctx, func(ctx context.Context) error {
		if _, err := store.LockUser(ctx, c.UserID); err != nil {
			return err
		}
		if err := c.Write(ctx); err != nil {
			return err
		}
		if err := store.DeleteSessionsForUser(ctx, c.UserID, c.Session); err != nil {
			return err
		}
		pushes, err := endBrowserPushes(ctx, store, c.UserID)
		if err != nil {
			return err
		}
		if !c.BrowsersOnly {
			if done, err = SignOutDevices(ctx, store, c.UserID, c.Keep, c.EndAll); err != nil {
				return err
			}
		}
		done.What = append(done.What, pushes...)
		return nil
	})
	if err != nil {
		return DeviceSignOut{}, err
	}
	RecheckSignIns(c.UserID)
	return done, nil
}
