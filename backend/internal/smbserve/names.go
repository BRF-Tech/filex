package smbserve

import (
	"path"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

/*
	names.go

	Everything between a Windows path and a share path: splitting off stream
	names, refusing traversal, case insensitive lookup, and the private use
	characters that let Windows see Linux names it would otherwise forbid.
*/

const (
	maxPathLength    = 32767
	maxNameComponent = 255
)

// The private use characters SMB clients agree on for names Windows forbids.
var forbiddenToPrivate = map[rune]rune{
	'"':  0xF020,
	'*':  0xF021,
	':':  0xF022,
	'<':  0xF023,
	'>':  0xF024,
	'?':  0xF025,
	'\\': 0xF026,
	'|':  0xF027,
}

const (
	privateSpace  = 0xF028
	privatePeriod = 0xF029
)

var privateToForbidden = func() map[rune]rune {
	m := map[rune]rune{privateSpace: ' ', privatePeriod: '.'}
	for k, v := range forbiddenToPrivate {
		m[v] = k
	}
	return m
}()

// toWireName turns a name on disk into one Windows accepts.
func toWireName(name string) string {
	runes := []rune(name)
	for i, r := range runes {
		if p, ok := forbiddenToPrivate[r]; ok {
			runes[i] = p
		}
	}
	// Windows drops a trailing space or dot, which would make the file
	//unreachable, so they are kept through the private range too
	if n := len(runes); n > 0 {
		switch runes[n-1] {
		case ' ':
			runes[n-1] = privateSpace
		case '.':
			if name != "." && name != ".." {
				runes[n-1] = privatePeriod
			}
		}
	}
	return string(runes)
}

// fromWireName is the inverse of toWireName.
func fromWireName(name string) string {
	if !strings.ContainsFunc(name, func(r rune) bool { return r >= 0xF020 && r <= 0xF029 }) {
		return name
	}
	runes := []rune(name)
	for i, r := range runes {
		if p, ok := privateToForbidden[r]; ok {
			runes[i] = p
		}
	}
	return string(runes)
}

// mapName turns a component from the wire into the name it stands for, or
// answers false for one that is none.
//
// ⚠⚠ Checked after the private range is mapped back, never before: U+F029 is a
// dot there, so that two of them are "..", which walked out of the share in the
// code this came from, and U+F026 is a backslash.
func mapName(part string) (string, bool) {
	if len([]rune(part)) > maxNameComponent || strings.ContainsAny(part, `<>"|?*:`) {
		return "", false
	}
	name := fromWireName(part)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || !utf8.ValidString(name) {
		return "", false
	}
	return name, !strings.ContainsFunc(name, unicode.IsControl)
}

// parsePathStream validates a path from the client and returns it relative to
// the share, with the named stream of the last component: "" for the file
// itself, which ":" and "::$DATA" name too. Stream syntax is resolved here, so
// nothing past this point sees a colon that Windows meant as a separator.
func parsePathStream(name string) (string, string, uint32) {
	if len(name) > maxPathLength {
		return "", "", wire.StatusObjectNameInvalid
	}
	name = strings.TrimPrefix(name, `\`)
	if name == "" {
		return "", "", wire.StatusOK
	}
	stream := ""

	parts := strings.Split(name, `\`)
	out := make([]string, 0, len(parts))
	for i, part := range parts {
		if part == "" {
			// A trailing separator names the same folder, others are malformed
			if i == len(parts)-1 {
				continue
			}
			return "", "", wire.StatusObjectNameInvalid
		}

		//name:stream:type, where the type can only be the data type
		if colon := strings.IndexByte(part, ':'); colon >= 0 {
			if i != len(parts)-1 {
				return "", "", wire.StatusObjectNameInvalid
			}
			spec := part[colon+1:]
			part = part[:colon]
			streamName, kind := spec, ""
			if j := strings.IndexByte(spec, ':'); j >= 0 {
				streamName, kind = spec[:j], strings.ToUpper(spec[j+1:])
			}
			if kind != "" && kind != "$DATA" {
				return "", "", wire.StatusObjectNameInvalid
			}
			if streamName != "" {
				// macOS sends the colons of extended attribute names in
				// the private range, so they arrive as colons here
				var ok bool
				if stream, ok = mapName(streamName); !ok {
					return "", "", wire.StatusObjectNameInvalid
				}
			}
			if part == "" {
				continue
			}
		}

		name, ok := mapName(part)
		if !ok {
			return "", "", wire.StatusObjectNameInvalid
		}
		out = append(out, name)
	}
	return strings.Join(out, "/"), stream, wire.StatusOK
}

func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// resolved is the outcome of a path lookup.
type resolved struct {
	path         string
	info         FileInfo
	exists       bool
	parentExists bool
}

// nameCache remembers folder listings for a moment, so that the lookups Windows
// repeats for files that do not exist, such as desktop.ini, do not read a large
// folder every time. A hit only gives the spelling: the file is then checked on
// disk, so a stale entry can never return wrong data, and writes through this
// server invalidate the folder at once.
type nameCache struct {
	mu      sync.Mutex
	folders map[string]*cachedFolder
}

type cachedFolder struct {
	loaded time.Time
	names  map[string]string // Folded name to real name
}

const (
	nameCacheTTL     = 2 * time.Second
	nameCacheFolders = 1024
)

func newNameCache() *nameCache {
	return &nameCache{folders: map[string]*cachedFolder{}}
}

// find returns the real spelling of name in dir.
func (n *nameCache) find(s Share, dir, name string) (string, bool, error) {
	key := fileKey(dir)
	folded := localname.Lower(name)

	n.mu.Lock()
	folder := n.folders[key]
	if folder != nil && time.Since(folder.loaded) < nameCacheTTL {
		real, ok := folder.names[folded]
		n.mu.Unlock()
		return real, ok, nil
	}
	n.mu.Unlock()

	entries, err := s.ReadDir(dir)
	if err != nil {
		return "", false, err
	}
	folder = &cachedFolder{loaded: time.Now(), names: make(map[string]string, len(entries))}
	for _, e := range entries {
		folder.names[localname.Lower(e.Name)] = e.Name
	}

	n.mu.Lock()
	if len(n.folders) >= nameCacheFolders {
		n.folders = map[string]*cachedFolder{}
	}
	n.folders[key] = folder
	n.mu.Unlock()

	real, ok := folder.names[folded]
	return real, ok, nil
}

// forget drops a folder after something in it changed.
func (n *nameCache) forget(dir string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.folders, fileKey(dir))
}

// forgetBelow drops the folder p is in, p, and everything below it.
func (n *nameCache) forgetBelow(p string) {
	key := fileKey(p)
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.folders, fileKey(dirName(p)))
	for dir := range n.folders {
		if key == "" || dir == key || strings.HasPrefix(dir, key+"/") {
			delete(n.folders, dir)
		}
	}
}

// resolve looks a path up the way NTFS does, ignoring case. The exact name is
// tried first, so only a miss goes to the name cache.
func resolve(s Share, names *nameCache, rel string) (resolved, error) {
	info, err := s.Stat(rel)
	if err == nil {
		return resolved{path: rel, info: info, exists: true, parentExists: true}, nil
	}
	if !isMissing(err) {
		return resolved{}, err
	}
	if rel == "" {
		return resolved{}, err
	}

	parts := strings.Split(rel, "/")
	current := ""
	for i, part := range parts {
		last := i == len(parts)-1
		next := joinPath(current, part)
		info, err := s.Stat(next)
		if err != nil {
			if !isMissing(err) {
				return resolved{}, err
			}
			real, found, err := names.find(s, current, part)
			if err != nil {
				if isMissing(err) {
					return resolved{path: rel}, nil
				}
				return resolved{}, err
			}
			if found {
				next = joinPath(current, real)
				info, err = s.Stat(next)
				if err != nil && !isMissing(err) {
					return resolved{}, err
				}
				found = err == nil
			}
			if !found {
				if last {
					return resolved{path: joinPath(current, part), parentExists: true}, nil
				}
				return resolved{path: rel}, nil
			}
		}
		if !last && !info.IsDir {
			return resolved{path: rel}, nil
		}
		current = next
		if last {
			return resolved{path: current, info: info, exists: true, parentExists: true}, nil
		}
	}
	return resolved{path: rel}, nil
}

// fileKey identifies a file in the shared table. It folds case, so one file
// reached by two spellings on a case insensitive storage stays one entry. On a
// case sensitive one two names differing only in case then share a row, which
// can only make share modes stricter than needed.
func fileKey(p string) string { return localname.Lower(p) }

func baseName(p string) string {
	if p == "" {
		return ""
	}
	return path.Base(p)
}

func dirName(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return ""
	}
	return p[:i]
}

// matchPattern is the wildcard matching of FsRtlIsNameInExpression. Beyond
// * and ?, Windows rewrites patterns into the DOS forms: < is DOS_STAR, > is
// DOS_QM and " is DOS_DOT.
//
// ⚠ It follows every place in the name the pattern so far can have come to, all
// at once. Trying them one after the other takes time that doubles with every
// star.
func matchPattern(pattern, name string) bool {
	if pattern == "" || pattern == "*" || pattern == "*.*" {
		return true
	}
	p, n := []rune(localname.Lower(pattern)), []rune(localname.Lower(name))
	lastDot := -1
	for i, r := range n {
		if r == '.' {
			lastDot = i
		}
	}
	at := make([]bool, len(n)+1) // at[i]: the pattern so far can have used n[:i]
	next := make([]bool, len(n)+1)
	at[0] = true
	for _, r := range p {
		clear(next)
		switch r {
		case '*':
			reached := false
			for i := range at {
				reached = reached || at[i]
				next[i] = reached
			}
		case '<':
			// Up to and including the last dot, or everything when there is none
			for i := range at {
				if !at[i] {
					continue
				}
				end := len(n)
				if i <= lastDot {
					end = lastDot + 1
				}
				for j := i; j <= end; j++ {
					next[j] = true
				}
			}
		case '>':
			// One character, or nothing at a dot or the end
			for i := range at {
				if at[i] && i < len(n) && n[i] != '.' {
					next[i+1] = true
				} else if at[i] {
					next[i] = true
				}
			}
		case '"':
			// A dot, or the end
			for i := range at {
				if at[i] && i == len(n) {
					next[i] = true
				} else if at[i] && n[i] == '.' {
					next[i+1] = true
				}
			}
		default:
			for i, c := range n {
				if at[i] && (r == '?' || r == c) {
					next[i+1] = true
				}
			}
		}
		at, next = next, at
	}
	return at[len(n)]
}

func hasWildcard(pattern string) bool {
	return strings.ContainsAny(pattern, `*?<>"`)
}
