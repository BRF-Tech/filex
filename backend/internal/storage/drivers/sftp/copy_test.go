package sftp

import (
	"bytes"
	"context"
	"io"
	"testing"
)

func TestCopyCreatesDestinationParents(t *testing.T) {
	s := newFakeSFTP(t)
	d := sftpDriver(t, s.addr(), nil)
	ctx := context.Background()
	payload := []byte("versioned bytes")

	if err := d.Write(ctx, "/report.pdf", bytes.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatalf("write source: %v", err)
	}
	dst := "/.versions/123/version_1"
	if err := d.Copy(ctx, "/report.pdf", dst); err != nil {
		t.Fatalf("copy into a missing destination directory: %v", err)
	}

	rc, err := d.Read(ctx, dst)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("read snapshot body: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Errorf("snapshot bytes = %q, want %q", got, payload)
	}
}
