package auth

import (
	"context"
	"database/sql"
	"errors"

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
	err := store.WithTx(ctx, func(ctx context.Context) error {
		u, err := store.LockUser(ctx, row.UserID)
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
		made, err = store.CreateAPIToken(ctx, row)
		return err
	})
	if err != nil {
		return nil, err
	}
	return made, nil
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
// ⚠ A key the person made by hand is never ended here: a backup or a script
// would stop without a word. They are counted, so the caller can say that they
// still work; so are the person's SSH public keys. A desktop pairing from
// before 0.49 carries no source (migration 00069) and is counted as one of them.
//
// Run it after UpdateUserPassword in the same transaction: the account's row is
// locked then, and a key being made (MintKey) is seen or refused.
//
// keep is the key the request came with, nil for a browser: the device that
// changes the password stays signed in.
func SignOutDevices(ctx context.Context, store db.Store, userID int64, keep *model.APIToken) (DeviceSignOut, error) {
	var out DeviceSignOut
	tokens, err := store.ListAPITokensByUser(ctx, userID)
	if err != nil {
		return out, err
	}
	kept := keep.DeviceKey()
	for _, t := range tokens {
		device := t.DeviceKey()
		switch {
		case t.DoorOnly():
			// A filex-watch key is the storage's, not the person's.
		case device == 0:
			out.KeysLeft++
		case device == kept:
		default:
			if err := store.DeleteAPIToken(ctx, t.ID); err != nil {
				return out, err
			}
			out.KeyIDs = append(out.KeyIDs, t.ID)
			if t.ID == device {
				out.Devices++
			}
		}
	}
	ssh, err := store.ListSSHPublicKeys(ctx, userID)
	if err != nil {
		return out, err
	}
	for _, k := range ssh {
		if k.Usable() {
			out.SSHKeysLeft++
		}
	}
	return out, nil
}
