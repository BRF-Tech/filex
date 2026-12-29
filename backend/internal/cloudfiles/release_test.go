package cloudfiles

import (
	"context"
	"errors"
	"io/fs"
	"testing"
)

// A file whose download was cut answers "the provider exited unexpectedly"
// until a provider has connected and left in order (#214).
func TestReleaseSettled(t *testing.T) {
	cut := &fs.PathError{Op: "remove", Path: "big.bin", Err: errProviderTerminated}
	other := errors.New("access denied")
	noConnect := errors.New("no connection")
	cases := []struct {
		name      string
		release   []error // what each run says
		settle    error
		wantRuns  int
		wantSettl int
		want      []error
	}{
		{"nothing was cut", []error{nil}, nil, 1, 0, nil},
		{"a cut download", []error{cut, nil}, nil, 2, 1, nil},
		{"another error is returned at once", []error{other}, nil, 1, 0, []error{other}},
		{"still cut after settling: no third run", []error{cut, cut}, nil, 2, 1, []error{errProviderTerminated}},
		{"no connection: both are said", []error{cut}, noConnect, 1, 1, []error{errProviderTerminated, noConnect}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runs, settles := 0, 0
			err := releaseSettled(func() error {
				runs++
				return c.release[runs-1]
			}, func() error {
				settles++
				return c.settle
			})
			if runs != c.wantRuns || settles != c.wantSettl {
				t.Errorf("%d runs, %d settles; want %d, %d", runs, settles, c.wantRuns, c.wantSettl)
			}
			if len(c.want) == 0 && err != nil {
				t.Errorf("err = %v; want none", err)
			}
			for _, w := range c.want {
				if !errors.Is(err, w) {
					t.Errorf("err = %v; want %v in it", err, w)
				}
			}
		})
	}
}

// Nothing done in the folder while it is let go may count as done.
func TestRefuserAllowsNothing(t *testing.T) {
	var p Provider = refuser{}
	ctx := context.Background()
	if _, err := p.FetchPlaceholders(ctx, nil); err == nil {
		t.Error("a listing was answered")
	}
	if err := p.FetchData(ctx, nil, 0, 1, nil); err == nil {
		t.Error("data was answered")
	}
	if err := p.Delete(ctx, nil, DeleteInfo{}); err == nil {
		t.Error("a delete was allowed")
	}
	if err := p.Rename(ctx, nil, RenameInfo{}); err == nil {
		t.Error("a rename was allowed")
	}
}
