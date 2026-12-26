package sync

// respell.go - an entry the storage holds under another name than its row has:
// in another letter case, or without the dots and spaces at the end.
//
// A disk that does not tell the cases apart keeps the name of its last writer:
// somebody renames `Report.txt` to `report.txt` outside filex, or an earlier
// filex made the row from a path it was asked for. The storage then answers for
// the row's path "not there, but held under another spelling"
// (storage.ErrHeldOtherwise), which is not a file that is gone: the row, and all
// that hangs on it (shares, versions, comments, tags), is that file's.
//
// A Windows disk drops the dots and spaces at the end of a name. A folder made
// as `Acme Ltd.` is `Acme Ltd` there, its row was written under the first name,
// and the storage refuses to look for that one (storage.WindowsName): without
// the move nobody could open the folder.

import (
	"context"
	"log/slog"
	"path"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// respell moves the rows of the folder dir whose entry is in its listing under
// such another name onto the name the storage holds, with everything below
// them. It runs under the storage's gate, after the listing and before it is
// applied - which would make a second row for the same entry - and outside a
// transaction (MoveRows tells the search index).
//
// A row is moved only when all of it holds: the listing does not have its name;
// it has one that differs in letter case alone, or is what a Windows disk makes
// of the row's (storage.WindowsMade), of the same kind, and that name has no
// row; and the storage itself says that the row's path is held under that name,
// or under one it does not tell, or that it holds none like it. Where the cases are two files the storage says "not there", and
// nothing is moved. A row that cannot be moved stays as it is (confirmGone).
func (s *storageSyncer) respell(ctx context.Context, dir string, parent *int64, objs []storage.Object) {
	if parent == nil && relDir(dir) != "" {
		return
	}
	rows, err := s.store.ListNodesByParent(ctx, s.storage.ID, parent)
	if err != nil || len(rows) == 0 {
		return
	}
	free := make(map[string]storage.Object, len(objs))
	for _, o := range objs {
		free[o.Name] = o
	}
	var lost []*model.Node
	for _, n := range rows {
		if _, listed := free[n.Name]; listed {
			delete(free, n.Name)
		} else {
			lost = append(lost, n)
		}
	}
	if len(lost) == 0 || len(free) == 0 {
		return
	}
	byLetters := make(map[string]storage.Object, len(free))
	for _, o := range free {
		byLetters[storage.Letters(o.Name)] = o
	}
	fences := rowgate.Fences(s.storage.ID)
	for _, n := range lost {
		o, ok := byLetters[storage.Letters(n.Name)]
		made := false
		if m := storage.WindowsMade(n.Name); !ok && m != n.Name {
			o, ok = byLetters[storage.Letters(m)]
			made = true
		}
		if !ok || (n.Type == model.NodeTypeDirectory) != (o.Kind == storage.KindDirectory) ||
			s.rule.Skips(n.Path) || s.rule.Skips(o.Path) || fences.Covers(n.Path) || fences.Covers(o.Path) ||
			(n.TransferState != "" && n.TransferState != model.TransferStateStored) {
			continue
		}
		_, err := s.driver.Stat(ctx, n.Path)
		as, otherwise := storage.HeldAs(err)
		if held := otherwise && path.Base(as) == o.Name; !held &&
			(!made || !(otherwise && as == "") && leafname.Reason(err) != leafname.Host) {
			continue
		}
		ps := &protocolsync.Syncer{Store: s.store, Index: s.index, Origin: "sync"}
		moved := ps.MoveRows(ctx, s.storage, n.Path, o.Path)
		slog.Info("sync: an entry is held under another name than its row had",
			slog.Int64("node", n.ID), slog.String("was", n.Path), slog.String("now", o.Path),
			slog.Bool("moved", moved), slog.String("storage", s.storage.Name))
		if !moved {
			continue
		}
		delete(byLetters, storage.Letters(o.Name))
		if n.Type == model.NodeTypeDirectory {
			// What is known of the folders below is known by their old paths.
			was := db.CatalogueFolderPath(n.Path)
			_ = s.store.DeleteCatalogueFoldersUnder(ctx, s.storage.ID, was)
			if lc := s.lazy.Load(); lc != nil {
				lc.watch.removeUnder(was)
				lc.setHeldBackUnder(was)
			}
		}
	}
}
