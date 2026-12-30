package cliclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/coder/websocket"
)

// The requests of a text edited together (/api/files/coedit). What they mean,
// and the sealing of what they carry, is internal/coeditclient's.

const coeditPath = "/api/files/coedit"

// CoEdit makes one request under /api/files/coedit and returns the answer's
// body. body is nil, bytes to send as they are, or a value to send as JSON; at
// most maxAnswer bytes of answer are taken.
func (c *Client) CoEdit(ctx context.Context, method, p string, q url.Values, body any, maxAnswer int64) ([]byte, error) {
	var (
		r  io.Reader
		ct = "application/json"
	)
	switch b := body.(type) {
	case nil:
	case []byte:
		r, ct = bytes.NewReader(b), "application/octet-stream"
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(raw)
	}
	req, err := c.newRequest(ctx, method, coeditPath+p, q, r)
	if err != nil {
		return nil, err
	}
	if r != nil {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, apiErrorFrom(resp.StatusCode, out)
	}
	if int64(len(out)) > maxAnswer {
		return nil, fmt.Errorf("the server's answer is longer than %d bytes", maxAnswer)
	}
	return out, nil
}

// DialCoEdit opens a member's socket with a ticket from the join (or a later
// one).
//
// ⚠ On the server this client talks to, not at the address the server names
// for a browser: that one may be a name this computer cannot reach, and the
// ticket is not for anybody else.
func (c *Client) DialCoEdit(ctx context.Context, ticket string, readLimit int64) (*websocket.Conn, error) {
	u := strings.TrimSuffix(c.webSocketURL(), "/api/ws") + "/api/coedit/ws?" + url.Values{"ticket": {ticket}}.Encode()
	conn, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPClient: wsHTTPClient(c.skipTLSVerify)})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, &APIError{Status: resp.StatusCode, Message: "the editing session's connection was refused"}
		}
		return nil, fmt.Errorf("connect: %w", err)
	}
	conn.SetReadLimit(readLimit)
	return conn, nil
}
