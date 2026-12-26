package aisearch

import (
	"context"
	"crypto/sha256"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/model"
)

const (
	// candidatePage is how many files are judged at a time, vectorPage how
	// many files' vectors are read at a time.
	candidatePage = 1000
	vectorPage    = 200
	// nearEnough is how close to the best match a file must be to be one: a
	// model puts EVERY file somewhere, and a list that ends with the least
	// related file on the server is not an answer. Relative, because what
	// counts as close differs from model to model.
	nearEnough = 0.75
	// farOff is a similarity no model gives two texts that have to do with
	// each other: when nothing is about the question, the best of the rest is
	// not an answer either.
	farOff = 0.15
	// A question asked again may be asked this many times as often as a new
	// one, and at least repeatsLeast times a minute.
	repeatsFactor = 10
	repeatsLeast  = 60
	// snippetRunes is how much of the matching passage a result shows.
	snippetRunes = 220
)

// Gate is who is asking, as the handler that knows them decided it: the
// storages they may look in, and whether they may be shown a file. Both are
// asked BEFORE a vector is read.
type Gate struct {
	Storages []int64
	Sees     func(*model.Node) bool
}

// Match is a file the question is about, with its closest passage.
type Match struct {
	Node       *model.Node
	Score      float64
	start, end int
}

// ErrBusy refuses a person who asked more than the minute allows.
type ErrBusy struct{ Retry time.Duration }

func (e *ErrBusy) Error() string { return "too many requests in a minute" }

// Search answers the files g lets through that are closest to question, the
// closest first, at most limit; more reports that others were close enough.
// person is counted against RequestsPerMinute when the provider is asked, and
// against a wider limit when the question is still remembered. Only
// the question is sent to it.
func (s *Service) Search(ctx context.Context, l Loaded, person int64, question string, g Gate, limit int) (found []Match, more bool, err error) {
	// Nothing they may look at: the question stays here.
	if len(g.Storages) == 0 {
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, l.Timeout())
	defer cancel()
	q, known := s.asks.get(l.Profile(), question, s.now())
	// A question already answered costs the provider nothing, but the index is
	// read for it all the same: a limit of its own, wide enough for a list that
	// is loaded again.
	count, most := &s.asked, l.RequestsPerMinute
	if known {
		count, most = &s.repeated, max(repeatsLeast, repeatsFactor*l.RequestsPerMinute)
	}
	if ok, retry := count.Allow(person, most); !ok {
		return nil, false, &ErrBusy{Retry: retry}
	}
	if !known {
		vecs, err := s.embed(ctx, l, []string{forQuery(l.EmbedModel, question)}, l.Timeout())
		if err != nil {
			return nil, false, err
		}
		q = quantise(vecs[0])
		s.asks.put(l.Profile(), question, q, s.now())
	}
	if q == nil {
		return nil, false, nil
	}
	// Only now: a slow provider must not hold a place.
	release, err := s.places.take(ctx, person)
	if err != nil {
		return nil, false, err
	}
	defer release()
	return s.rank(ctx, l.Profile(), [][]byte{q}, g, limit)
}

// asked questions are remembered this long, and this many of them: a list on
// the screen is loaded again whenever a file in it changes, and that is not a
// new question.
const (
	askedFor = 10 * time.Minute
	askedMax = 256
)

// askedVectors is the vectors of the questions just asked. In memory only, by
// a hash of the words; what a person finds with one is still decided by what
// they may see, at every search.
type askedVectors struct {
	mu   sync.Mutex
	rows map[[32]byte]askedVector
}

type askedVector struct {
	vec []byte
	at  time.Time
}

func askedKey(profile, question string) [32]byte {
	return sha256.Sum256([]byte(profile + "\x00" + question))
}

func (a *askedVectors) get(profile, question string, now time.Time) ([]byte, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	row, ok := a.rows[askedKey(profile, question)]
	if !ok || now.Sub(row.at) > askedFor {
		return nil, false
	}
	return row.vec, true
}

func (a *askedVectors) put(profile, question string, vec []byte, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, row := range a.rows {
		if now.Sub(row.at) > askedFor {
			delete(a.rows, k)
		}
	}
	if a.rows == nil || len(a.rows) >= askedMax {
		a.rows = map[[32]byte]askedVector{}
	}
	a.rows[askedKey(profile, question)] = askedVector{vec: vec, at: now}
}

// forget drops them all: the settings changed.
func (a *askedVectors) forget() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rows = nil
}

// Similar answers the files g lets through that are closest to n, itself left
// out. Nothing is sent to anybody: n's own vectors are the question. None
// when n is not indexed.
func (s *Service) Similar(ctx context.Context, l Loaded, person int64, n *model.Node, g Gate, limit int) ([]Match, error) {
	doc, err := s.store.GetAIDocument(ctx, n.ID)
	if err != nil || doc == nil || doc.Profile != l.Profile() {
		return nil, err
	}
	own, err := s.store.ListAIVectors(ctx, []int64{n.ID})
	if err != nil || len(own) == 0 {
		return nil, err
	}
	release, err := s.places.take(ctx, person)
	if err != nil {
		return nil, err
	}
	defer release()
	// The start of a file says what it is; every passage against every
	// passage would cost their product.
	var q [][]byte
	for _, v := range own[:min(len(own), 3)] {
		q = append(q, v.Vec)
	}
	sees := g.Sees
	g.Sees = func(o *model.Node) bool { return o.ID != n.ID && sees(o) }
	found, _, err := s.rank(ctx, doc.Profile, q, g, limit)
	return found, err
}

// rank compares q with the vectors of every file g lets through. A file is as
// close as its closest passage.
func (s *Service) rank(ctx context.Context, profile string, q [][]byte, g Gate, limit int) ([]Match, bool, error) {
	var all []Match
	for after := int64(0); ; {
		page, err := s.store.ListAICandidates(ctx, profile, g.Storages, after, candidatePage)
		if err != nil {
			return nil, false, err
		}
		if len(page) == 0 {
			break
		}
		after = page[len(page)-1].ID
		allowed := page[:0]
		for _, n := range page {
			if g.Sees(n) {
				allowed = append(allowed, n)
			}
		}
		for from := 0; from < len(allowed); from += vectorPage {
			part := allowed[from:min(from+vectorPage, len(allowed))]
			ids := make([]int64, len(part))
			best := make(map[int64]*Match, len(part))
			for i, n := range part {
				ids[i] = n.ID
				best[n.ID] = &Match{Node: n}
			}
			vecs, err := s.store.ListAIVectors(ctx, ids)
			if err != nil {
				return nil, false, err
			}
			for _, v := range vecs {
				m := best[v.NodeID]
				if m == nil {
					continue
				}
				for _, one := range q {
					if score, ok := similarity(one, v.Vec); ok && score > m.Score {
						m.Score, m.start, m.end = score, v.Start, v.End
					}
				}
			}
			for _, n := range part {
				if m := best[n.ID]; m.Score > farOff {
					all = append(all, *m)
				}
			}
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Score != all[j].Score {
			return all[i].Score > all[j].Score
		}
		return all[i].Node.ID < all[j].Node.ID
	})
	// Encrypted since it was indexed: out, before the best match is measured
	// by. Asked from the top down, of those that could be answered with.
	out := make([]Match, 0, min(limit, len(all)))
	for _, m := range all {
		if len(out) > 0 && m.Score < out[0].Score*nearEnough {
			break
		}
		if !s.Allowed(ctx, m.Node) {
			continue
		}
		if len(out) == limit {
			return out, true, nil
		}
		out = append(out, m)
	}
	return out, false, ctx.Err()
}

// Snippet is the start of the passage m matched by, from the text filex holds
// of the file.
func (s *Service) Snippet(ctx context.Context, m Match) string {
	text := s.Text(ctx, m.Node)
	if m.start < 0 || m.end > len(text) || m.start >= m.end {
		return ""
	}
	// Bytes, wide enough for the characters wanted with the white space that
	// is about to go.
	part := text[m.start:min(m.end, m.start+snippetRunes*8)]
	out := strings.Join(strings.Fields(strings.ToValidUTF8(part, "")), " ")
	if utf8.RuneCountInString(out) <= snippetRunes {
		return out
	}
	cut := string([]rune(out)[:snippetRunes])
	if i := strings.LastIndexByte(cut, ' '); i > len(cut)/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

// ── the connection test ─────────────────────────────────────────────────────

// TestResult is what the settings page's test found.
type TestResult struct {
	// Models are the models the address offers (empty when it lists none).
	Models []string
	// EmbedErr and TagErr are what each model's try ended with; nil when it
	// worked, or was not tried (no model chosen).
	EmbedErr, TagErr error
	// Dimensions is the length of the vectors the model makes.
	Dimensions int
}

// Test asks the provider for its models, one vector and one word, with values
// that need not be saved. Nothing of anybody's files is sent.
func (s *Service) Test(ctx context.Context, l Loaded) TestResult {
	ctx, cancel := context.WithTimeout(ctx, 2*l.Timeout())
	defer cancel()
	out := TestResult{Models: []string{}}
	e, err := assistant.NewEmbedder(l.Provider, l.EffectiveBaseURL(), l.Key, l.client(l.Timeout()))
	if err != nil {
		out.EmbedErr = err
		return out
	}
	models, merr := e.Models(ctx)
	if merr == nil && models != nil {
		out.Models = models
	}
	if l.EmbedModel == "" && l.TagModel == "" {
		out.EmbedErr = merr
		return out
	}
	if l.EmbedModel != "" {
		vecs, err := s.embed(ctx, l, []string{"connection test"}, l.Timeout())
		if out.EmbedErr = err; err == nil {
			out.Dimensions = len(vecs[0])
		}
	}
	if l.TagModel != "" {
		_, out.TagErr = s.AskTags(ctx, l, "invoice.txt", "Invoice for March. Total: 100.", nil)
	}
	return out
}
