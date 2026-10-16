package network

import (
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
)

// Proxy credentials are transport authentication and never enter captured App headers.
func AuthenticatedProxy(next http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" {
			scheme, encoded, ok := strings.Cut(r.Header.Get("Proxy-Authorization"), " ")
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			if !ok || !strings.EqualFold(scheme, "Basic") || err != nil || subtle.ConstantTimeCompare(decoded, []byte("vilox:"+token)) != 1 {
				w.Header().Set("Proxy-Authenticate", `Basic realm="Vilox"`)
				http.Error(w, "Proxy authentication required", http.StatusProxyAuthRequired)
				return
			}
		}
		r.Header.Del("Proxy-Authorization")
		next.ServeHTTP(w, r)
	})
}
