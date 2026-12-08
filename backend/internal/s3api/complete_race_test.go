package s3api_test

// Two CompleteMultipartUpload calls for one upload id. They used to run
// together: both assembled the same staged parts, both wrote the object over
// each other, and the first to finish removed the staging the other was
// still reading (task #425). The second is refused with 409
// OperationAborted while the first runs - what S3 answers an operation that
// conflicts with one in progress - and a completion after the first has
// finished answers NoSuchUpload, as it always did.

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// firstWriteHeld holds the first storage write until gate opens (or its
// request is cancelled) and lets every later one through; started closes
// when the first write is under way.
func firstWriteHeld(gate *release) (hold func(ctx context.Context) error, started <-chan struct{}) {
	var mu sync.Mutex
	calls := 0
	ch := make(chan struct{})
	return func(ctx context.Context) error {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if !first {
			return nil
		}
		close(ch)
		select {
		case <-gate.ch:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, ch
}

// Break: drop the claimCompletion call from completeMultipartUpload and the
// second completion is 200 - written over the first while it runs.
func TestCompleteMultipartUpload_SecondWhileTheFirstRunsIsRefused(t *testing.T) {
	hz, serve := heldHarness(t, keepAlive(time.Hour, time.Hour))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, whole := stageTwoParts(t, hz, key, url)

	gate := newRelease(t)
	hold, started := firstWriteHeld(gate)
	serve(st, hold)

	w := newLiveWriter()
	done := serveLive(hz, w, completeRequest(t, hz, key, url, uploadID, etags))
	waitClosed(t, started, "the first completion's write")

	rec := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if rec.Code != http.StatusConflict || errorCode(t, rec.Body.Bytes()) != "OperationAborted" {
		t.Fatalf("second complete while the first runs = %d %s: %s",
			rec.Code, errorCode(t, rec.Body.Bytes()), rec.Body.String())
	}

	gate.open()
	waitClosed(t, done, "the first completion's answer")
	code, body := w.snapshot()
	if code != http.StatusOK {
		t.Fatalf("first complete = %d: %s", code, head(body))
	}
	assertCompleted(t, hz, st, body, whole)
	if n := hz.h.HeldUploadClaims(); n != 0 {
		t.Fatalf("%d completion claims held after both requests were answered", n)
	}
}

// A completion after the first has finished keeps today's answer: the upload
// is gone, NoSuchUpload - not the 409 of one still running, which would tell
// the client to try again for ever.
func TestCompleteMultipartUpload_AfterTheFirstFinishedIsNoSuchUpload(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, whole := stageTwoParts(t, hz, key, url)

	first := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if first.Code != http.StatusOK {
		t.Fatalf("first complete = %d: %s", first.Code, first.Body.String())
	}
	assertCompleted(t, hz, st, first.Body.String(), whole)

	again := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if again.Code != http.StatusNotFound || errorCode(t, again.Body.Bytes()) != "NoSuchUpload" {
		t.Fatalf("complete after the first finished = %d %s, want 404 NoSuchUpload",
			again.Code, errorCode(t, again.Body.Bytes()))
	}
	if n := hz.h.HeldUploadClaims(); n != 0 {
		t.Fatalf("%d completion claims held after the requests were answered", n)
	}
}

// A client that hangs up during its completion lets the claim go with the
// write: the upload is intact, and the next completion of it runs.
//
// Break: release the claim anywhere but the handler's return (or not at
// all) and the last completion is 409 for good.
func TestCompleteMultipartUpload_ClientGoneLetsTheClaimGo(t *testing.T) {
	hz, serve := heldHarness(t, keepAlive(time.Millisecond, time.Millisecond))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, whole := stageTwoParts(t, hz, key, url)

	gate := newRelease(t) // never opened: the client leaves first
	hold, started := firstWriteHeld(gate)
	serve(st, hold)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newLiveWriter()
	done := serveLive(hz, w, completeRequest(t, hz, key, url, uploadID, etags).WithContext(ctx))
	waitClosed(t, started, "the first completion's write")
	w.waitFlushes(t, 2)

	// While it runs, a second is refused...
	busy := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if busy.Code != http.StatusConflict {
		t.Fatalf("complete while another runs = %d: %s", busy.Code, busy.Body.String())
	}

	cancel() // the client is gone
	waitClosed(t, done, "the handler's return after the client left")
	if n := hz.h.HeldUploadClaims(); n != 0 {
		t.Fatalf("%d completion claims held after the client left", n)
	}

	// ...and once it has stopped, the upload completes.
	rec := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if rec.Code != http.StatusOK {
		t.Fatalf("complete after the client left = %d: %s", rec.Code, rec.Body.String())
	}
	assertCompleted(t, hz, st, rec.Body.String(), whole)
}

// completionHeld starts a completion of a staged upload whose storage write
// waits at gate, and answers once the write is under way: the upload, its
// parts, the writer the completion answers into and a channel that closes
// when its handler has returned.
func completionHeld(t *testing.T) (hz *harness, st *model.Storage, key *protocolauth.IssuedKey, url, uploadID string, whole []byte, gate *release, w *liveWriter, done <-chan struct{}) {
	t.Helper()
	hz, serve := heldHarness(t, keepAlive(time.Hour, time.Hour))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st = hz.storage(t, "main")
	key = hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	url = "https://s3.filex.test/main/big.bin"
	var etags map[int]string
	uploadID, etags, whole = stageTwoParts(t, hz, key, url)

	gate = newRelease(t)
	hold, started := firstWriteHeld(gate)
	serve(st, hold)
	w = newLiveWriter()
	done = serveLive(hz, w, completeRequest(t, hz, key, url, uploadID, etags))
	waitClosed(t, started, "the completion's write")
	return hz, st, key, url, uploadID, whole, gate, w, done
}

// An abort while the upload is being completed removed the staging the
// completion was reading. It is refused, the staging stays, and the
// completion finishes with the object whole.
//
// Break: drop the claimAbort call from abortMultipartUpload and the abort
// is 204 with the staging gone under the completion.
func TestAbortWhileCompletingIsRefused(t *testing.T) {
	hz, st, key, url, uploadID, whole, gate, w, done := completionHeld(t)

	rec := hz.do(t, key, http.MethodDelete, url+"?uploadId="+uploadID)
	if rec.Code != http.StatusConflict || errorCode(t, rec.Body.Bytes()) != "OperationAborted" {
		t.Fatalf("abort while completing = %d %s: %s", rec.Code, errorCode(t, rec.Body.Bytes()), rec.Body.String())
	}
	if n := hz.stagingDirs(t); n != 1 {
		t.Fatalf("%d staged uploads after the refused abort, want the one being completed", n)
	}

	gate.open()
	waitClosed(t, done, "the completion's answer")
	code, body := w.snapshot()
	if code != http.StatusOK {
		t.Fatalf("complete = %d: %s", code, head(body))
	}
	assertCompleted(t, hz, st, body, whole)
	if n := hz.h.HeldUploadClaims(); n != 0 {
		t.Fatalf("%d upload claims held after the requests were answered", n)
	}
}

// A part sent while the upload is being completed is refused too: it would
// change the staging the completion reads.
//
// Break: drop the completing check from uploadPart and the part is 200.
func TestUploadPartWhileCompletingIsRefused(t *testing.T) {
	hz, st, key, url, uploadID, whole, gate, w, done := completionHeld(t)

	rec := uploadPart(t, hz, key, url, uploadID, 2, []byte("a different last part"))
	if rec.Code != http.StatusConflict || errorCode(t, rec.Body.Bytes()) != "OperationAborted" {
		t.Fatalf("part while completing = %d %s: %s", rec.Code, errorCode(t, rec.Body.Bytes()), rec.Body.String())
	}

	gate.open()
	waitClosed(t, done, "the completion's answer")
	code, body := w.snapshot()
	if code != http.StatusOK {
		t.Fatalf("complete = %d: %s", code, head(body))
	}
	assertCompleted(t, hz, st, body, whole)
	if n := hz.h.HeldUploadClaims(); n != 0 {
		t.Fatalf("%d upload claims held after the requests were answered", n)
	}
}

// An abort after the completion has finished keeps today's answer: the
// upload is gone, and aborting what is gone is a success (204) - the object
// stays.
func TestAbortAfterTheCompletionFinishedIs204(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, whole := stageTwoParts(t, hz, key, url)

	done := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if done.Code != http.StatusOK {
		t.Fatalf("complete = %d: %s", done.Code, done.Body.String())
	}
	rec := hz.do(t, key, http.MethodDelete, url+"?uploadId="+uploadID)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("abort after the completion = %d: %s", rec.Code, rec.Body.String())
	}
	assertCompleted(t, hz, st, done.Body.String(), whole)
	if n := hz.h.HeldUploadClaims(); n != 0 {
		t.Fatalf("%d upload claims held after the requests were answered", n)
	}
}
