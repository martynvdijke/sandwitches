package audit

import (
	"fmt"
	"net"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
)

const (
	recordedKey  = "audit_recorded"
	skipKey      = "audit_skip"
	maxUserAgent = 512
)

// Mark flags the current request as explicitly audited so the fallback
// middleware does not write a duplicate generic row.
func Mark(c *gin.Context) {
	if c != nil {
		c.Set(recordedKey, true)
	}
}

// IsRecorded reports whether an explicit audit row was written for this request.
func IsRecorded(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(recordedKey)
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

// SkipFallback tells the fallback middleware that this route is intentionally
// handled elsewhere (for example a polling endpoint that records only state
// transitions itself).
func SkipFallback(c *gin.Context) {
	if c != nil {
		c.Set(skipKey, true)
	}
}

// RoleOf returns the role snapshot for a user account.
func RoleOf(u *database.User) string {
	if u == nil {
		return ""
	}
	switch {
	case u.IsSuperuser:
		return "superuser"
	case u.IsStaff:
		return "staff"
	case u.IsDemo:
		return "demo"
	default:
		return "user"
	}
}

// ActorTypeOf returns the actor_type snapshot for a user account.
func ActorTypeOf(u *database.User) string {
	if u == nil {
		return "anonymous"
	}
	if u.IsStaff || u.IsSuperuser {
		return "admin"
	}
	return "user"
}

// ClientIP resolves the client address. Gin's ClientIP honours the trusted
// proxy list configured on the engine (see middleware.ConfigureTrustedProxies),
// so forwarded headers from untrusted peers are ignored. It falls back to the
// TCP remote address when no client IP can be determined.
func ClientIP(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	ip := ""
	if c.Request.RemoteAddr != "" {
		if host, _, err := net.SplitHostPort(c.Request.RemoteAddr); err == nil {
			ip = host
		}
	}
	// ClientIP only differs from RemoteAddr when a trusted proxy supplied a
	// forwarded address; adopt it in that case.
	if candidate := c.ClientIP(); candidate != "" {
		if ip == "" {
			ip = candidate
		} else if candidate != ip {
			// Gin has validated the forwarded hop against its trusted proxies.
			ip = candidate
		}
	}
	return truncate(strings.TrimSpace(ip), 100)
}

func authMethodFromSession(c *gin.Context) string {
	if c == nil {
		return ""
	}
	session := sessions.Default(c)
	if v := session.Get("auth_method"); v != nil {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return strings.ToLower(strings.TrimSpace(s))
		}
	}
	return ""
}

// FromRequest builds an Entry populated with the actor, auth method, IP and
// user agent of the current request.
func FromRequest(c *gin.Context) Entry {
	e := Entry{}
	if c == nil || c.Request == nil {
		e.ActorType = "anonymous"
		e.AuthMethod = "none"
		return e
	}
	e.IP = ClientIP(c)
	e.UserAgent = truncate(c.Request.UserAgent(), maxUserAgent)

	if p := middleware.GetMCPPrincipal(c); p != nil {
		e.AuthMethod = "api_token"
		if p.User != nil {
			e.ActorType = ActorTypeOf(p.User)
			e.ActorID = p.User.ID
			e.ActorUsername = p.User.Username
			e.ActorRole = RoleOf(p.User)
		} else {
			e.ActorType = "admin"
			e.ActorUsername = p.Subject
			if e.ActorUsername == "" {
				e.ActorUsername = "operator"
			}
			e.ActorRole = "operator"
		}
		return e
	}

	if u := middleware.GetUser(c); u != nil {
		e.ActorType = ActorTypeOf(u)
		e.ActorID = u.ID
		e.ActorUsername = u.Username
		e.ActorRole = RoleOf(u)
		e.AuthMethod = authMethodFromSession(c)
		if e.AuthMethod == "" {
			e.AuthMethod = "session"
		}
		return e
	}

	e.ActorType = "anonymous"
	e.AuthMethod = "none"
	return e
}

// Log writes an explicit audit record for the request. The outcome is derived
// from the response status already written (or "success" before one is set),
// and the request is marked as audited.
func Log(c *gin.Context, action, entityType, entityID, summary string, metadata map[string]any) {
	LogOutcome(c, action, entityType, entityID, summary, "", metadata)
}

// LogOutcome writes an explicit audit record with a caller-chosen outcome. An
// empty outcome falls back to the response status mapping.
func LogOutcome(c *gin.Context, action, entityType, entityID, summary, outcome string, metadata map[string]any) {
	e := FromRequest(c)
	e.Action = action
	e.EntityType = entityType
	e.EntityID = entityID
	e.Summary = summary
	e.Outcome = outcome
	if outcome == "" {
		status := 200
		if c != nil && c.Writer != nil {
			status = c.Writer.Status()
		}
		e.Outcome = OutcomeForStatus(status)
	}
	if c != nil && c.Writer != nil {
		e.HTTPStatus = c.Writer.Status()
	}
	e.Metadata = metadata
	Record(database.DB, e)
	Mark(c)
}

// LogAuthFailure records a failed or denied authentication attempt. The
// attempted username is kept as the actor snapshot; credentials are never
// included.
func LogAuthFailure(c *gin.Context, action, username, summary, outcome, reason string, extra map[string]any) {
	e := FromRequest(c)
	e.ActorType = "anonymous"
	e.ActorID = 0
	e.ActorUsername = username
	e.ActorRole = ""
	e.AuthMethod = "password"
	e.Action = action
	e.EntityType = "user"
	e.EntityID = ""
	e.Summary = summary
	e.Outcome = outcome
	if e.Outcome == "" {
		e.Outcome = OutcomeFailure
	}
	if c != nil && c.Writer != nil {
		e.HTTPStatus = c.Writer.Status()
	}
	meta := map[string]any{}
	for k, v := range extra {
		meta[k] = v
	}
	if reason != "" {
		meta["reason"] = reason
	}
	e.Metadata = meta
	Record(database.DB, e)
	Mark(c)
}

// SummaryOrderLines renders the human-readable "2× Reuben, 1× Club" fragment.
func SummaryOrderLines(lines []map[string]any) string {
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		title, _ := line["title"].(string)
		if title == "" {
			title = "item"
		}
		qty := 1
		switch v := line["quantity"].(type) {
		case int:
			qty = v
		case int64:
			qty = int(v)
		case float64:
			qty = int(v)
		}
		parts = append(parts, fmt.Sprintf("%d× %s", qty, title))
	}
	if len(parts) == 0 {
		return "no items"
	}
	return strings.Join(parts, ", ")
}

// LogForUser writes an explicit audit record attributed to u even when the
// request context does not carry the account yet (signup, login, OIDC, mobile
// exchange). authMethod overrides the session-derived value when non-empty.
func LogForUser(c *gin.Context, u *database.User, authMethod, action, entityType, entityID, summary, outcome string, metadata map[string]any) {
	e := FromRequest(c)
	if u != nil {
		e.ActorType = ActorTypeOf(u)
		e.ActorID = u.ID
		e.ActorUsername = u.Username
		e.ActorRole = RoleOf(u)
	}
	if authMethod != "" {
		e.AuthMethod = authMethod
	}
	e.Action = action
	e.EntityType = entityType
	e.EntityID = entityID
	e.Summary = summary
	e.Outcome = outcome
	if e.Outcome == "" {
		e.Outcome = OutcomeSuccess
	}
	if c != nil && c.Writer != nil {
		e.HTTPStatus = c.Writer.Status()
	}
	e.Metadata = metadata
	Record(database.DB, e)
	Mark(c)
}
