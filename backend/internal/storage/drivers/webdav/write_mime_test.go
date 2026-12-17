package webdav

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteWithMime_SendsContentTypeAndStatReadsIt(t *testing.T) {
	var gotType, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			gotType = r.Header.Get("Content-Type")
			body, _ := io.ReadAll(r.Body)
			gotBody = string(body)
			w.WriteHeader(http.StatusCreated)
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusMultiStatus)
			fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>`+
				`<D:multistatus xmlns:D="DAV:"><D:response><D:href>/lesson.bin</D:href>`+
				`<D:propstat><D:prop><D:getcontentlength>%d</D:getcontentlength>`+
				`<D:getcontenttype>%s</D:getcontenttype></D:prop>`+
				`<D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`,
				len(gotBody), gotType)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	d := &Driver{}
	if err := d.Init(context.Background(), map[string]any{"url": srv.URL + "/", "user": "u", "password": "p"}); err != nil {
		t.Fatalf("init: %v", err)
	}
	body := "<!doctype html><title>lesson</title>"
	if err := d.WriteWithMime(context.Background(), "lesson.bin", strings.NewReader(body), int64(len(body)), "text/html; charset=utf-8"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if gotType != "text/html; charset=utf-8" {
		t.Fatalf("PUT Content-Type = %q", gotType)
	}
	if gotBody != body {
		t.Fatalf("PUT body = %q", gotBody)
	}
	stat, err := d.Stat(context.Background(), "lesson.bin")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if stat.Mime != "text/html; charset=utf-8" {
		t.Fatalf("Stat MIME = %q, want what PUT declared", stat.Mime)
	}
}
