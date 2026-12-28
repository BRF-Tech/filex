package dav

// The saves of testdata/windows_saves.txt, request by request with the
// headers they had (task #632): nothing is refused of a save nobody refuses,
// and whichever request is refused, the document is there, whole.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/writehook"
)

type recorded struct {
	method, name string
	bytes        int
	to, over     string
	held         string // the If header's lock
	granted      string
	unlocks      string
	missing      bool // it was answered 404
}

func recordedSaves(t *testing.T) map[string][]recorded {
	t.Helper()
	b, err := os.ReadFile("testdata/windows_saves.txt")
	require.NoError(t, err)
	saves, at := map[string][]recorded{}, ""
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if name, ok := strings.CutPrefix(line, "== "); ok {
			at = name
			continue
		}
		f := strings.Fields(line)
		r := recorded{method: f[0], name: f[1]}
		r.bytes, err = strconv.Atoi(f[2])
		require.NoError(t, err)
		for _, kv := range f[3:] {
			switch k, v, _ := strings.Cut(kv, "="); k {
			case "to":
				r.to = v
			case "overwrite":
				r.over = v
			case "if":
				r.held = v
			case "granted":
				r.granted = v
			case "lock":
				r.unlocks = v
			case "status":
				r.missing = v == "404"
			}
		}
		saves[at] = append(saves[at], r)
	}
	require.Len(t, saves, 7)
	return saves
}

// replay sends one recorded save into the folder dir.
type replay struct {
	d     *winDrive
	dir   string
	locks map[string]string
	n     int
	sent  []string // the contents, in the order they were sent
}

func (s *replay) path(name string) string {
	return "/dav/depo/" + s.dir + "/" + url.PathEscape(strings.Replace(name, "report", doc, 1))
}

func (s *replay) send(r recorded) int {
	hdr, body := map[string]string{}, ""
	switch r.method {
	case http.MethodPut:
		if r.bytes > 0 {
			s.n++
			body = fmt.Sprintf("%s (%d)", newReport, s.n)
			s.sent = append(s.sent, body)
		}
	case "PROPPATCH":
		body = timesBody
	case "LOCK":
		body = lockBody
		hdr["Timeout"] = "Second-3600"
	case "UNLOCK":
		hdr["Lock-Token"] = s.locks[r.unlocks]
	case "PROPFIND":
		hdr["Depth"] = "0"
	case "MOVE":
		hdr["Destination"], hdr["Overwrite"] = s.path(r.to), r.over
	}
	if r.held != "" {
		hdr["If"] = "(" + s.locks[r.held] + ")"
	}
	resp := s.d.ha.req(s.d.t, r.method, s.path(r.name), permUser, permPass, body, hdr)
	if r.granted != "" {
		if s.locks[r.granted] = resp.Header.Get("Lock-Token"); s.locks[r.granted] == "" {
			s.locks[r.granted] = "<opaquelocktoken:none>"
		}
	}
	return resp.StatusCode
}

func (d *winDrive) replay(dir string, there bool) *replay {
	d.t.Helper()
	require.NoError(d.t, d.q.SetQuota(context.Background(), d.uid, 0))
	require.Equal(d.t, 201, d.do("MKCOL", dir, "", nil))
	if there {
		// Somebody else's: one this person had made a moment ago would itself be
		// a new copy (protocolsync, saving by replacement).
		d.ha.officePut(d.t, dir+"/"+doc, oldReport)
	}
	return &replay{d: d, dir: dir, locks: map[string]string{}}
}

func (s *replay) document() string {
	b, err := os.ReadFile(filepath.Join(s.d.root, s.dir, doc))
	if err != nil {
		return "(nothing)"
	}
	return string(b)
}

const copiedNew = "copied, a new file"

func TestRecordedSaves_NothingRefused(t *testing.T) {
	for name, save := range recordedSaves(t) {
		t.Run(name, func(t *testing.T) {
			d := newWinDrive(t)
			s := d.replay("w", name != copiedNew)
			want := []string{oldReport}
			if name == copiedNew {
				want = []string{}
			}
			var last string
			for i, r := range save {
				status := s.send(r)
				if r.missing {
					assert.Equal(t, 404, status, "%d %s %s", i, r.method, r.name)
				} else {
					assert.Less(t, status, 400, "%d %s %s", i, r.method, r.name)
				}
				if r.method == http.MethodPut && r.bytes > 1000 || (name == copiedNew && r.bytes == 6) {
					if last != "" {
						want = append(want, last)
					}
					last = s.sent[len(s.sent)-1]
				}
			}
			assert.Equal(t, last, s.document())
			assert.Equal(t, want, d.ha.versionBodies(t, d.st, "w/"+doc))
			for _, tr := range d.ha.h.traces.m[saver{d.uid, d.st.ID}] {
				assert.True(t, tr.backAt.IsZero(), "a document was put back")
				assert.Nil(t, tr.refused)
			}
			// What the person does next with the document is theirs to do.
			for _, l := range s.locks {
				d.do("UNLOCK", "w/"+doc, "", map[string]string{"Lock-Token": l})
			}
			assert.Less(t, d.move("w/"+doc, "w/mine.docx"), 300)
			assert.Less(t, d.move("w/mine.docx", "w/"+doc), 300)
			assert.Equal(t, 204, d.do(http.MethodDelete, "w/"+doc, "", nil))
		})
	}
}

// What Windows does after the refusal of a content, by its own log: nothing,
// the PUT three times more (403), an empty PUT (403, when the program had
// asked for the content to be written), or a DELETE (a copy).
var windowsGoesOn = map[string]func(r recorded) []recorded{
	"nothing": func(recorded) []recorded { return nil },
	"again":   func(r recorded) []recorded { return []recorded{r, r, r} },
	"empties": func(r recorded) []recorded { r.bytes = 0; return []recorded{r} },
	"deletes": func(r recorded) []recorded { r.bytes, r.method = 0, http.MethodDelete; return []recorded{r} },
}

// A content is refused in every way, any other step in one of them, by turns:
// they differ in what the refusal says, and all of them took two minutes.
func TestRecordedSaves_ARefusalAtAnyRequest(t *testing.T) {
	if raceDetector {
		t.Skip("one request after the other, and half an hour with the race detector")
	}
	for name, save := range recordedSaves(t) {
		if name == copiedNew {
			continue
		}
		t.Run(name, func(t *testing.T) {
			d := newWinDrive(t)
			n := 0
			refusals := d.refusals()
			for turn, why := range slices.Sorted(maps.Keys(refusals)) {
				refuse := refusals[why]
				for i, at := range save {
					content := at.method == http.MethodPut && at.bytes > 0
					for how, next := range windowsGoesOn {
						if !content && (how != "nothing" || i%len(refusals) != turn) {
							continue
						}
						for _, stops := range []bool{false, true} {
							if stops && (at.method == "PROPFIND" || at.method == http.MethodHead || at.method == http.MethodGet) {
								continue // no step of the save was refused
							}
							if how == "deletes" && !stops {
								continue // a copy says that it failed
							}
							n++
							s := d.replay(fmt.Sprintf("r%04d", n), true)
							for j, r := range save {
								if j != i {
									s.send(r)
									continue
								}
								end := refuse()
								status := s.send(r)
								if how == "again" {
									for _, r := range next(r) {
										s.send(r)
									}
								}
								end()
								if status >= 400 && how != "again" {
									for _, r := range next(r) {
										s.send(r)
									}
								}
								if stops && status >= 400 {
									break
								}
							}
							assert.Contains(t, append([]string{oldReport}, s.sent...), s.document(),
								"request %d, %s %s (%d bytes), refused (%s); Windows: %s; the program stops: %v", i, at.method, at.name, at.bytes, why, how, stops)
						}
					}
				}
			}
			t.Logf("%d saves", n)
		})
	}
}

// Answered 403, Windows sends an empty PUT with the same lock: the document it
// was to write over was empty then, and no request had failed. With no lock
// (a program that lets others write the file too), likewise.
func TestTheEmptyPutAfterARefusedContent_DoesNotEmptyTheDocument(t *testing.T) {
	for name, emptied := range map[string]bool{"written over": false, "emptied first": true} {
		for how, locked := range map[string]bool{"locked": true, "not locked": false} {
			t.Run(name+", "+how, func(t *testing.T) {
				d := newWinDrive(t)
				var held map[string]string
				if locked {
					_, held = d.lock(doc)
				}
				if emptied {
					require.Less(t, d.do(http.MethodPut, doc, "", held), 300)
				}
				d.room(30)
				require.Equal(t, 507, d.do(http.MethodPut, doc, newReport, held))
				status, text := d.ask(http.MethodPut, doc, "", held)
				assert.Equal(t, 507, status)
				assert.Equal(t, 1, strings.Count(text, "was refused"), text)
				d.do("PROPPATCH", doc, timesBody, held)
				if locked {
					d.unlock(doc, held)
				}
				d.unharmed(name)
				// Room made, the next save goes through, whichever way it is sent.
				require.NoError(t, d.q.SetQuota(context.Background(), d.uid, 0))
				_, held = d.lock(doc)
				require.Less(t, d.do(http.MethodPut, doc, "", held), 300)
				require.Less(t, d.do(http.MethodPut, doc, newReport, held), 300)
			})
		}
	}
}

// Somebody else's save that has the file's turn while the document is about to
// be put back is not replaced by it.
func TestPuttingBack_LeavesAnotherPersonsSaveAlone(t *testing.T) {
	const theirs = "what somebody else saved meanwhile"
	for name, before := range map[string]func(d *winDrive) map[string]string{
		"emptied": func(d *winDrive) map[string]string {
			_, held := d.lock(doc)
			require.Less(d.t, d.do(http.MethodPut, doc, "", held), 300)
			return held
		},
		"moved aside": func(d *winDrive) map[string]string {
			require.Equal(d.t, 201, d.move(doc, "o.tmp"))
			return nil
		},
		"moved aside, a new one begun": func(d *winDrive) map[string]string {
			require.Equal(d.t, 201, d.move(doc, "o.tmp"))
			held, _ := d.create(doc)
			return held
		},
		"in the trash": func(d *winDrive) map[string]string {
			require.Equal(d.t, 204, d.do(http.MethodDelete, doc, "", nil))
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newWinDrive(t)
			held := before(d)
			d.room(30)
			done, err := writehook.Turn(context.Background(), d.st.ID, doc)
			require.NoError(t, err)
			status := make(chan int, 1)
			go func() { status <- d.do(http.MethodPut, doc, newReport, held) }()
			time.Sleep(500 * time.Millisecond) // it waits for the turn: nothing says so
			assert.NoError(t, os.WriteFile(filepath.Join(d.root, doc), []byte(theirs), 0o644))
			done()
			assert.Equal(t, 507, <-status)
			b, err := os.ReadFile(filepath.Join(d.root, doc))
			require.NoError(t, err)
			assert.Equal(t, theirs, string(b))
		})
	}
}
