package ftp

import (
	"net/textproto"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// Issue #159: an FTP server that will not take a file at its size answers 552
// ("Exceeded storage allocation"). That is a storage size limit, the answer an
// object store's EntityTooLarge is, and the server's reply stays in the error
// for the log. A 551 or a 553 is not one.
func TestTranslateErr_552IsStorageTooLarge(t *testing.T) {
	reply := &textproto.Error{Code: 552, Msg: "Requested file action aborted. Exceeded storage allocation."}
	got := translateErr(reply)
	if !storage.IsTooLarge(got) {
		t.Fatalf("translateErr(552) = %v, want storage.ErrTooLarge", got)
	}
	if !strings.Contains(got.Error(), "Exceeded storage allocation") {
		t.Errorf("the server's reply is lost: %v", got)
	}
	for _, code := range []int{551, 553} {
		if got := translateErr(&textproto.Error{Code: code, Msg: "no"}); storage.IsTooLarge(got) {
			t.Errorf("translateErr(%d) = %v, read as a size limit", code, got)
		}
	}
}
