package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/database"
)

func apiSend(t *testing.T, r *gin.Engine, method, path string, body interface{}, sessionCookie string) *httptest.ResponseRecorder {
	t.Helper()
	jsonBody, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(method, path, strings.NewReader(string(jsonBody)))
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set("User-Agent", "sandwitches-api-test")
	req.Header.Set("Content-Type", "application/json")
	if sessionCookie != "" {
		req.AddCookie(&http.Cookie{Name: "sandwitches_session", Value: sessionCookie})
	}
	r.ServeHTTP(w, req)
	return w
}

func apiLatestAudit(t *testing.T, action string) database.AuditLog {
	t.Helper()
	var row database.AuditLog
	if err := database.DB.Where("action = ?", action).Order("id DESC").First(&row).Error; err != nil {
		t.Fatalf("no audit row for action %q: %v", action, err)
	}
	return row
}

func apiAuditMeta(t *testing.T, row database.AuditLog) map[string]any {
	t.Helper()
	var meta map[string]any
	if err := json.Unmarshal([]byte(row.Metadata), &meta); err != nil {
		t.Fatalf("invalid audit metadata: %v (%s)", err, row.Metadata)
	}
	return meta
}

func TestAPIOrderAndCartAuditRecords(t *testing.T) {
	r, cleanup := setupAPITest(t)
	defer cleanup()

	buyer := createAPIUser(t, "api_audit_buyer", false)
	staff := createAPIUser(t, "api_audit_staff", true)
	price := 6.5
	recipe := database.Recipe{
		Title:        "API Audit Sandwich",
		Slug:         "api-audit-sandwich",
		Servings:     1,
		Price:        &price,
		IsApproved:   true,
		UploadedByID: &staff.ID,
	}
	if err := database.DB.Create(&recipe).Error; err != nil {
		t.Fatalf("create recipe: %v", err)
	}

	buyerCookie := loginAPIUser(t, r, buyer.Username)

	// Order through the JSON API records account, IP, recipe line and order id.
	w := apiPost(t, r, "/api/v1/orders", map[string]any{"recipe_id": recipe.ID}, buyerCookie)
	if w.Code != http.StatusCreated {
		t.Fatalf("create order returned %d: %s", w.Code, w.Body.String())
	}
	var order database.Order
	if err := database.DB.Where("user_id = ?", buyer.ID).Order("id DESC").First(&order).Error; err != nil {
		t.Fatalf("order not persisted: %v", err)
	}
	row := apiLatestAudit(t, "order.create")
	if row.ActorID != buyer.ID || row.ActorUsername != buyer.Username || row.ActorRole != "user" {
		t.Errorf("order audit actor wrong: %+v", row)
	}
	if row.EntityType != "order" || row.EntityID != strconv.FormatUint(uint64(order.ID), 10) {
		t.Errorf("order audit entity wrong: %+v", row)
	}
	if row.AuthMethod != "session" || row.Outcome != "success" || row.IP == "" {
		t.Errorf("order audit auth/outcome/ip wrong: %+v", row)
	}
	if !strings.Contains(row.Summary, buyer.Username+" placed order #"+strconv.FormatUint(uint64(order.ID), 10)) ||
		!strings.Contains(row.Summary, "1× API Audit Sandwich") {
		t.Errorf("order audit summary wrong: %q", row.Summary)
	}
	meta := apiAuditMeta(t, row)
	lines, _ := meta["lines"].([]any)
	if len(lines) != 1 {
		t.Fatalf("order audit lines wrong: %v", meta["lines"])
	}
	line := lines[0].(map[string]any)
	if line["title"] != "API Audit Sandwich" || line["quantity"].(float64) != 1 || line["recipe_id"].(float64) != float64(recipe.ID) {
		t.Errorf("order audit line wrong: %v", line)
	}
	if meta["total"].(float64) != 6.5 {
		t.Errorf("order audit total wrong: %v", meta["total"])
	}

	// Cart add, update, remove each carry recipe id/title and quantity.
	addW := apiPost(t, r, "/api/v1/cart", map[string]any{"recipe_id": recipe.ID, "quantity": 2}, buyerCookie)
	if addW.Code != http.StatusCreated {
		t.Fatalf("cart add returned %d: %s", addW.Code, addW.Body.String())
	}
	var cartResp struct {
		ID uint `json:"id"`
	}
	json.Unmarshal(addW.Body.Bytes(), &cartResp)
	if cartResp.ID == 0 {
		t.Fatalf("cart response missing id: %s", addW.Body.String())
	}
	addRow := apiLatestAudit(t, "cart.item.add")
	if addRow.EntityType != "cart_item" || addRow.EntityID != strconv.FormatUint(uint64(cartResp.ID), 10) {
		t.Errorf("cart add audit entity wrong: %+v", addRow)
	}
	addMeta := apiAuditMeta(t, addRow)
	if addMeta["title"] != "API Audit Sandwich" || addMeta["quantity"].(float64) != 2 {
		t.Errorf("cart add audit metadata wrong: %v", addMeta)
	}

	updW := apiSend(t, r, http.MethodPatch, "/api/v1/cart/"+strconv.FormatUint(uint64(cartResp.ID), 10), map[string]any{"quantity": 3}, buyerCookie)
	if updW.Code != http.StatusOK {
		t.Fatalf("cart update returned %d: %s", updW.Code, updW.Body.String())
	}
	updRow := apiLatestAudit(t, "cart.item.update")
	updMeta := apiAuditMeta(t, updRow)
	if updMeta["title"] != "API Audit Sandwich" || updMeta["quantity"].(float64) != 3 || updMeta["previous_quantity"].(float64) != 2 {
		t.Errorf("cart update audit metadata wrong: %v", updMeta)
	}

	delW := apiSend(t, r, http.MethodDelete, "/api/v1/cart/"+strconv.FormatUint(uint64(cartResp.ID), 10), map[string]any{}, buyerCookie)
	if delW.Code != http.StatusNoContent {
		t.Fatalf("cart delete returned %d: %s", delW.Code, delW.Body.String())
	}
	remRow := apiLatestAudit(t, "cart.item.remove")
	if remRow.EntityType != "cart_item" || !strings.Contains(remRow.Summary, "API Audit Sandwich") {
		t.Errorf("cart remove audit wrong: %+v", remRow)
	}
}

func TestAPIOrderStatusAuditAndDeniedFallback(t *testing.T) {
	r, cleanup := setupAPITest(t)
	defer cleanup()

	buyer := createAPIUser(t, "api_status_buyer", false)
	staff := createAPIUser(t, "api_status_staff", true)
	recipe := database.Recipe{Title: "Status API Rec", Slug: "status-api-rec", Servings: 1, IsApproved: true}
	database.DB.Create(&recipe)

	buyerCookie := loginAPIUser(t, r, buyer.Username)
	W := apiPost(t, r, "/api/v1/orders", map[string]any{"recipe_id": recipe.ID}, buyerCookie)
	if W.Code != http.StatusCreated {
		t.Fatalf("order create returned %d", W.Code)
	}
	var order database.Order
	database.DB.Where("user_id = ?", buyer.ID).Order("id DESC").First(&order)
	orderPath := "/api/v1/orders/" + strconv.FormatUint(uint64(order.ID), 10)

	// A non-staff status change is denied and still recorded by the fallback.
	denied := apiSend(t, r, http.MethodPatch, orderPath, map[string]any{"status": "MADE"}, buyerCookie)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-staff status change, got %d", denied.Code)
	}
	deniedRow := apiLatestAudit(t, "http.patch.api.v1.orders.id")
	if deniedRow.Outcome != "denied" || deniedRow.HTTPStatus != 403 {
		t.Errorf("denied fallback row wrong: %+v", deniedRow)
	}
	if deniedRow.ActorUsername != buyer.Username || deniedRow.ActorID != buyer.ID {
		t.Errorf("denied fallback actor wrong: %+v", deniedRow)
	}

	// A staff status change has a rich explicit record.
	staffCookie := loginAPIUser(t, r, staff.Username)
	ok := apiSend(t, r, http.MethodPatch, orderPath, map[string]any{"status": "MADE"}, staffCookie)
	if ok.Code != http.StatusOK {
		t.Fatalf("staff status change returned %d: %s", ok.Code, ok.Body.String())
	}
	row := apiLatestAudit(t, "order.status.update")
	if row.ActorID != staff.ID || row.ActorUsername != staff.Username || row.ActorRole != "staff" || row.ActorType != "admin" {
		t.Errorf("status update actor wrong: %+v", row)
	}
	if row.EntityType != "order" || row.EntityID != strconv.FormatUint(uint64(order.ID), 10) {
		t.Errorf("status update entity wrong: %+v", row)
	}
	meta := apiAuditMeta(t, row)
	if meta["from_status"] != "PENDING" || meta["to_status"] != "MADE" {
		t.Errorf("status update metadata wrong: %v", meta)
	}
}

func TestAPISettingsAuditRedactsSecrets(t *testing.T) {
	r, cleanup := setupAPITest(t)
	defer cleanup()

	staff := createAPIUser(t, "api_settings_staff", true)
	staffCookie := loginAPIUser(t, r, staff.Username)
	secret := "api-gotify-secret-777"
	w := apiPost(t, r, "/api/v1/settings", map[string]any{
		"site_name":    "Audited API Site",
		"gotify_token": secret,
		"log_level":    "DEBUG",
	}, staffCookie)
	if w.Code != http.StatusOK {
		t.Fatalf("settings update returned %d: %s", w.Code, w.Body.String())
	}
	row := apiLatestAudit(t, "settings.update")
	if row.ActorUsername != staff.Username || row.Outcome != "success" {
		t.Errorf("settings audit actor/outcome wrong: %+v", row)
	}
	meta := apiAuditMeta(t, row)
	changed, _ := meta["changed_fields"].([]any)
	foundToken := false
	for _, f := range changed {
		if f == "gotify_token" {
			foundToken = true
		}
	}
	if !foundToken {
		t.Errorf("settings audit should list gotify_token as changed: %v", meta)
	}
	var rows []database.AuditLog
	database.DB.Find(&rows)
	for _, r := range rows {
		blob := r.Summary + " " + r.Metadata
		if strings.Contains(blob, secret) {
			t.Errorf("audit trail leaked settings secret: %+v", r)
		}
	}
}
