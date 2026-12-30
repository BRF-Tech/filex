package cliclient

import (
	"context"
	"io"
)

type progressKey struct{}

// WithProgress has an upload under the context say how many of the file's bytes
// have gone out, as often as it reads some. A chunk that is sent again counts
// from where it begins, so the number can go back. at is called on the way and
// must return at once.
func WithProgress(ctx context.Context, at func(sent int64)) context.Context {
	return context.WithValue(ctx, progressKey{}, at)
}

// sending is r on its way to the server: slowed down to UpLimit, and counted
// from the offset from when somebody wants to know.
func (c *Client) sending(ctx context.Context, r io.Reader, from int64) io.Reader {
	r = c.UpLimit.Reader(ctx, r)
	if at, ok := ctx.Value(progressKey{}).(func(int64)); ok {
		at(from)
		return &counted{r: r, sent: from, at: at}
	}
	return r
}

type counted struct {
	r    io.Reader
	sent int64
	at   func(int64)
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.sent += int64(n)
		c.at(c.sent)
	}
	return n, err
}
