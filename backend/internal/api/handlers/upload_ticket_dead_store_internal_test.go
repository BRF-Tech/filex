package handlers

// Task #382, from fm.example.com on 2026-11-30: Hetzner's object storage took
// requests and did not answer them. A work MCP agent asked for upload tickets
// and got "server error" eight times: its client gives up after 20 s, and each
// mint ran 19.99 s - two stats of the destination, 10 s each, both failing
// open - and then minted anyway and logged 200 to a client long gone. The
// agent surface's downloads from the same store answered 500, 55 times in two
// days, which reads as "your request was wrong".
//
// The store here is the same thing on a real socket: the real S3 driver
// against an HTTP server that takes every request and never answers it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	s3drv "github.com/brf-tech/filex/backend/internal/storage/drivers/s3"
	"github.com/brf-tech/filex/backend/internal/storage/stall"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// hungS3 is an S3 endpoint that accepts every request and never answers it:
// the connection is up, the answer never comes. It counts what reached it,
// so a test can tell the store was asked at all.
func hungS3(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	release := make(chan struct{})
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	return srv.URL, &asked
}

// hungStore is an agent surface over one S3 storage named "s3-test" on a
// store that never answers, with the ticket store, the ACL resolver and an
// administrator as production wires them. settings are the storage's own
// retry settings on top of the driver's defaults.
type hungStore struct {
	ops     *aiOps
	tickets *uploadTicketStore
	ctx     context.Context // carries the minter
	asked   *atomic.Int64
}

func newHungStore(t *testing.T, settings map[string]any) hungStore {
	t.Helper()
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	endpoint, asked := hungS3(t)
	cfg := map[string]any{
		"bucket":     "b",
		"prefix":     "fx",
		"endpoint":   endpoint,
		"access_key": "fake",
		"secret_key": "fake",
	}
	for k, v := range settings {
		cfg[k] = v
	}
	drv := &s3drv.Driver{}
	require.NoError(t, drv.Init(ctx, cfg))
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "s3-test", Driver: "s3", MountPath: "/s3", Enabled: true, ConfigJSON: raw})
	require.NoError(t, err)

	a := newAIOps(store, func(id int64) (storage.Driver, error) {
		require.Equal(t, st.ID, id)
		return drv, nil
	}, nil, "http://test.local")
	a.acl = acl.New(store)
	tickets := NewUploadTicketStore()
	a.tickets = tickets

	uid := dbtest.SeedUserWithRole(t, store, "agent@test.local", "AgentPass!1", model.RoleAdmin)
	u, err := store.GetUser(ctx, uid)
	require.NoError(t, err)
	return hungStore{ops: a, tickets: tickets, ctx: auth.WithUser(ctx, u), asked: asked}
}

func (h hungStore) minted() int {
	h.tickets.mu.Lock()
	defer h.tickets.mu.Unlock()
	return len(h.tickets.m)
}

func (h hungStore) mintRequest(t *testing.T, ctx context.Context) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]any{"path": "s3-test://reports/big.xlsx"})
	require.NoError(t, err)
	return httptest.NewRequest(http.MethodPost, "/api/ai/upload/ticket", bytes.NewReader(body)).WithContext(ctx)
}

// The store's own limit is set past the mint's budget (30 s an attempt, so
// one stat would wait 30 s and the two the mint made would wait a minute):
// what answers here is the budget. Measured before the fix: 200 with a
// ticket after both stats ran out (the 19.99 s of fm.example.com, on S3's default
// 10 s).
func TestUploadTicket_AStoreThatDoesNotAnswerIs503WithinTheBudget(t *testing.T) {
	h := newHungStore(t, map[string]any{"attempt_timeout_s": 30})
	rec := httptest.NewRecorder()

	start := time.Now()
	(&AI{ops: h.ops}).UploadTicket(rec, h.mintRequest(t, h.ctx))
	took := time.Since(start)

	t.Logf("answered %d in %.1fs: %s", rec.Code, took.Seconds(), rec.Body.String())
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, "storage_unavailable", out["error"])
	hint, _ := out["hint"].(string)
	assert.Contains(t, hint, "not your request")
	assert.Contains(t, hint, "Retry the same call")
	assert.NotContains(t, out, "url", "no ticket in the answer")
	assert.Zero(t, h.minted(), "a dead store gets no ticket")
	assert.Positive(t, h.asked.Load(), "the store was asked")
	// The budget plus room for the handler around it; the store alone would
	// have taken a minute.
	assert.GreaterOrEqual(t, took, uploadTicketMintBudget-time.Second)
	assert.Less(t, took, uploadTicketMintBudget+2*time.Second,
		"the mint ran %.1fs - the %s budget did not hold", took.Seconds(), uploadTicketMintBudget)
}

// An MCP client reads the error's words and nothing else (toolErr): they say
// the storage did not answer, that no ticket was minted, and what to do.
func TestUploadTicket_TheMCPWordsSayNoTicketAndRetry(t *testing.T) {
	asked, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-asked.Done()
	// The budget ran out; what the last question got (a stat that failed
	// open leaves none) is not the reason.
	err := mintRefusal(context.Background(), asked, &model.Storage{Name: "s3-test"}, asked.Err())
	require.ErrorIs(t, err, storage.ErrUnavailable)
	res, _, _ := toolErr[mcpUploadTicketOut](err)
	require.True(t, res.IsError)
	text := res.Content[0].(*mcp.TextContent).Text
	assert.Contains(t, text, "storage s3-test did not answer within 10s, so no upload ticket was minted")
	assert.Contains(t, text, "retry the same call")
}

// A caller that stopped waiting gets no ticket, and no 200 is written for it.
// Measured before the fix: the cancelled stats failed open (create, and the
// kind guard's "allowed"), the lock read logged "continuing without them …
// context canceled", and the mint went on to 200 with a ticket.
func TestUploadTicket_ACancelledMintMintsNothing(t *testing.T) {
	h := newHungStore(t, map[string]any{"attempt_timeout_s": 30})
	ctx, cancel := context.WithCancel(h.ctx)
	time.AfterFunc(300*time.Millisecond, cancel)
	defer cancel()

	start := time.Now()
	info, err := h.ops.CreateUploadTicket(ctx, uploadTicketRequest{Path: "s3-test://reports/big.xlsx"})
	took := time.Since(start)

	require.Nil(t, info)
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, h.minted(), "a cancelled mint mints nothing")
	assert.Less(t, took, 5*time.Second, "the mint noticed the cancel (%.1fs)", took.Seconds())

	// The handler's answer is a 5xx, which the access log records as 499
	// (statusWriter) - never the 200 it used to write to nobody.
	rctx, rcancel := context.WithCancel(h.ctx)
	time.AfterFunc(300*time.Millisecond, rcancel)
	defer rcancel()
	rec := httptest.NewRecorder()
	(&AI{ops: h.ops}).UploadTicket(rec, h.mintRequest(t, rctx))
	assert.GreaterOrEqual(t, rec.Code, 500, "answered %d: %s", rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "/u/")
	assert.Zero(t, h.minted())
}

// /api/ai/download from a store that does not answer: 503 storage_unavailable
// with the hint, as the ticket redeem answers it (failWrite) - not
// mapDriverErr's 500. The store's own limit is short here (1 s), so the
// driver gives up by itself and its storage.ErrUnavailable is what is mapped.
func TestAIDownload_AStoreThatDoesNotAnswerIs503(t *testing.T) {
	h := newHungStore(t, map[string]any{"attempt_timeout_s": 1, "total_timeout_s": 1})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/ai/download?path=s3-test://reports/q3.pdf", nil).WithContext(h.ctx)

	(&AI{ops: h.ops}).Download(rec, req)

	t.Logf("answered %d: %s", rec.Code, rec.Body.String())
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, "storage_unavailable", out["error"])
	assert.Equal(t, aiStorageUnavailableHint, out["hint"])
	assert.Positive(t, h.asked.Load(), "the store was asked")
}

// The one mapping every surface shares: a storage that is down is 503, also
// when the store's words would match the text rules below it ("no such
// host" read as a 404 before task #382).
func TestMapDriverErr_AStorageThatIsDownIs503(t *testing.T) {
	down := &stall.UnavailableError{
		What: "s3 bucket b", Reason: "the host name s3.invalid does not resolve", Attempts: 1,
		Err: errors.New("lookup s3.invalid: no such host"),
	}
	assert.Equal(t, http.StatusServiceUnavailable, mapDriverErr(down))
	assert.Equal(t, http.StatusServiceUnavailable, aiStatus(down))
	assert.Equal(t, http.StatusServiceUnavailable, mapDriverErr(&ticketStorageDownError{storage: "s3-test"}))
}
