package handlers_test

// GitHub #143: behind a reverse proxy that ends TLS, the browser opens
// draw.io and the document server at https://… while the filex container
// reaches them at http://… - one URL cannot be both. The service's URL stays
// the browser's; its internal address (External services → Internal address,
// `internal_url` on the API and MCP, seeded by FILEX_*_INTERNAL_URL) is where
// filex's own requests go.
//
// Each test saves a browser address nothing here can reach, so every green
// server leg below proves the request went to the internal address.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/external"
)

// listEntry is one row of GET /api/admin/external, by name.
func (h *extHarness) listEntry(t *testing.T, name string) map[string]any {
	t.Helper()
	resp := h.Get(t, "/api/admin/external")
	defer resp.Body.Close()
	var out struct {
		Entries []map[string]any `json:"entries"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	for _, e := range out.Entries {
		if e["Name"] == name {
			return e
		}
	}
	t.Fatalf("no %s row", name)
	return nil
}

func TestInternalURL_DrawioIsProbedAtItsInternalAddress(t *testing.T) {
	drawio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(drawio.Close)
	h, _ := liveExternalServer(t, publishedAt)
	const browser = "https://draw.invalid"
	require.Equal(t, http.StatusOK, h.Patch(t, "/api/admin/external/drawio", map[string]any{
		"enabled": true, "url": browser, "internal_url": drawio.URL + "/",
	}).StatusCode)

	row := h.listEntry(t, "drawio")
	require.Equal(t, drawio.URL, row["internal_url"])
	require.Equal(t, drawio.URL, row["server_url"], "the server says where its own requests go")
	require.Equal(t, browser, row["URL"])

	status, out := h.PostJSON(t, "/api/admin/external/drawio/test", nil)
	require.Equal(t, http.StatusOK, status, "%v", out)
	require.Equal(t, true, out["server_reachable"], "the server's leg goes to the internal address: %v", out["detail"])
	require.Equal(t, browser, out["url"], "the service's URL is still the browser's")
	require.Equal(t, drawio.URL, out["server_url"])

	// The explorer is handed the browser's address, and never the internal one.
	resp := h.Get(t, "/api/files/capabilities")
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	var caps struct {
		External map[string]struct {
			URL   string `json:"url"`
			State string `json:"state"`
		} `json:"external"`
	}
	require.NoError(t, json.Unmarshal(raw, &caps))
	require.Equal(t, browser, caps.External["drawio"].URL)
	require.Equal(t, "ok", caps.External["drawio"].State)
	require.False(t, strings.Contains(string(raw), drawio.URL), "the internal address reached the browser: %s", raw)

	// Cleared, the URL is the address again - and the other options stay.
	require.Equal(t, http.StatusOK, h.Patch(t, "/api/admin/external/drawio", map[string]any{"internal_url": ""}).StatusCode)
	row = h.listEntry(t, "drawio")
	require.Equal(t, "", row["internal_url"])
	require.Equal(t, browser, row["server_url"])
	status, out = h.PostJSON(t, "/api/admin/external/drawio/test", nil)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, false, out["server_reachable"])
}

func TestInternalURL_AnAddressThatIsNoneIsRefused(t *testing.T) {
	h, _ := liveExternalServer(t, publishedAt)
	resp := h.Patch(t, "/api/admin/external/drawio", map[string]any{
		"enabled": true, "url": "https://draw.example.com", "internal_url": "drawio:8080",
	})
	resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, "the box's rule, on the server")
	require.Equal(t, http.StatusOK, h.Patch(t, "/api/admin/external/drawio", map[string]any{
		"enabled": true, "url": "https://draw.example.com",
	}).StatusCode)
	status, out := h.PostJSON(t, "/api/admin/external/drawio/test", map[string]any{
		"url": "https://draw.example.com", "internal_url": "not an address",
	})
	require.Equal(t, http.StatusBadRequest, status, "%v", out)
	require.Equal(t, "url_invalid", out["error"])
}

func TestInternalURL_OnlyOfficeIsAskedAtItsInternalAddress(t *testing.T) {
	ds := convertingStub(t, convertStub{enforceJWT: true})
	h, nodeID := liveExternalServer(t, publishedAt)
	const browser = "https://office.invalid"
	require.Equal(t, http.StatusOK, h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
		"enabled": true, "url": browser, "secret": "s3cr3t", "callback_url": h.srv.URL, "internal_url": ds,
	}).StatusCode)
	row, err := h.Store.GetExternalService(context.Background(), "onlyoffice")
	require.NoError(t, err)
	require.Equal(t, h.srv.URL, external.CallbackURLFromOptions(row.OptionsJSON), "both options on the row, side by side")
	require.Equal(t, ds, external.InternalURLFromOptions(row.OptionsJSON))

	status, out := h.PostJSON(t, "/api/admin/external/onlyoffice/test", nil)
	require.Equal(t, http.StatusOK, status, "%v", out)
	require.Equal(t, true, out["server_reachable"], "the health check goes to the internal address: %v", out["detail"])
	leg, _ := out["service_to_filex"].(map[string]any)
	require.Equal(t, true, leg["ok"], "the route back to filex was asked at the internal address: %v", leg["detail"])

	// Test now on the form's unsaved values: the form's internal address.
	status, out = h.PostJSON(t, "/api/admin/external/onlyoffice/test", map[string]any{
		"url": "https://office-new.invalid", "secret": "candidate", "callback_url": h.srv.URL, "internal_url": ds,
	})
	require.Equal(t, http.StatusOK, status, "%v", out)
	require.Equal(t, true, out["unsaved"])
	require.Equal(t, true, out["server_reachable"], "%v", out["detail"])
	require.Equal(t, ds, out["server_url"])
	leg, _ = out["service_to_filex"].(map[string]any)
	require.Equal(t, true, leg["ok"], "%v", leg["detail"])

	// The editor loads api.js in the browser, from the browser's address.
	resp := h.Get(t, "/api/files/onlyoffice/config?id="+itoa(nodeID)+"&mode=view")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var cfg struct {
		DocumentServerURL string `json:"documentServerUrl"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&cfg))
	resp.Body.Close()
	require.Equal(t, browser, cfg.DocumentServerURL)
}
