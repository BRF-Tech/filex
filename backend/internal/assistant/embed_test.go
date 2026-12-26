package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Both drivers ask the way their API documents it and answer the vectors in
// the order of the texts, whatever order they came in.
func TestEmbed(t *testing.T) {
	for _, c := range []struct {
		kind   Kind
		path   string
		answer string
	}{
		{KindOpenAI, "/embeddings", `{"data":[{"index":1,"embedding":[0,1]},{"index":0,"embedding":[1,0]}]}`},
		{KindOllama, "/api/embed", `{"embeddings":[[1,0],[0,1]]}`},
	} {
		t.Run(string(c.kind), func(t *testing.T) {
			var path, auth string
			var body struct {
				Model string   `json:"model"`
				Input []string `json:"input"`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path, auth = r.URL.Path, r.Header.Get("Authorization")
				_ = json.NewDecoder(r.Body).Decode(&body)
				_, _ = io.WriteString(w, c.answer)
			}))
			defer srv.Close()
			e, err := NewEmbedder(c.kind, srv.URL, "k", srv.Client())
			require.NoError(t, err)
			vecs, err := e.Embed(context.Background(), "m", []string{"a", "b"})
			require.NoError(t, err)
			assert.Equal(t, [][]float32{{1, 0}, {0, 1}}, vecs)
			assert.Equal(t, c.path, path)
			assert.Equal(t, "m", body.Model)
			assert.Equal(t, []string{"a", "b"}, body.Input)
			if c.kind == KindOpenAI {
				assert.Equal(t, "Bearer k", auth)
			}
		})
	}
}

// An answer that does not say which vector is whose is refused: stored, a
// file would be found by another file's text.
func TestEmbedRefusesAnAnswerItCannotTrust(t *testing.T) {
	for name, answer := range map[string]string{
		"one short":        `{"data":[{"index":0,"embedding":[1,0]}]}`,
		"twice the same":   `{"data":[{"index":0,"embedding":[1,0]},{"index":0,"embedding":[1,0]}]}`,
		"an index too far": `{"data":[{"index":0,"embedding":[1,0]},{"index":7,"embedding":[1,0]}]}`,
		"two lengths":      `{"data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[1]}]}`,
		"empty":            `{"data":[{"index":0,"embedding":[]},{"index":1,"embedding":[]}]}`,
		"not JSON":         `<html>login</html>`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, answer)
			}))
			defer srv.Close()
			e, err := NewEmbedder(KindOpenAI, srv.URL, "", srv.Client())
			require.NoError(t, err)
			_, err = e.Embed(context.Background(), "m", []string{"a", "b"})
			var perr *ProviderError
			require.True(t, errors.As(err, &perr), "%v", err)
		})
	}
	_, err := NewEmbedder(KindAnthropic, "", "k", nil)
	require.Error(t, err, "it has no embeddings call")
}

// A provider's words are cut and carry no key, also when the cut would have
// gone through it.
func TestAProvidersWordsAreShort(t *testing.T) {
	const key = "sk-0123456789abcdef"
	words := strings.Repeat("ş", saidMax-5) + key + strings.Repeat("x", 5000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": words}})
	}))
	defer srv.Close()
	e, err := NewEmbedder(KindOpenAI, srv.URL, key, srv.Client())
	require.NoError(t, err)
	_, err = e.Embed(context.Background(), "m", []string{"a"})
	var perr *ProviderError
	require.ErrorAs(t, err, &perr)
	assert.LessOrEqual(t, utf8.RuneCountInString(perr.Message), saidMax+1)
	assert.NotContains(t, perr.Message, "sk-0")
}
