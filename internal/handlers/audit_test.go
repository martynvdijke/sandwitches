package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/martynvdijke/sandwitches-go/internal/database"
)

func latestAudit(t *testing.T, action string) database.AuditLog {
	t.Helper()
	var row database.AuditLog
	if err := database.DB.Where("action = ?", action).Order("id DESC").First(&row).Error; err != nil {
		t.Fatalf("no audit row for action %q: %v", action, err)
	}
	return row
}

func auditMetadata(t *testing.T, row database.AuditLog) map[string]any {
	t.Helper()
	if strings.TrimSpace(row.Metadata) == "" {
		return map[string]any{}
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(row.Metadata), &meta); err != nil {
		t.Fatalf("audit metadata is not valid JSON: %v (%s)", err, row.Metadata)
	}
	return meta
}

func TestAuditLoginSuccessAndFailure(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	user := createTestUser(t, "audit_login", "password123", false, false, "")

	// Failed login: the attempted username is snapshotted, never the password.
	client := newClient()
	badBody := url.Values{}
	badBody.Set("username", "audit_login")
	badBody.Set("password", "wrong-password-xyz")
	resp, err := client.PostForm(srv.URL+"/login", badBody)
	if err != nil {
		t.Fatalf("failed login request: %v", err)
	}
	resp.Body.Close()

	fail := latestAudit(t, "auth.login.failure")
	if fail.ActorUsername != "audit_login" {
		t.Errorf("failure actor_username = %q, want audit_login", fail.ActorUsername)
	}
	if fail.ActorType != "anonymous" || fail.ActorID != 0 {
		t.Errorf("failure actor should be anonymous: %+v", fail)
	}
	if fail.Outcome != "failure" || fail.AuthMethod != "password" {
		t.Errorf("failure outcome/auth_method wrong: %+v", fail)
	}
	if fail.IP == "" {
		t.Error("failure row has no IP")
	}
	if fail.EntityType != "user" {
		t.Errorf("failure entity_type = %q, want user", fail.EntityType)
	}
	failMeta := auditMetadata(t, fail)
	if failMeta["reason"] != "invalid_credentials" {
		t.Errorf("failure metadata reason = %v", failMeta["reason"])
	}

	// Successful login records the account actor and role snapshot.
	successClient := newClient()
	loginUser(t, srv, successClient, "audit_login", "password123")
	success := latestAudit(t, "auth.login.success")
	if success.ActorID != user.ID || success.ActorUsername != "audit_login" {
		t.Errorf("success actor wrong: %+v", success)
	}
	if success.ActorType != "user" || success.ActorRole != "user" {
		t.Errorf("success actor type/role wrong: %+v", success)
	}
	if success.AuthMethod != "password" || success.Outcome != "success" {
		t.Errorf("success auth/outcome wrong: %+v", success)
	}
	if success.EntityType != "user" || success.EntityID != strconv.FormatUint(uint64(user.ID), 10) {
		t.Errorf("success entity wrong: %+v", success)
	}
	if success.IP == "" || success.UserAgent == "" {
		t.Errorf("success should capture IP and user agent: %+v", success)
	}

	// Nothing secret from the login attempts may persist anywhere in the rows.
	var rows []database.AuditLog
	database.DB.Find(&rows)
	for _, row := range rows {
		blob := row.Summary + " " + row.Metadata + " " + row.UserAgent
		for _, secret := range []string{"password123", "wrong-password-xyz", "$2a$", "$2b$"} {
			if strings.Contains(blob, secret) {
				t.Errorf("audit row leaked %q: %+v", secret, row)
			}
		}
	}
}

func TestAuditCheckoutOrderRecord(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	user := createTestUser(t, "audit_buyer", "password123", false, false, "")
	admin := createTestUser(t, "audit_chef", "password123", true, true, "admin")

	p1, p2 := 5.5, 7.0
	reuben := createTestRecipe(t, "Reuben", admin, true)
	reuben.Price = &p1
	database.DB.Save(reuben)
	club := createTestRecipe(t, "Club", admin, true)
	club.Price = &p2
	database.DB.Save(club)

	client := newClient()
	loginUser(t, srv, client, "audit_buyer", "password123")
	csrfToken := getCSRFToken(t, srv, client)

	for _, recipeID := range []uint{reuben.ID, club.ID} {
		form := url.Values{}
		form.Set("csrf_token", csrfToken)
		resp, err := client.PostForm(srv.URL+fmt.Sprintf("/cart/add/%d", recipeID), form)
		if err != nil {
			t.Fatalf("add to cart failed: %v", err)
		}
		resp.Body.Close()
	}

	var clubItem database.CartItem
	if err := database.DB.Where("user_id = ? AND recipe_id = ?", user.ID, club.ID).First(&clubItem).Error; err != nil {
		t.Fatalf("cart item missing: %v", err)
	}
	updateForm := url.Values{}
	updateForm.Set("csrf_token", csrfToken)
	updateForm.Set("quantity", "2")
	resp, err := client.PostForm(srv.URL+fmt.Sprintf("/cart/update/%d", clubItem.ID), updateForm)
	if err != nil {
		t.Fatalf("cart update failed: %v", err)
	}
	resp.Body.Close()

	checkoutForm := url.Values{}
	checkoutForm.Set("csrf_token", csrfToken)
	resp, err = client.PostForm(srv.URL+"/cart/checkout", checkoutForm)
	if err != nil {
		t.Fatalf("checkout failed: %v", err)
	}
	resp.Body.Close()

	var order database.Order
	if err := database.DB.Preload("Items.Recipe").Where("user_id = ?", user.ID).First(&order).Error; err != nil {
		t.Fatalf("order not created: %v", err)
	}

	// Cart add/update events carry recipe id, title and quantities.
	var addRows []database.AuditLog
	database.DB.Where("action = ?", "cart.item.add").Order("id ASC").Find(&addRows)
	if len(addRows) != 2 {
		t.Fatalf("expected 2 cart add audit rows, got %d", len(addRows))
	}
	addedTitles := map[string]bool{}
	for _, addRow := range addRows {
		if addRow.EntityType != "cart_item" || addRow.ActorUsername != "audit_buyer" {
			t.Errorf("cart add row wrong: %+v", addRow)
		}
		addMeta := auditMetadata(t, addRow)
		title, _ := addMeta["title"].(string)
		addedTitles[title] = true
		if addMeta["quantity"].(float64) != 1 || addMeta["recipe_id"] == nil {
			t.Errorf("cart add metadata wrong: %v", addMeta)
		}
	}
	if !addedTitles["Reuben"] || !addedTitles["Club"] {
		t.Errorf("cart add metadata missing recipe titles: %v", addedTitles)
	}

	updRow := latestAudit(t, "cart.item.update")
	updMeta := auditMetadata(t, updRow)
	if updMeta["title"] != "Club" || updMeta["quantity"].(float64) != 2 || updMeta["previous_quantity"].(float64) != 1 {
		t.Errorf("cart update metadata wrong: %v", updMeta)
	}

	// Order event identifies the account, the order id and every line.
	row := latestAudit(t, "order.create")
	if row.ActorID != user.ID || row.ActorUsername != "audit_buyer" || row.ActorRole != "user" {
		t.Errorf("order actor wrong: %+v", row)
	}
	if row.EntityType != "order" || row.EntityID != strconv.FormatUint(uint64(order.ID), 10) {
		t.Errorf("order entity wrong: %+v", row)
	}
	if row.Outcome != "success" || row.IP == "" {
		t.Errorf("order outcome/IP wrong: %+v", row)
	}
	if !strings.Contains(row.Summary, "audit_buyer placed order #"+strconv.FormatUint(uint64(order.ID), 10)) ||
		!strings.Contains(row.Summary, "1× Reuben") || !strings.Contains(row.Summary, "2× Club") {
		t.Errorf("order summary missing actor/items: %q", row.Summary)
	}
	meta := auditMetadata(t, row)
	if meta["order_id"].(float64) != float64(order.ID) || meta["total"].(float64) != 19.5 {
		t.Errorf("order metadata order_id/total wrong: %v", meta)
	}
	lines, ok := meta["lines"].([]any)
	if !ok || len(lines) != 2 {
		t.Fatalf("order metadata lines wrong: %v", meta["lines"])
	}
	seen := map[string]float64{}
	for _, raw := range lines {
		line, _ := raw.(map[string]any)
		title, _ := line["title"].(string)
		qty, _ := line["quantity"].(float64)
		seen[title] = qty
	}
	if seen["Reuben"] != 1 || seen["Club"] != 2 {
		t.Errorf("order lines titles/quantities wrong: %v", seen)
	}
}

func TestAuditAdminOrderStatusQueryAPIAndViewer(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	admin := createTestUser(t, "audit_admin", "password123", true, true, "admin")
	buyer := createTestUser(t, "audit_customer", "password123", false, false, "")
	recipe := createTestRecipe(t, "StatusRec", admin, true)
	order := database.Order{UserID: buyer.ID, Status: "PENDING", TotalPrice: 9}
	database.DB.Create(&order)
	database.DB.Create(&database.OrderItem{OrderID: order.ID, RecipeID: recipe.ID, Quantity: 1, Price: 9})

	adminClient := newClient()
	loginUser(t, srv, adminClient, "audit_admin", "password123")
	csrfToken := getCSRFToken(t, srv, adminClient)

	statusForm := url.Values{}
	statusForm.Set("csrf_token", csrfToken)
	statusForm.Set("status", "SHIPPED")
	resp, err := adminClient.PostForm(srv.URL+fmt.Sprintf("/dashboard/orders/%d/status", order.ID), statusForm)
	if err != nil {
		t.Fatalf("order status request failed: %v", err)
	}
	resp.Body.Close()

	row := latestAudit(t, "order.status.update")
	if row.ActorID != admin.ID || row.ActorUsername != "audit_admin" || row.ActorRole != "superuser" || row.ActorType != "admin" {
		t.Errorf("order status actor snapshot wrong: %+v", row)
	}
	if row.EntityType != "order" || row.EntityID != strconv.FormatUint(uint64(order.ID), 10) {
		t.Errorf("order status entity wrong: %+v", row)
	}
	meta := auditMetadata(t, row)
	if meta["from_status"] != "PENDING" || meta["to_status"] != "SHIPPED" {
		t.Errorf("order status metadata wrong: %v", meta)
	}

	// Admin JSON API: authenticated, filtered, newest first.
	resp, err = adminClient.Get(srv.URL + "/api/admin/audit?action=order.status.update&actor=audit_admin")
	if err != nil {
		t.Fatalf("audit API request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("audit API returned %d", resp.StatusCode)
	}
	var payload struct {
		Items []struct {
			Action        string         `json:"action"`
			ActorUsername string         `json:"actor_username"`
			ActorRole     string         `json:"actor_role"`
			EntityType    string         `json:"entity_type"`
			EntityID      string         `json:"entity_id"`
			Summary       string         `json:"summary"`
			Outcome       string         `json:"outcome"`
			Status        string         `json:"status"`
			Metadata      map[string]any `json:"metadata"`
			IP            string         `json:"ip"`
			CreatedAt     string         `json:"created_at"`
		} `json:"items"`
		Total  int64 `json:"total"`
		Limit  int   `json:"limit"`
		Offset int   `json:"offset"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode audit API: %v", err)
	}
	if payload.Total != 1 || len(payload.Items) != 1 {
		t.Fatalf("expected 1 filtered audit item, got total=%d items=%d", payload.Total, len(payload.Items))
	}
	item := payload.Items[0]
	if item.Action != "order.status.update" || item.ActorUsername != "audit_admin" || item.ActorRole != "superuser" {
		t.Errorf("API item fields wrong: %+v", item)
	}
	if item.Status != "success" || item.Outcome != "success" || item.Metadata["to_status"] != "SHIPPED" {
		t.Errorf("API item outcome/metadata wrong: %+v", item)
	}
	if item.CreatedAt == "" || item.IP == "" {
		t.Errorf("API item missing created_at/ip: %+v", item)
	}

	// Entity and IP filters combine.
	resp2, err := adminClient.Get(srv.URL + "/api/admin/audit?entity_type=order&entity_id=" + strconv.FormatUint(uint64(order.ID), 10))
	if err != nil {
		t.Fatalf("entity-filtered audit API request failed: %v", err)
	}
	defer resp2.Body.Close()
	var payload2 struct {
		Total int64 `json:"total"`
	}
	json.NewDecoder(resp2.Body).Decode(&payload2)
	if payload2.Total != 1 {
		t.Errorf("entity filter expected 1, got %d", payload2.Total)
	}

	resp3, err := adminClient.Get(srv.URL + "/api/admin/audit?action=does.not.exist")
	if err != nil {
		t.Fatalf("no-match audit API request failed: %v", err)
	}
	defer resp3.Body.Close()
	var payload3 struct {
		Total int64 `json:"total"`
	}
	json.NewDecoder(resp3.Body).Decode(&payload3)
	if payload3.Total != 0 {
		t.Errorf("nomatch filter expected 0, got %d", payload3.Total)
	}

	// Audit data is never exposed unauthenticated or to non-staff accounts.
	anonResp, err := newClient().Get(srv.URL + "/api/admin/audit")
	if err != nil {
		t.Fatalf("anonymous audit API request failed: %v", err)
	}
	anonResp.Body.Close()
	if anonResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("anonymous audit API status = %d, want 401", anonResp.StatusCode)
	}

	buyerClient := newClient()
	loginUser(t, srv, buyerClient, "audit_customer", "password123")
	buyerResp, err := buyerClient.Get(srv.URL + "/api/admin/audit")
	if err != nil {
		t.Fatalf("buyer audit API request failed: %v", err)
	}
	buyerResp.Body.Close()
	if buyerResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("non-staff audit API status = %d, want 401", buyerResp.StatusCode)
	}

	viewerResp, err := adminClient.Get(srv.URL + "/dashboard/audit?action=order.status.update&actor=audit_admin")
	if err != nil {
		t.Fatalf("audit viewer request failed: %v", err)
	}
	body := make([]byte, 0)
	buf := make([]byte, 4096)
	for {
		n, rerr := viewerResp.Body.Read(buf)
		body = append(body, buf[:n]...)
		if rerr != nil {
			break
		}
	}
	viewerResp.Body.Close()
	if viewerResp.StatusCode != http.StatusOK {
		t.Fatalf("audit viewer status = %d, want 200", viewerResp.StatusCode)
	}
	html := string(body)
	if !strings.Contains(html, "Audit Log") || !strings.Contains(html, "order.status.update") || !strings.Contains(html, "audit_admin") {
		t.Errorf("audit viewer did not render the matching entry")
	}

	filteredOut, _ := adminClient.Get(srv.URL + "/dashboard/audit?actor=nobody-matches")
	outBody := make([]byte, 4096)
	n, _ := filteredOut.Body.Read(outBody)
	filteredOut.Body.Close()
	if !strings.Contains(string(outBody[:n]), "No audit entries") {
		t.Errorf("audit viewer filter did not exclude other entries")
	}

	buyerViewer, err := buyerClient.Get(srv.URL + "/dashboard/audit")
	if err != nil {
		t.Fatalf("buyer viewer request failed: %v", err)
	}
	buyerViewer.Body.Close()
	if buyerViewer.StatusCode != http.StatusFound {
		t.Errorf("non-staff viewer status = %d, want redirect 302", buyerViewer.StatusCode)
	}
}

func TestAuditAdminRecipeLifecycleAndSettingsRedaction(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	createTestUser(t, "audit_recipe_admin", "password123", true, true, "admin")
	client := newClient()
	loginUser(t, srv, client, "audit_recipe_admin", "password123")
	csrfToken := getCSRFToken(t, srv, client)

	addForm := url.Values{}
	addForm.Set("csrf_token", csrfToken)
	addForm.Set("title", "Audit Special")
	addForm.Set("description", "desc")
	addForm.Set("ingredients", "bread")
	addForm.Set("instructions", "assemble")
	addForm.Set("servings", "2")
	addForm.Set("price", "4.5")
	addForm.Set("is_approved", "on")
	resp, err := client.PostForm(srv.URL+"/dashboard/recipes/add", addForm)
	if err != nil {
		t.Fatalf("recipe add failed: %v", err)
	}
	resp.Body.Close()

	var recipe database.Recipe
	if err := database.DB.Where("title = ?", "Audit Special").First(&recipe).Error; err != nil {
		t.Fatalf("recipe not created: %v", err)
	}
	createRow := latestAudit(t, "recipe.create")
	if createRow.EntityType != "recipe" || createRow.EntityID != strconv.FormatUint(uint64(recipe.ID), 10) {
		t.Errorf("recipe create row wrong: %+v", createRow)
	}
	if createRow.ActorUsername != "audit_recipe_admin" || createRow.ActorRole != "superuser" {
		t.Errorf("recipe create actor wrong: %+v", createRow)
	}

	editForm := url.Values{}
	editForm.Set("csrf_token", csrfToken)
	editForm.Set("title", "Audit Special v2")
	editForm.Set("description", "desc")
	editForm.Set("ingredients", "bread")
	editForm.Set("instructions", "assemble")
	editForm.Set("servings", "2")
	editForm.Set("price", "4.5")
	editForm.Set("is_approved", "on")
	resp, _ = client.PostForm(srv.URL+fmt.Sprintf("/dashboard/recipes/%d/edit", recipe.ID), editForm)
	resp.Body.Close()
	editRow := latestAudit(t, "recipe.update")
	editMeta := auditMetadata(t, editRow)
	fields, _ := editMeta["changed_fields"].([]any)
	foundTitle := false
	for _, f := range fields {
		if f == "Title" {
			foundTitle = true
		}
	}
	if !foundTitle {
		t.Errorf("recipe update metadata missing changed Title field: %v", editMeta)
	}

	csrfToken = getCSRFToken(t, srv, client)
	deleteForm := url.Values{}
	deleteForm.Set("csrf_token", csrfToken)
	resp, _ = client.PostForm(srv.URL+fmt.Sprintf("/dashboard/recipes/%d/delete", recipe.ID), deleteForm)
	resp.Body.Close()
	deleteRow := latestAudit(t, "recipe.delete")
	if deleteRow.EntityID != strconv.FormatUint(uint64(recipe.ID), 10) || !strings.Contains(deleteRow.Summary, "Audit Special v2") {
		t.Errorf("recipe delete row wrong: %+v", deleteRow)
	}

	// Settings save must audit the event without storing secrets.
	secretSMTP := "smtp-secret-value-123"
	secretGotify := "gotify-secret-value-456"
	secretFCM := `{"private_key":"fcm-private-key-secret"}`
	csrfToken = getCSRFToken(t, srv, client)
	settingsForm := url.Values{}
	settingsForm.Set("csrf_token", csrfToken)
	settingsForm.Set("site_name", "Audit Site")
	settingsForm.Set("log_level", "INFO")
	settingsForm.Set("smtp_enabled", "on")
	settingsForm.Set("smtp_host", "smtp.example.test")
	settingsForm.Set("smtp_password", secretSMTP)
	settingsForm.Set("gotify_token", secretGotify)
	settingsForm.Set("fcm_enabled", "on")
	settingsForm.Set("fcm_service_account_json", secretFCM)
	resp, _ = client.PostForm(srv.URL+"/dashboard/settings", settingsForm)
	resp.Body.Close()

	settingsRow := latestAudit(t, "settings.update")
	if settingsRow.EntityType != "settings" {
		t.Errorf("settings audit entity wrong: %+v", settingsRow)
	}
	for _, secret := range []string{secretSMTP, secretGotify, "fcm-private-key-secret"} {
		if strings.Contains(settingsRow.Metadata, secret) || strings.Contains(settingsRow.Summary, secret) {
			t.Errorf("settings audit leaked secret %q: %+v", secret, settingsRow)
		}
	}
	settingsMeta := auditMetadata(t, settingsRow)
	if settingsMeta["sensitive_fields_updated"] != true {
		t.Errorf("settings audit should note a secret was rotated: %v", settingsMeta)
	}
}
