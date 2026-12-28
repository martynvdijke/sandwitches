package audit

import (
	"strconv"
	"strings"
	"time"

	"github.com/martynvdijke/sandwitches-go/internal/database"
	"gorm.io/gorm"
)

// Filters narrows an audit log query. Empty fields are ignored.
type Filters struct {
	Actor      string
	Action     string
	EntityType string
	EntityID   string
	IP         string
	Outcome    string
	From       string
	To         string
	Limit      int
	Offset     int
}

// Page is one page of audit rows, newest first.
type Page struct {
	Items  []database.AuditLog `json:"items"`
	Total  int64               `json:"total"`
	Limit  int                 `json:"limit"`
	Offset int                 `json:"offset"`
}

// ParseTimeParam accepts YYYY-MM-DD, RFC3339 or the SQLite-style timestamp
// forms GORM writes, returning UTC.
func ParseTimeParam(raw string, endOfDay bool) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), true
		}
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		t = t.UTC()
		if endOfDay {
			return t.Add(24*time.Hour - time.Nanosecond), true
		}
		return t, true
	}
	return time.Time{}, false
}

// List returns audit rows newest first matching f, with pagination metadata.
func List(db *gorm.DB, f Filters) (Page, error) {
	page := Page{Limit: f.Limit, Offset: f.Offset}
	if db == nil {
		return page, nil
	}
	if page.Limit <= 0 {
		page.Limit = 50
	}
	if page.Limit > 200 {
		page.Limit = 200
	}
	if page.Offset < 0 {
		page.Offset = 0
	}

	query := db.Model(&database.AuditLog{})

	if actor := strings.TrimSpace(f.Actor); actor != "" {
		if id, err := strconv.ParseUint(actor, 10, 32); err == nil {
			query = query.Where("actor_id = ? OR actor_username LIKE ?", uint(id), "%"+actor+"%")
		} else {
			query = query.Where("actor_username LIKE ?", "%"+actor+"%")
		}
	}
	if action := strings.TrimSpace(f.Action); action != "" {
		if strings.Contains(action, "*") {
			query = query.Where("action LIKE ?", strings.ReplaceAll(action, "*", "%"))
		} else {
			query = query.Where("action = ?", action)
		}
	}
	if et := strings.TrimSpace(f.EntityType); et != "" {
		query = query.Where("entity_type = ?", et)
	}
	if eid := strings.TrimSpace(f.EntityID); eid != "" {
		query = query.Where("entity_id = ?", eid)
	}
	if ip := strings.TrimSpace(f.IP); ip != "" {
		query = query.Where("ip = ?", ip)
	}
	if outcome := strings.ToLower(strings.TrimSpace(f.Outcome)); outcome != "" {
		query = query.Where("outcome = ?", outcome)
	}
	if from, ok := ParseTimeParam(f.From, false); ok {
		query = query.Where("created_at >= ?", from)
	}
	if to, ok := ParseTimeParam(f.To, true); ok {
		query = query.Where("created_at <= ?", to)
	}

	if err := query.Count(&page.Total).Error; err != nil {
		return page, err
	}
	items := []database.AuditLog{}
	if err := query.Order("created_at DESC, id DESC").
		Limit(page.Limit).Offset(page.Offset).Find(&items).Error; err != nil {
		return page, err
	}
	page.Items = items
	return page, nil
}
