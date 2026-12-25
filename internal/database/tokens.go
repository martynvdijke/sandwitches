package database

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

// APITokenScopes are the scopes a personal MCP API token may carry.
var APITokenScopes = []string{"read", "write", "staff"}

// HashAPIToken returns the lowercase hex SHA-256 digest stored for a raw token.
func HashAPIToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// ParseAPITokenScopes splits a stored comma-separated scope list into a set.
func ParseAPITokenScopes(stored string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(stored, ",") {
		scope := strings.ToLower(strings.TrimSpace(part))
		if scope != "" {
			out[scope] = true
		}
	}
	return out
}

// NormalizeAPITokenScopes validates, lowercases, deduplicates and sorts scopes.
func NormalizeAPITokenScopes(scopes []string) ([]string, error) {
	seen := map[string]bool{}
	for _, scope := range scopes {
		scope = strings.ToLower(strings.TrimSpace(scope))
		if scope == "" {
			continue
		}
		allowed := false
		for _, valid := range APITokenScopes {
			if scope == valid {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, fmt.Errorf("unknown scope %q; allowed scopes are read, write and staff", scope)
		}
		seen[scope] = true
	}
	if len(seen) == 0 {
		return nil, errors.New("at least one scope is required")
	}
	out := make([]string, 0, len(seen))
	for scope := range seen {
		out = append(out, scope)
	}
	sort.Strings(out)
	return out, nil
}

// CreateAPIToken mints a random personal bearer token and stores only its
// SHA-256 hash. The raw token is returned once and cannot be recovered later.
func CreateAPIToken(db *gorm.DB, userID uint, name string, scopes []string) (string, *APIToken, error) {
	if db == nil {
		return "", nil, errors.New("database not initialized")
	}
	if userID == 0 {
		return "", nil, errors.New("user id is required")
	}
	var user User
	if err := db.First(&user, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil, errors.New("user not found")
		}
		return "", nil, err
	}
	normalized, err := NormalizeAPITokenScopes(scopes)
	if err != nil {
		return "", nil, err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, err
	}
	raw := "sw_" + base64.RawURLEncoding.EncodeToString(buf)
	token := &APIToken{
		UserID:    userID,
		Name:      strings.TrimSpace(name),
		TokenHash: HashAPIToken(raw),
		Scopes:    strings.Join(normalized, ","),
	}
	if err := db.Create(token).Error; err != nil {
		return "", nil, err
	}
	return raw, token, nil
}

// LookupAPIToken resolves a raw token to an active (non-revoked) token row.
// It returns gorm.ErrRecordNotFound when no token matches.
func LookupAPIToken(db *gorm.DB, raw string) (*APIToken, error) {
	if db == nil || raw == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var token APIToken
	err := db.Where("token_hash = ? AND revoked_at IS NULL", HashAPIToken(raw)).First(&token).Error
	if err != nil {
		return nil, err
	}
	return &token, nil
}

// RevokeAPIToken marks a token as revoked and records when.
func RevokeAPIToken(db *gorm.DB, tokenID uint) error {
	if db == nil || tokenID == 0 {
		return errors.New("token id is required")
	}
	now := time.Now()
	return db.Model(&APIToken{}).Where("id = ? AND revoked_at IS NULL", tokenID).
		Updates(map[string]interface{}{"revoked_at": now, "updated_at": now}).Error
}
