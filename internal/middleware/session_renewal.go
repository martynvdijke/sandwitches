package middleware

import (
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// sessionRenewedAtKey records the last time the signed cookie was re-issued so
// RefreshSession can throttle writes.
const sessionRenewedAtKey = "session_renewed_at"

// RefreshSession slides an authenticated session forward. The cookie store is
// stateless: saving the session re-encodes its timestamp and resets both the
// cookie Max-Age and the signed value's server-side max age. To avoid a
// Set-Cookie on every request the cookie is only re-issued once interval has
// elapsed since the last renewal. OptionalAuth must run before this middleware.
func RefreshSession(interval time.Duration) gin.HandlerFunc {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	return func(c *gin.Context) {
		if GetUser(c) == nil {
			c.Next()
			return
		}
		session := sessions.Default(c)
		now := time.Now()
		if !sessionRenewalDue(session.Get(sessionRenewedAtKey), now, interval) {
			c.Next()
			return
		}
		session.Set(sessionRenewedAtKey, now.Unix())
		// Best effort: a failed renewal must not fail the request; the
		// original cookie is still valid for its remaining lifetime.
		_ = session.Save()
		c.Next()
	}
}

func sessionRenewalDue(raw interface{}, now time.Time, interval time.Duration) bool {
	if raw == nil {
		return true
	}
	var last int64
	switch v := raw.(type) {
	case int64:
		last = v
	case int:
		last = int64(v)
	case float64:
		last = int64(v)
	default:
		return true
	}
	if last <= 0 {
		return true
	}
	return now.Sub(time.Unix(last, 0)) >= interval
}
