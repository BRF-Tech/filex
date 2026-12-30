package api

import (
	"net/http"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/clientip"
)

// activitySource puts the client's address and program on the request for the file
// activity log (activity.WithSource). The protocol is left to whoever knows
// it: the WebDAV and S3 handlers, the MCP door, a public link, or - for the
// rest - the write hook's origin and the credential (activity.ProtocolOf).
func activitySource(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := activity.WithSource(r.Context(), activity.Source{IP: clientip.FromRequest(r), Client: activity.ClientOf(r)})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
