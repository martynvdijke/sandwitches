package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/audit"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/utils"
)

// auditFiltersFromQuery reads the shared filter parameters from the request.
func auditFiltersFromQuery(c *gin.Context) audit.Filters {
	status := strings.TrimSpace(c.Query("status"))
	if status == "" {
		status = strings.TrimSpace(c.Query("outcome"))
	}
	return audit.Filters{
		Actor:      c.Query("actor"),
		Action:     c.Query("action"),
		EntityType: c.Query("entity_type"),
		EntityID:   c.Query("entity_id"),
		IP:         c.Query("ip"),
		Outcome:    status,
		From:       c.Query("from"),
		To:         c.Query("to"),
	}
}

// AdminAuditLogs renders the staff-only HTML audit viewer.
func AdminAuditLogs(c *gin.Context) {
	td := utils.NewTemplateData(c)
	page, perPage, offset := utils.GetPagination(c, 50)
	filters := auditFiltersFromQuery(c)
	filters.Limit = perPage
	filters.Offset = offset

	result, err := audit.List(database.DB, filters)
	if err != nil {
		result = audit.Page{Limit: perPage, Offset: offset}
	}
	pagination := utils.NewPagination(page, perPage, result.Total)

	c.HTML(http.StatusOK, "admin/audit_log.html", td.
		With("entries", result.Items).
		With("total", result.Total).
		With("pagination", pagination).
		With("filters", gin.H{
			"actor":       filters.Actor,
			"action":      filters.Action,
			"entity_type": filters.EntityType,
			"entity_id":   filters.EntityID,
			"ip":          filters.IP,
			"status":      filters.Outcome,
			"from":        filters.From,
			"to":          filters.To,
		}).
		ToGinH())
}

type auditEntryJSON struct {
	ID            uint   `json:"id"`
	CreatedAt     string `json:"created_at"`
	ActorType     string `json:"actor_type"`
	ActorID       uint   `json:"actor_id"`
	ActorUsername string `json:"actor_username"`
	ActorRole     string `json:"actor_role"`
	AuthMethod    string `json:"auth_method"`
	IP            string `json:"ip"`
	UserAgent     string `json:"user_agent"`
	Action        string `json:"action"`
	EntityType    string `json:"entity_type"`
	EntityID      string `json:"entity_id"`
	Summary       string `json:"summary"`
	Metadata      any    `json:"metadata,omitempty"`
	Status        string `json:"status"`
	Outcome       string `json:"outcome"`
	HTTPStatus    int    `json:"http_status"`
}

func auditEntryToJSON(row database.AuditLog) auditEntryJSON {
	var metadata any
	if strings.TrimSpace(row.Metadata) != "" {
		var parsed any
		if err := json.Unmarshal([]byte(row.Metadata), &parsed); err == nil {
			metadata = parsed
		}
	}
	return auditEntryJSON{
		ID:            row.ID,
		CreatedAt:     row.CreatedAt.UTC().Format(time.RFC3339),
		ActorType:     row.ActorType,
		ActorID:       row.ActorID,
		ActorUsername: row.ActorUsername,
		ActorRole:     row.ActorRole,
		AuthMethod:    row.AuthMethod,
		IP:            row.IP,
		UserAgent:     row.UserAgent,
		Action:        row.Action,
		EntityType:    row.EntityType,
		EntityID:      row.EntityID,
		Summary:       row.Summary,
		Metadata:      metadata,
		Status:        row.Outcome,
		Outcome:       row.Outcome,
		HTTPStatus:    row.HTTPStatus,
	}
}

// AdminAuditAPI serves the staff-only JSON audit query endpoint.
// Filters: actor, action, entity_type, entity_id, ip, status/outcome, from, to,
// limit, offset. Results are newest first.
func AdminAuditAPI(c *gin.Context) {
	filters := auditFiltersFromQuery(c)
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filters.Limit = n
		}
	}
	if v := c.Query("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			filters.Offset = n
		}
	}
	result, err := audit.List(database.DB, filters)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "Could not query audit log", "code": "server_error"})
		return
	}
	items := make([]auditEntryJSON, 0, len(result.Items))
	for _, row := range result.Items {
		items = append(items, auditEntryToJSON(row))
	}
	c.JSON(http.StatusOK, gin.H{
		"items":  items,
		"total":  result.Total,
		"limit":  result.Limit,
		"offset": result.Offset,
	})
}
