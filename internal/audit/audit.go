// Package audit implements the append-only account and operation audit trail.
//
// Explicit, semantically rich records are written by handlers via Log/LogOutcome.
// Middleware supplies a generic fallback for any mutating request that did not
// write one, so no state-changing route is silently unaudited. Secrets are never
// stored: callers pass allow-listed metadata and Record strips sensitive keys as
// a second line of defence.
package audit

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/martynvdijke/sandwitches-go/internal/database"
	"gorm.io/gorm"
)

// Outcomes stored in audit_logs.outcome.
const (
	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
	OutcomeDenied  = "denied"
)

// Entry is the complete set of audit fields a caller may supply.
type Entry struct {
	CreatedAt     time.Time
	ActorType     string
	ActorID       uint
	ActorUsername string
	ActorRole     string
	AuthMethod    string
	IP            string
	UserAgent     string
	Action        string
	EntityType    string
	EntityID      string
	Summary       string
	Metadata      map[string]any
	Outcome       string
	HTTPStatus    int
}

// truncate shortens s to at most max runes.
func truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// Record persists one audit row. It is best-effort: a failure to audit must not
// break the business operation that was already performed.
func Record(db *gorm.DB, e Entry) {
	if db == nil {
		return
	}
	created := e.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	created = created.UTC()

	outcome := strings.ToLower(strings.TrimSpace(e.Outcome))
	switch outcome {
	case OutcomeSuccess, OutcomeFailure, OutcomeDenied:
	default:
		if e.HTTPStatus >= 400 {
			outcome = OutcomeForStatus(e.HTTPStatus)
		} else {
			outcome = OutcomeSuccess
		}
	}

	actorType := strings.ToLower(strings.TrimSpace(e.ActorType))
	if actorType == "" {
		actorType = "anonymous"
	}

	metaJSON := ""
	if len(e.Metadata) > 0 {
		if b, err := json.Marshal(sanitizeMetadata(e.Metadata)); err == nil && len(b) > 2 {
			metaJSON = string(b)
		}
	}

	row := database.AuditLog{
		CreatedAt:     created,
		ActorType:     truncate(actorType, 30),
		ActorID:       e.ActorID,
		ActorUsername: truncate(e.ActorUsername, 150),
		ActorRole:     truncate(strings.TrimSpace(e.ActorRole), 30),
		AuthMethod:    truncate(strings.TrimSpace(e.AuthMethod), 30),
		IP:            truncate(strings.TrimSpace(e.IP), 100),
		UserAgent:     truncate(e.UserAgent, 512),
		Action:        truncate(strings.TrimSpace(e.Action), 120),
		EntityType:    truncate(strings.TrimSpace(e.EntityType), 60),
		EntityID:      truncate(strings.TrimSpace(e.EntityID), 64),
		Summary:       truncate(e.Summary, 2000),
		Metadata:      metaJSON,
		Outcome:       outcome,
		HTTPStatus:    e.HTTPStatus,
	}
	_ = db.Create(&row).Error
}

// OutcomeForStatus maps an HTTP status to the audit outcome vocabulary.
func OutcomeForStatus(status int) string {
	switch {
	case status == 401 || status == 403:
		return OutcomeDenied
	case status >= 400:
		return OutcomeFailure
	default:
		return OutcomeSuccess
	}
}

// sensitiveKeyParts are substrings that mark a metadata key as secret-bearing.
// Keys matching any of them are dropped before storage.
var sensitiveKeyParts = []string{
	"password", "passwd", "token", "secret", "cookie", "authorization",
	"serviceaccount", "service_account", "private_key", "privatekey",
	"api_key", "apikey", "credential", "session_id", "sessionid", "hash",
}

func isSensitiveKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	k = strings.NewReplacer("-", "_", " ", "_").Replace(k)
	for _, part := range sensitiveKeyParts {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

// sanitizeMetadata round-trips the metadata through JSON and removes any field
// whose key looks secret-bearing. Strings are bounded so a single field cannot
// bloat or leak a whole document.
func sanitizeMetadata(in map[string]any) any {
	raw, err := json.Marshal(in)
	if err != nil {
		return map[string]any{}
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return cleanValue(out, 0)
}

func cleanValue(v any, depth int) any {
	if depth > 8 {
		return nil
	}
	switch val := v.(type) {
	case map[string]any:
		clean := make(map[string]any, len(val))
		for k, item := range val {
			if isSensitiveKey(k) {
				continue
			}
			clean[k] = cleanValue(item, depth+1)
		}
		return clean
	case []any:
		clean := make([]any, 0, len(val))
		for _, item := range val {
			clean = append(clean, cleanValue(item, depth+1))
		}
		return clean
	case string:
		return truncate(val, 1000)
	default:
		return v
	}
}
