package httpx

import (
	"net/http"
	"strconv"
	"strings"
)

// AcceptsGzip reports whether the request's Accept-Encoding takes gzip: named,
// or covered by `*`, with a quality above zero. A coding named outright
// decides over `*`, whichever comes first (RFC 9110 section 12.5.3).
func AcceptsGzip(r *http.Request) bool {
	wildcard := false
	for _, part := range strings.Split(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		name, params, _ := strings.Cut(part, ";")
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "gzip", "x-gzip":
			return acceptable(params)
		case "*":
			wildcard = acceptable(params)
		}
	}
	return wildcard
}

// acceptable: no weight, or one above zero. A weight that is not a number is
// taken as a refusal: the plain answer is right for everyone.
func acceptable(params string) bool {
	key, value, found := strings.Cut(params, "=")
	if !found || !strings.EqualFold(strings.TrimSpace(key), "q") {
		return true
	}
	q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return err == nil && q > 0
}
