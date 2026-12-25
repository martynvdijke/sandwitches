package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/database"
)

// MCPTokenEnv names the optional deployment token for the MCP endpoint. While
// non-empty it authenticates as an operator (staff) principal with read, write
// and staff scopes and no owning user. Personal tokens from the api_tokens
// table authenticate as their active owning user with the token's scopes.
const MCPTokenEnv = "SANDWITCHES_MCP_TOKEN"

const mcpPrincipalKey = "mcp_principal"

// MCPPrincipal is the authenticated caller of /api/mcp.
type MCPPrincipal struct {
	Scope   string
	IsStaff bool
	// UserID is set when a token belongs to one user; zero for the shared
	// deployment token, which is not tied to an account.
	UserID  uint
	Subject string
	// Scopes are the capabilities granted to this token: read, write, staff.
	Scopes []string
	// User is the live owner row for personal tokens. Nil for the deployment
	// token.
	User *database.User
}

// HasScope reports whether the principal carries scope.
func (p *MCPPrincipal) HasScope(scope string) bool {
	if p == nil {
		return false
	}
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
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

// MCPAuth guards /api/mcp with bearer tokens only. A non-empty deployment
// token (SANDWITCHES_MCP_TOKEN) maps to an operator/staff principal; otherwise
// the bearer is looked up as a hashed personal token in api_tokens and mapped
// to its active owner with the token's scopes. Browser sessions, cookies, CSRF
// tokens and OIDC redirects never apply to this route.
func MCPAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := mcpBearer(c)
		if raw == "" {
			abortMCPUnauthorized(c)
			return
		}

		if expected := os.Getenv(MCPTokenEnv); expected != "" && mcpTokenEqual(raw, expected) {
			c.Set(mcpPrincipalKey, &MCPPrincipal{
				Scope:   "operator",
				IsStaff: true,
				Scopes:  []string{"read", "write", "staff"},
				Subject: "operator",
			})
			c.Next()
			return
		}

		if database.DB == nil {
			abortMCPUnauthorized(c)
			return
		}
		token, err := database.LookupAPIToken(database.DB, raw)
		if err != nil {
			abortMCPUnauthorized(c)
			return
		}
		var user database.User
		if err := database.DB.First(&user, token.UserID).Error; err != nil || !user.IsActive {
			abortMCPUnauthorized(c)
			return
		}
		scopeSet := database.ParseAPITokenScopes(token.Scopes)
		scopes := make([]string, 0, len(scopeSet))
		for _, scope := range database.APITokenScopes {
			if scopeSet[scope] {
				scopes = append(scopes, scope)
			}
		}
		principal := &MCPPrincipal{
			Scope:   "user",
			UserID:  user.ID,
			Subject: user.Username,
			Scopes:  scopes,
			User:    &user,
		}
		principal.IsStaff = user.IsStaff && scopeSet["staff"]
		c.Set(mcpPrincipalKey, principal)
		c.Next()
	}
}
