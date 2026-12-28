package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// defaultTrustedProxies are the hops a typical self-hosted deployment puts in
// front of the app (loopback and private networks: nginx in Docker or on the
// same host). Public X-Forwarded-For headers are never trusted by default.
var defaultTrustedProxies = []string{
	"127.0.0.1",
	"::1",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
}

// ParseTrustedProxies turns the TRUSTED_PROXIES setting into Gin's proxy CIDR
// list. An empty value falls back to loopback and private ranges; the literal
// "none" disables proxy trust entirely (use RemoteAddr only).
func ParseTrustedProxies(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		out := make([]string, len(defaultTrustedProxies))
		copy(out, defaultTrustedProxies)
		return out
	}
	if strings.EqualFold(raw, "none") {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ConfigureTrustedProxies applies the trusted proxy list to the router.
func ConfigureTrustedProxies(router *gin.Engine, raw string) error {
	if router == nil {
		return nil
	}
	return router.SetTrustedProxies(ParseTrustedProxies(raw))
}
