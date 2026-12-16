package ops

import "testing"

func TestPathOrderMeets(t *testing.T) {
	row := func(id int64, status, kind string, storageID, dest int64, sources []string, to string) queuedPaths {
		op := Op{Kind: kind, StorageID: storageID, DestStorageID: dest}
		return queuedPaths{id: id, status: status, transfer: op.IsTransfer(), paths: touchesOf(kind, storageID, dest, sources, to)}
	}
	move := row(5, StatusRunning, OpMove, 1, 2, []string{"docs/2024"}, "archive/")
	copyTree := row(5, StatusRunning, OpCopy, 1, 2, []string{"docs"}, "/")
	cases := []struct {
		name string
		o, c queuedPaths
		want bool
	}{
		{"delete of the folder being moved", move, row(9, StatusPending, OpDelete, 1, 0, []string{"docs/2024"}, ""), true},
		{"delete of a file inside it", move, row(9, StatusPending, OpDelete, 1, 0, []string{"docs/2024/a.pdf"}, ""), true},
		{"delete of its parent", move, row(9, StatusPending, OpDelete, 1, 0, []string{"docs"}, ""), true},
		{"rename onto its landing place", move, row(9, StatusPending, OpRename, 2, 0, []string{"archive/x"}, "archive/2024"), true},
		{"a sibling with a common prefix", move, row(9, StatusPending, OpDelete, 1, 0, []string{"docs/2024-old"}, ""), false},
		{"the same path on another storage", move, row(9, StatusPending, OpDelete, 3, 0, []string{"docs/2024"}, ""), false},
		{"a same-storage copy reading what a copy reads", copyTree, row(9, StatusPending, OpCopy, 1, 0, []string{"docs/a"}, "elsewhere/"), false},
		{"a same-storage copy into what a copy reads", copyTree, row(9, StatusPending, OpCopy, 1, 0, []string{"x"}, "docs/"), true},
		{"a pending row queued after the candidate", row(12, StatusPending, OpMove, 1, 2, []string{"docs"}, "/"), row(9, StatusPending, OpDelete, 1, 0, []string{"docs"}, ""), false},
		{"a pending row queued before it", row(7, StatusPending, OpMove, 1, 2, []string{"docs"}, "/"), row(9, StatusPending, OpDelete, 1, 0, []string{"docs"}, ""), true},
		{"a running retry with an older id", row(12, StatusRunning, OpMove, 1, 2, []string{"docs"}, "/"), row(9, StatusPending, OpDelete, 1, 0, []string{"docs"}, ""), true},
	}
	for _, tc := range cases {
		if got := tc.o.holdsBack(tc.c); got != tc.want {
			t.Errorf("%s: holdsBack = %v, want %v", tc.name, got, tc.want)
		}
	}
}
