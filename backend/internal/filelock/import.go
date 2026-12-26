package filelock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"
)

// fileRecord is one lock in dav-locks.json, where filex kept the WebDAV locks
// before they were in the database.
type fileRecord struct {
	Token     string    `json:"token"`
	Root      string    `json:"root"`
	Duration  int64     `json:"duration_ns"`
	OwnerXML  string    `json:"owner_xml"`
	ZeroDepth bool      `json:"zero_depth"`
	Expiry    time.Time `json:"expiry"`
}

// importMark is what the mark beside the old lock file says.
type importMark struct {
	// File is the checksum of the lock file it is about.
	File string `json:"file"`
	Done bool   `json:"done"`
	// Carried are the locks in the table already, "<storage>:<token hash>".
	Carried []string `json:"carried,omitempty"`
}

// ImportFile carries the live locks of an older filex over, tokens included:
// an office program that had a document open during the upgrade goes on saving
// with the token it has. A lock without an end gets MaxLease from now.
//
// storages answers the ids of every storage a lock's first path segment may
// mean. The old file knew storages by name alone, and two tenants may each
// have one of that name: the lock is then kept in both, as it was.
//
// The file is left as it is, for whoever goes back to the older version; a
// mark beside it keeps it from being read a second time, when its locks are
// long released. A filex that ran in between wrote another file, which is read
// again.
//
// ⚠ A start that could carry over only some of the locks leaves a mark that
// names those: the next start tries the rest and brings none back that was let
// go of or ended in the meantime.
//
// A lock that cannot be carried over is logged and costs its holder the lock,
// never the start of the server.
func (s *Service) ImportFile(ctx context.Context, now time.Time, file string, storages func(ctx context.Context, name string) ([]int64, error)) {
	buf, err := os.ReadFile(file)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("file locks: cannot read the old lock file", slog.String("path", file), slog.String("err", err.Error()))
		}
		return
	}
	sum := sha256.Sum256(buf)
	markFile := file + ".imported"
	mark := importMark{File: hex.EncodeToString(sum[:])}
	if buf, err := os.ReadFile(markFile); err == nil {
		var was importMark
		if json.Unmarshal(buf, &was) == nil && was.File == mark.File {
			mark = was
		}
	}
	if mark.Done {
		return
	}
	var in []*fileRecord
	if err := json.Unmarshal(buf, &in); err != nil {
		slog.Warn("file locks: the old lock file is unreadable, its locks are gone", slog.String("path", file), slog.String("err", err.Error()))
		in = nil
	}
	kept, failed := 0, false
	for _, r := range in {
		if r == nil || r.Token == "" {
			continue
		}
		// One request's own hold on a path, left behind by a filex that was
		// stopped in the middle of it: nobody has its token.
		if r.Duration < 0 && r.ZeroDepth && r.OwnerXML == "" {
			continue
		}
		left := MaxLease
		if r.Duration >= 0 && !r.Expiry.IsZero() {
			left = min(left, r.Expiry.Sub(now))
		}
		if left <= 0 {
			continue
		}
		name, rel, _ := strings.Cut(strings.Trim(r.Root, "/"), "/")
		ids, err := storages(ctx, name)
		if err != nil {
			slog.Warn("file locks: a lock of the old lock file waits for the next start", slog.String("root", r.Root), slog.String("err", err.Error()))
			failed = true
			continue
		}
		for _, id := range ids {
			key := fmt.Sprintf("%d:%s", id, hashToken(r.Token))
			if slices.Contains(mark.Carried, key) {
				continue
			}
			w := Want{Place: At(id, rel), Infinite: !r.ZeroDepth, Holder: Holder{Client: ClientWebDAV}, OwnerXML: r.OwnerXML}
			_, err := s.take(ctx, now, w, r.Token, left, 0)
			switch {
			case err == nil:
				kept++
				mark.Carried = append(mark.Carried, key)
			case errors.Is(err, ErrLocked):
				// Read before, by a start that could not leave its mark, or
				// somebody else has the file by now.
				mark.Carried = append(mark.Carried, key)
			default:
				slog.Warn("file locks: a lock of the old lock file waits for the next start", slog.String("root", r.Root), slog.String("err", err.Error()))
				failed = true
			}
		}
	}
	if kept > 0 {
		slog.Info("file locks: carried over from the old lock file", slog.Int("count", kept))
	}
	mark.Done = !failed
	out, _ := json.Marshal(mark)
	if err := os.WriteFile(markFile, out, 0o600); err != nil {
		slog.Warn("file locks: cannot mark the old lock file as read", slog.String("err", err.Error()))
	}
}
