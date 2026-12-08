package s3api

import (
	"encoding/xml"
	"net/http"
	"time"
)

// A CompleteMultipartUpload is answered only once the object is on the
// storage, and for a large object that is minutes: the staged parts go to the
// storage as one write (issue #159: 5.2 GiB to Hetzner's object storage over a
// single stream). The connection is silent all that time, and every proxy in
// the chain with an idle timeout (nginx's proxy_read_timeout, Cloudflare's 100
// s, a load balancer's 60 s) cuts it. The client sees a dropped connection,
// completes again, and the write starts over.
//
// AWS S3 and MinIO answer the same problem the same way, and it is part of the
// protocol: once the work has taken a while, the answer starts - 200 and the
// XML declaration - and a space goes out at intervals until the work is done;
// then the body is the result, or an <Error>. A 200 carrying an <Error> is
// defined for CompleteMultipartUpload (and CopyObject): the S3 API reference
// says a request can fail after the 200 has been sent and that the body must
// be read for an error, and the SDKs do read it before believing the status.
//
// ⚠ A completion that finishes within KeepAlive.After is answered exactly as
// it always was: the same status codes, the same body. Only a write that is
// still running when the answer has to start gives up its status line.

// KeepAlive is when a long completion starts its answer and how often it then
// writes a space.
type KeepAlive struct {
	// After is how long the work may run before the answer starts.
	After time.Duration
	// Every is how often a space goes out after that.
	Every time.Duration
}

// DefaultCompleteKeepAlive is the keep-alive of Config.CompleteKeepAlive left
// zero: well inside the shortest idle timeout a proxy is configured with
// (30-60 s), and long enough that an ordinary completion never starts one.
var DefaultCompleteKeepAlive = KeepAlive{After: 10 * time.Second, Every: 10 * time.Second}

// orDefault fills what is zero from DefaultCompleteKeepAlive.
func (k KeepAlive) orDefault() KeepAlive {
	if k.After <= 0 {
		k.After = DefaultCompleteKeepAlive.After
	}
	if k.Every <= 0 {
		k.Every = DefaultCompleteKeepAlive.Every
	}
	return k
}

// keepAliveSpace is what goes out at each interval. XML allows white space
// between the declaration and the root element, so a client that reads the
// whole body before parsing it sees an ordinary document.
var keepAliveSpace = []byte(" ")

// wait waits for the work's result on done. When the work takes longer than
// k.After it starts the answer - status 200, the XML declaration - and sends a
// space every k.Every, each one flushed, until the result comes. It reports
// whether it started the answer: if so, the caller writes the rest of the body
// and no status.
//
// ⚠⚠ It returns only once done has delivered - never with the work still
// running. The work reads the request's staged parts and writes under the
// request's context; a handler that returned beside it would close the parts
// under it and leave a goroutine nobody waits for. A client that hangs up
// cancels the request's context, the storage write stops on it, and done
// delivers; until then a client that has gone is simply no longer written to.
func (k KeepAlive) wait(w http.ResponseWriter, r *http.Request, done <-chan error) (bool, error) {
	k = k.orDefault()
	timer := time.NewTimer(k.After)
	defer timer.Stop()
	select {
	case err := <-done:
		return false, err
	case <-timer.C:
	}

	w.Header().Del("Content-Length")
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("x-amz-request-id", requestID(r))
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	alive := sendNow(w, rc, []byte(xml.Header))

	tick := time.NewTicker(k.Every)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return true, err
		case <-tick.C:
			if alive {
				alive = sendNow(w, rc, keepAliveSpace)
			}
		}
	}
}

// sendNow writes b and pushes it to the client, and reports whether the
// client is still there to take more. A writer that cannot flush (no
// http.Flusher behind it) counts as gone: unflushed spaces keep nothing alive.
func sendNow(w http.ResponseWriter, rc *http.ResponseController, b []byte) bool {
	if _, err := w.Write(b); err != nil {
		return false
	}
	return rc.Flush() == nil
}
