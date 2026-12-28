package audit

import (
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/database"
)

// fallbackSkipPaths are mutating routes whose audit is written explicitly only
// on meaningful state changes (polling every few seconds would flood the log).
var fallbackSkipPaths = map[string]bool{
	"/api/auth/device/poll": true,
}

// Mutating reports whether method can change server state.
func Mutating(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// routeSlug converts a route template into dotted action tokens.
// "/api/v1/orders/:id" becomes "api.v1.orders.id".
func routeSlug(route string) string {
	var b strings.Builder
	lastDot := true
	for _, r := range route {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
			lastDot = false
			continue
		}
		if !lastDot {
			b.WriteByte('.')
			lastDot = true
		}
	}
	return strings.Trim(b.String(), ".")
}

// Middleware records a generic fallback audit row for any mutating request that
// did not write an explicit record during its handler. It must run after
// OptionalAuth so the authenticated actor is resolvable.
func Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		method := ""
		route := ""
		path := ""
		if c.Request != nil {
			method = strings.ToUpper(c.Request.Method)
			path = c.Request.URL.Path
			route = c.FullPath()
		}
		if !Mutating(method) || fallbackSkipPaths[path] {
			c.Next()
			return
		}

		c.Next()

		if IsRecorded(c) {
			return
		}
		if v, ok := c.Get(skipKey); ok {
			if skip, _ := v.(bool); skip {
				return
			}
		}

		status := c.Writer.Status()
		outcome := OutcomeForStatus(status)
		target := route
		if target == "" {
			target = path
		}
		slug := routeSlug(target)
		if slug == "" {
			slug = "unknown"
		}
		action := "http." + strings.ToLower(method) + "." + slug

		e := FromRequest(c)
		e.Action = action
		e.Outcome = outcome
		e.HTTPStatus = status
		who := e.ActorUsername
		if who == "" {
			who = "anonymous"
		}
		e.Summary = fmt.Sprintf("%s %s %s -> %d", who, method, target, status)
		meta := map[string]any{
			"method": method,
			"route":  target,
			"status": status,
		}
		if path != "" && path != target {
			meta["path"] = truncate(path, 300)
		}
		e.Metadata = meta
		Record(database.DB, e)
	}
}
