package ftpsrv

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// Task #429: what a driver says beyond an errno - an object store's bucket and
// key, a share's path - is the server's fault. The reply says so with a
// request id and none of the driver's words; the log carries them in full
// under the same id. Before 0.67 the default branch handed the error to the
// library, which printed it into the reply word for word.
func TestMapStorageErr_DriverWordsStayInTheLog(t *testing.T) {
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	driverErr := errors.New("operation error S3: PutObject, https response error StatusCode: 403, " +
		"api error AccessDenied: bucket filex-acme-private, key tenants/acme/board/plan.pdf")
	got := mapStorageErr(driverErr)
	if got == nil {
		t.Fatal("a driver's failure mapped to nil")
	}
	msg := got.Error()
	for _, leak := range []string{"filex-acme-private", "tenants/acme", "AccessDenied", "S3"} {
		if strings.Contains(msg, leak) {
			t.Errorf("the reply carries the driver's words (%q): %q", leak, msg)
		}
	}
	m := regexp.MustCompile(`^internal error \(request id ([0-9a-f]{16})\)$`).FindStringSubmatch(msg)
	if m == nil {
		t.Fatalf("the reply %q is not \"internal error (request id <16 hex>)\"", msg)
	}
	log := logBuf.String()
	if !strings.Contains(log, "request_id="+m[1]) || !strings.Contains(log, "tenants/acme/board/plan.pdf") {
		t.Fatalf("the log does not carry the driver's error under the reply's id %s:\n%s", m[1], log)
	}
}

// Filex's own refusals keep their words, but only the refusal itself: the
// error a driver wrapped around it may name a path or an address.
func TestMapStorageErr_OwnAnswersStayWithoutTheirWrapping(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want error
	}{
		"unsupported":     {fmt.Errorf(`smb: setmtime \\fs01\finance\q3.xlsx: %w`, storage.ErrUnsupported), storage.ErrUnsupported},
		"unavailable":     {fmt.Errorf("s3 https://minio.internal:9000/filex-acme: %w", storage.ErrUnavailable), storage.ErrUnavailable},
		"taken meanwhile": {fmt.Errorf("rename /srv/data/a -> /srv/data/b: %w", storage.ErrTakenMeanwhile), storage.ErrTakenMeanwhile},
		"exists":          {fmt.Errorf("webdav PUT https://dav.internal/remote.php/x: %w", os.ErrExist), os.ErrExist},
		"an errno":        {&os.SyscallError{Syscall: "connect 10.0.0.5:445", Err: syscall.ECONNREFUSED}, syscall.ECONNREFUSED},
		"its own answer":  {errTooLarge, errTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			got := mapStorageErr(c.err)
			if got != c.want {
				t.Fatalf("mapStorageErr(%v) = %v (%T), want %v itself", c.err, got, got, c.want)
			}
		})
	}
}
