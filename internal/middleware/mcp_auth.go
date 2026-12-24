package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
)

// MCPTokenEnv names the deployment token for the read-only MCP endpoint. The
// token is active only while the variable is non-empty; an unset or blank
// value leaves /api/mcp rejecting every request.
const MCPTokenEnv = "SANDWITCHES_MCP_TOKEN"

const mcpPrincipalKey = "mcp_principal"

// MCPPrincipal is the authenticated caller of /api/mcp. The deployment token
// carries read-only operator (staff) scope: it can read every recipe, tag,
// order and aggregate statistic, but never account secrets.
type MCPPrincipal struct {
	Scope   string
	IsStaff bool
	// UserID is set when a token belongs to one user; zero for the shared
	// deployment token, which is not tied to an account.
	UserID  uint
	Subject string
}

// GetMCPPrincipal returns the caller attached by MCPAuth, or nil.
func GetMCPPrincipal(c *gin.Context) *MCPPrincipal {
	if v, exists := c.Get(mcpPrincipalKey); exists {
		if p, ok := v.(*MCPPrincipal); ok {
			return p
		}
	}
	return nil
}

// mcpBearer extracts the token from an "Authorization: Bearer <token>"
// header. Only the bearer scheme is accepted; script and cookie auth are not.
func mcpBearer(c *gin.Context) string {
	header := strings.TrimSpace(c.GetHeader("Authorization"))
	if header == "" {
		return ""
	}
	scheme, rest, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	token := strings.TrimSpace(rest)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return ""
	}
	return token
}

// mcpTokenEqual compares SHA-256 digests in constant time so neither the
// token contents nor its length leak through timing.
func mcpTokenEqual(got, want string) bool {
	gh := sha256.Sum256([]byte(got))
	wh := sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(gh[:], wh[:]) == 1
}

func abortMCPUnauthorized(c *gin.Context) {
	c.Header("WWW-Authenticate", "Bearer")
	c.Header("Cache-Control", "no-store")
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
		"jsonrpc": "2.0",
		"id":      nil,
		"error": gin.H{
			"code":    -32001,
			"message": "unauthorized",
		},
	})
}

// MCPAuth guards /api/mcp with the deployment bearer token only. Browser
// sessions, CSRF tokens and OIDC redirects never apply to this route.
func MCPAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		expected := os.Getenv(MCPTokenEnv)
		raw := mcpBearer(c)
		if expected == "" || raw == "" || !mcpTokenEqual(raw, expected) {
			abortMCPUnauthorized(c)
			return
		}
		c.Set(mcpPrincipalKey, &MCPPrincipal{
			Scope:   "operator",
			IsStaff: true,
		})
		c.Next()
	}
}
