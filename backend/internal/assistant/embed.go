package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Embedder turns texts into vectors: what the AI search (internal/aisearch)
// asks a provider for. Anthropic has no such call, so only OpenAI's API - and
// every server that speaks it - and Ollama have one.
type Embedder interface {
	// Embed answers one vector per text, in the texts' order.
	Embed(ctx context.Context, model string, texts []string) ([][]float32, error)
	// Models lists the models the address offers, for the settings page.
	Models(ctx context.Context) ([]string, error)
}

// EmbeddingKinds is every provider with an embeddings call, in the order the
// settings page offers them.
func EmbeddingKinds() []Kind { return []Kind{KindOllama, KindOpenAI} }

// NewEmbedder builds the embeddings driver for kind at base with key.
func NewEmbedder(kind Kind, base, key string, client *http.Client) (Embedder, error) {
	if client == nil {
		client = &http.Client{Timeout: time.Minute}
	}
	if base == "" {
		base = DefaultBaseURL(kind)
	}
	t := &transport{client: client, key: key, retries: 2}
	switch kind {
	case KindOpenAI:
		return &openAI{t: t, base: base}, nil
	case KindOllama:
		return &ollama{t: t, base: base}, nil
	}
	return nil, &Invalid{Field: "provider"}
}

// maxEmbedAnswer bounds an embeddings answer: a batch of long vectors
// written as decimal numbers.
const maxEmbedAnswer = 64 << 20

// embedJSON POSTs body to url and decodes the answer into out.
func (t *transport) embedJSON(ctx context.Context, kind Kind, url string, headers map[string]string, body, out any) error {
	resp, err := t.do(ctx, kind, postJSON(url, headers, body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxEmbedAnswer)).Decode(out); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &ProviderError{Provider: kind, Message: "the answer is not the provider's JSON: " + t.redact(err.Error())}
	}
	return nil
}

// checkVectors refuses an answer that is not one vector of one length per
// text: stored, it would be compared with the wrong text.
func checkVectors(kind Kind, vecs [][]float32, want int) error {
	if len(vecs) != want {
		return &ProviderError{Provider: kind, Message: fmt.Sprintf("answered %d vectors for %d texts", len(vecs), want)}
	}
	for _, v := range vecs {
		if len(v) == 0 || len(v) != len(vecs[0]) {
			return &ProviderError{Provider: kind, Message: "answered an empty vector, or vectors of different lengths"}
		}
	}
	return nil
}

// Embed is POST {base}/embeddings.
func (o *openAI) Embed(ctx context.Context, model string, texts []string) ([][]float32, error) {
	h := o.headers()
	h["Accept"] = "application/json"
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	err := o.t.embedJSON(ctx, KindOpenAI, o.base+"/embeddings", h, map[string]any{
		"model": model, "input": texts, "encoding_format": "float",
	}, &out)
	if err != nil {
		return nil, err
	}
	vecs := make([][]float32, len(out.Data))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(vecs) || vecs[d.Index] != nil {
			return nil, &ProviderError{Provider: KindOpenAI, Message: "the vectors do not say which text each belongs to"}
		}
		vecs[d.Index] = d.Embedding
	}
	return vecs, checkVectors(KindOpenAI, vecs, len(texts))
}

// Embed is POST {base}/api/embed. A text longer than the model reads is cut
// by the server (truncate).
func (o *ollama) Embed(ctx context.Context, model string, texts []string) ([][]float32, error) {
	var out struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	err := o.t.embedJSON(ctx, KindOllama, o.base+"/api/embed", nil, map[string]any{
		"model": model, "input": texts, "truncate": true,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.Embeddings, checkVectors(KindOllama, out.Embeddings, len(texts))
}
