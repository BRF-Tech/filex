package handlers

import (
	"context"
	"encoding/json"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
)

// The size and the date a row tells about something its reader cannot open
// whole (GitHub #149, task #399).
//
// On an RBAC storage the explorer lists the folders on the way to a grant
// (acl.Set.CanSee) so a person can walk to what they hold. A folder row's
// recorded size is the total of everything in it, and its recorded date the
// newest change anywhere in it (sync.RecomputeFolderSizes), the folders they
// were never shown included: printed as they are, they told somebody granted
// /Projects/Acme how big all of /Projects is and when anything in it last
// changed. Such a row carries what the reader CAN open below it instead,
// acl.Resolver.OpenableUnder: the rule the drive usage card follows for the
// storage root (quota_storages.go), the same parts counted the same way. A
// row whose part could not be counted carries no size and no date at all: the
// fields are left out, so a client draws "-" rather than "0 B" or "at least
// 0", and the row itself is listed. A row with nothing of theirs below it is
// not listed at all: Starred and Recent hold ids recorded earlier, and drop
// the ones their reader may no longer see (Meta.shownTo).
//
// ⚠ Every surface that hands a person such a row asks here, so a figure the
// explorer hides cannot be read off another door: the explorer listing
// (respondIndex, whichever path built the rows), its search (vfSearch), the
// node list by parent (List), the search page (Search), the Starred / Recent
// / tagged lists (Meta.rows, and Meta.userMetaList for their order), the AI
// name search (aiOps.visibleEntries) and the MCP content search (mcpSearch),
// and every search's date and size bounds (narrowing.accepts). A row the
// reader can open keeps its own figures, and nothing changes for whoever can
// open the storage root.
//
// Done before a list is sorted or narrowed, so `sort=size`, `sort=modified`
// and a search's date bounds (narrowing.accepts) read the figures the rows
// show, never the ones they no longer show.

// scopeEntries gives the entries of a listing (projectFileNodes,
// projectDriverObjects: `type`, `path` as adapter://rel, `size`,
// `last_modified`) that set's caller cannot open whole the size and the
// newest date of what they can open below them; no date when nothing there
// has one. With nothing of theirs below, or none counted, the entry loses
// `size`, `size_partial` and `last_modified`: never the recorded figures,
// and never a 0 or an "at least 0" that is not the size. Run after
// annotateSizes, which would otherwise put a lower bound back.
func scopeEntries(ctx context.Context, res *acl.Resolver, set *acl.Set, files []map[string]any) {
	if res == nil || set == nil {
		return
	}
	var rels []string
	byRel := map[string][]map[string]any{}
	for _, e := range files {
		p, _ := e["path"].(string)
		_, rel := splitAdapterPath(p)
		rel = acl.CleanRel(rel)
		if _, seen := byRel[rel]; !seen {
			rels = append(rels, rel)
		}
		byRel[rel] = append(byRel[rel], e)
	}
	if len(rels) == 0 {
		return
	}
	got, err := res.OpenableUnder(ctx, set, rels)
	if err != nil {
		for _, rel := range rels {
			if set.Effective(rel) >= acl.LevelViewer {
				continue
			}
			for _, e := range byRel[rel] {
				withholdEntry(e)
			}
		}
		return
	}
	for rel, part := range got {
		for _, e := range byRel[rel] {
			if !part.Held {
				withholdEntry(e)
				continue
			}
			e["size"] = part.Bytes
			if part.Newest > 0 {
				e["last_modified"] = part.Newest
			} else {
				delete(e, "last_modified")
			}
		}
	}
}

// withholdEntry leaves a listing entry with no size and no date.
func withholdEntry(e map[string]any) {
	delete(e, "size")
	delete(e, "size_partial")
	delete(e, "last_modified")
}

// scopeNodes is scopeEntries for catalogue rows a surface returns as they are
// (*model.Node carries `size`, `backend_mtime`, and `db_mtime` and
// `updated_at`, which move whenever anything below a folder changes too), from
// one storage or several: setOf is the caller's set on a storage (nil: no ACL
// there). It writes the figures into the rows, which are the request's own
// copies: the size, and the newest date as all three times a client reads a
// row's date from. With no date the row carries none of them, nor
// `created_at`, so it shows no date and sorts as undated
// (listorder.NodeFields), as a listing entry without `last_modified` does.
// With nothing of theirs below, or none counted, the size is withheld too
// (model.Node.SizeWithheld: 0 for sorting, no `size` in the JSON a row
// wrapper writes through shownSize, none in a listing entry).
func scopeNodes(ctx context.Context, res *acl.Resolver, setOf func(storageID int64) *acl.Set, nodes []*model.Node) {
	if res == nil || setOf == nil {
		return
	}
	byStorage := map[int64][]*model.Node{}
	var order []int64
	for _, n := range nodes {
		if n == nil {
			continue
		}
		if _, seen := byStorage[n.StorageID]; !seen {
			order = append(order, n.StorageID)
		}
		byStorage[n.StorageID] = append(byStorage[n.StorageID], n)
	}
	for _, sid := range order {
		set := setOf(sid)
		if set == nil {
			continue
		}
		rows := byStorage[sid]
		rels := make([]string, len(rows))
		for i, n := range rows {
			rels[i] = acl.CleanRel(n.Path)
		}
		got, err := res.OpenableUnder(ctx, set, rels)
		for i, n := range rows {
			if err != nil {
				if set.Effective(rels[i]) < acl.LevelViewer {
					withholdNode(n)
				}
				continue
			}
			part, ok := got[rels[i]]
			switch {
			case !ok:
			case !part.Held:
				withholdNode(n)
			default:
				n.Size = part.Bytes
				n.SizeWithheld = false
				dateNode(n, part.Newest)
			}
		}
	}
}

// withholdNode leaves a catalogue row with no size and no date.
func withholdNode(n *model.Node) {
	n.Size = 0
	n.SizeWithheld = true
	dateNode(n, 0)
}

// shownSize is the `size` a row wrapper that embeds *model.Node (metaRow,
// searchResult, e2eNodeRow) writes instead of the node's own: a field of the
// wrapper's at depth 0, it takes the name over from the embedded one
// (encoding/json's rule for embedded fields), and with `omitzero` it is left
// out when the node's size is withheld. Every wrapper sets it to its node;
// one left unset says no size for any row, which its tests catch.
type shownSize struct{ node *model.Node }

func (s shownSize) IsZero() bool { return s.node == nil || s.node.SizeWithheld }

func (s shownSize) MarshalJSON() ([]byte, error) {
	if s.node == nil {
		return []byte("null"), nil
	}
	return json.Marshal(s.node.Size)
}

// dateNode writes newest (milliseconds, 0 = none) as the row's times; with
// none the times are zero, which the row's JSON leaves out.
func dateNode(n *model.Node, newest int64) {
	if newest <= 0 {
		n.BackendMtime = nil
		n.DBMtime = time.Time{}
		n.CreatedAt = time.Time{}
		n.UpdatedAt = time.Time{}
		return
	}
	t := time.UnixMilli(newest).UTC()
	n.BackendMtime = &t
	n.DBMtime = t
	n.UpdatedAt = t
}

// oneSet is setOf for rows of a single storage.
func oneSet(set *acl.Set) func(int64) *acl.Set {
	return func(int64) *acl.Set { return set }
}
