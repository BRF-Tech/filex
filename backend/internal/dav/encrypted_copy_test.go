package dav

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt/enccopy"
)

// A copy taken by listing (Explorer, Finder, rclone, davfs2) opens (#641).
func TestEncryptedFolderCopiedOverWebDAVOpens(t *testing.T) {
	ha := newHarness(t)
	st := ha.addStorage(t, "depo", false, false)
	var cfg struct {
		Path string `json:"path"`
	}
	require.NoError(t, json.Unmarshal(st.ConfigJSON, &cfg))
	enccopy.Seed(t, filepath.Join(cfg.Path, "Kasa"))
	to := filepath.Join(t.TempDir(), "Kasa")
	const top = "/dav/depo/Kasa/"
	var walk func(at string)
	walk = func(at string) {
		resp := ha.req(t, "PROPFIND", at, ha.adminEmail, ha.adminPass, "", map[string]string{"Depth": "1"})
		require.Equal(t, http.StatusMultiStatus, resp.StatusCode)
		var ms struct {
			Responses []struct {
				Href string    `xml:"href"`
				Dir  *struct{} `xml:"propstat>prop>resourcetype>collection"`
			} `xml:"response"`
		}
		require.NoError(t, xml.NewDecoder(resp.Body).Decode(&ms))
		for _, r := range ms.Responses {
			switch href, err := url.PathUnescape(r.Href); {
			case err != nil:
				t.Fatal(err)
			case strings.TrimSuffix(href, "/") == strings.TrimSuffix(at, "/"):
			case r.Dir != nil:
				walk(href)
			default:
				got := ha.req(t, http.MethodGet, r.Href, ha.adminEmail, ha.adminPass, "", nil)
				require.Equal(t, http.StatusOK, got.StatusCode)
				b, err := io.ReadAll(got.Body)
				require.NoError(t, err)
				enccopy.Put(t, to, strings.TrimPrefix(href, top), b)
			}
		}
	}
	walk(top)
	enccopy.Opens(t, to)
}
