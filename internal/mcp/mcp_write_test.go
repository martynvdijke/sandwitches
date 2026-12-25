package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
)

func (fx *mcpFixture) mintToken(t *testing.T, userID uint, name string, scopes ...string) (string, *database.APIToken) {
	t.Helper()
	raw, token, err := database.CreateAPIToken(database.DB, userID, name, scopes)
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}
	return raw, token
}

func (fx *mcpFixture) callToolWithToken(t *testing.T, token, name string, args any) toolCall {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	w := fx.post(t, http.MethodPost, "Bearer "+token, string(b))
	if w.Code != http.StatusOK {
		t.Fatalf("tool %s: HTTP %d: %s", name, w.Code, w.Body.String())
	}
	env := decodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("tool %s: unexpected RPC error %+v", name, env.Error)
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("tool %s: invalid result: %v", name, err)
	}
	if len(res.Content) == 0 || res.Content[0].Type != "text" {
		t.Fatalf("tool %s: missing text content: %s", name, env.Result)
	}
	return toolCall{
		structured: res.StructuredContent,
		isError:    res.IsError,
		text:       res.Content[0].Text,
		raw:        w.Body.String(),
	}
}

func mustToolError(t *testing.T, res toolCall, want string) {
	t.Helper()
	if !res.isError {
		t.Fatalf("expected tool error containing %q, got success: %s", want, res.text)
	}
	if !strings.Contains(res.text, want) {
		t.Fatalf("tool error = %q, want substring %q", res.text, want)
	}
	if res.structured != nil {
		t.Fatalf("tool error must not carry structuredContent: %+v", res.structured)
	}
}

func mustToolOK(t *testing.T, res toolCall) map[string]any {
	t.Helper()
	if res.isError {
		t.Fatalf("unexpected tool error: %s", res.text)
	}
	if res.structured == nil {
		t.Fatalf("expected structuredContent, got %s", res.text)
	}
	return res.structured
}

func TestMCP_UserTokenAuthAndScopes(t *testing.T) {
	fx := newMCPFixture(t)
	buyerToken, buyerTokenRow := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")
	readOnlyToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer-read", "read")
	revokedToken, revokedRow := fx.mintToken(t, fx.buyer.ID, "revoked", "read", "write")
	if err := database.RevokeAPIToken(database.DB, revokedRow.ID); err != nil {
		t.Fatalf("revoke token: %v", err)
	}
	inactive := &database.User{Username: "inactive", Password: "not-a-real-hash", Email: "inactive@example.test", IsActive: false}
	mustCreate(t, inactive, database.DB.Create(inactive).Error)
	if err := database.DB.Model(inactive).Update("is_active", false).Error; err != nil {
		t.Fatalf("deactivate user: %v", err)
	}
	inactiveToken, _ := fx.mintToken(t, inactive.ID, "inactive", "read", "write")

	// Token store keeps only a hash and metadata, never the raw token.
	var stored database.APIToken
	if err := database.DB.First(&stored, buyerTokenRow.ID).Error; err != nil {
		t.Fatalf("load token row: %v", err)
	}
	if stored.TokenHash == buyerToken || stored.TokenHash != database.HashAPIToken(buyerToken) {
		t.Fatalf("token hash = %q, want sha256 of raw token", stored.TokenHash)
	}
	if stored.Scopes != "read,write" {
		t.Fatalf("stored scopes = %q, want read,write", stored.Scopes)
	}
	if strings.Contains(buyerToken, "secret") {
		t.Fatal("unexpected token shape")
	}

	// Unknown, revoked and inactive-user tokens are unauthorized.
	for _, token := range []string{"sw_not-a-real-token", revokedToken, inactiveToken} {
		w := fx.post(t, http.MethodPost, "Bearer "+token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("token %q: expected 401, got %d", token, w.Code)
		}
	}
	// Cookie-only requests never authenticate, even with a valid personal token in the DB.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "sandwitches_session="+buyerToken)
	fx.engine.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("cookie auth: expected 401, got %d", w.Code)
	}

	// Buyer reads own orders only; other's order is invisible.
	res := fx.callToolWithToken(t, buyerToken, "list_orders", map[string]any{})
	data := mustToolOK(t, res)
	if intFrom(t, data["total"]) != 1 {
		t.Fatalf("buyer list_orders total = %v, want 1", data["total"])
	}
	orders := mapsFrom(t, data["orders"])
	if len(orders) != 1 || intFrom(t, orders[0]["id"]) != int(fx.order1.ID) {
		t.Fatalf("buyer list_orders = %+v", orders)
	}

	// Read-only token can read but cannot write.
	if res := fx.callToolWithToken(t, readOnlyToken, "list_tags", map[string]any{}); res.isError {
		t.Fatalf("read-only list_tags error: %s", res.text)
	}
	mustToolError(t, fx.callToolWithToken(t, readOnlyToken, "create_order", map[string]any{"recipe_id": fx.recipe1.ID}), "write scope required")
	mustToolError(t, fx.callToolWithToken(t, readOnlyToken, "create_order", map[string]any{"recipe_id": fx.recipe1.ID}), "write scope required")

	// The deployment operator token cannot perform user-owned actions.
	mustToolError(t, fx.callTool(t, "create_order", map[string]any{"recipe_id": fx.recipe1.ID}), "requires a user-scoped token")
	mustToolError(t, fx.callTool(t, "rate_recipe", map[string]any{"recipe_id": fx.recipe1.ID, "score": 4}), "requires a user-scoped token")
	mustToolError(t, fx.callTool(t, "add_to_cart", map[string]any{"recipe_id": fx.recipe1.ID}), "requires a user-scoped token")
	mustToolError(t, fx.callTool(t, "update_notification_preferences", map[string]any{"notify_web": false}), "requires a user-scoped token")
}

func TestMCP_RecipeWritesOwnershipAndStaff(t *testing.T) {
	fx := newMCPFixture(t)
	adminToken, _ := fx.mintToken(t, fx.admin.ID, "admin", "read", "write", "staff")
	buyerToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")
	otherToken, _ := fx.mintToken(t, fx.other.ID, "other", "read", "write")

	// A staff user whose token lacks the staff scope is not staff for MCP.
	adminNoStaffToken, _ := fx.mintToken(t, fx.admin.ID, "admin-no-staff", "read", "write")
	mustToolError(t, fx.callToolWithToken(t, adminNoStaffToken, "create_recipe", map[string]any{"title": "Nope"}), "staff scope required")
	// The staff account still owns recipe1, so a no-staff token may edit its own
	// recipe but must not exercise staff override on recipe2 (owned by buyer).
	mustToolError(t, fx.callToolWithToken(t, adminNoStaffToken, "update_recipe", map[string]any{"id": fx.recipe2.ID, "title": "Nope"}), "Not authorized")

	// Non-staff cannot create recipes.
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "create_recipe", map[string]any{"title": "Buyer Recipe"}), "staff scope required")

	// Owner can update their own recipe; foreign user cannot.
	res := fx.callToolWithToken(t, buyerToken, "update_recipe", map[string]any{
		"id":       fx.recipe2.ID,
		"title":    "Cheese Toastie Deluxe",
		"servings": 3,
		"price":    6.25,
		"tags":     []string{"Vegan", "Dessert"},
	})
	updated := mapFrom(t, mustToolOK(t, res)["recipe"])
	if updated["title"] != "Cheese Toastie Deluxe" || intFrom(t, updated["servings"]) != 3 || updated["price"] != 6.25 {
		t.Fatalf("updated recipe = %+v", updated)
	}
	tagNames := titlesOf(t, mapsFrom(t, updated["tags"]))
	assertStrings(t, "updated tags", tagNames, "Vegan", "Dessert")

	mustToolError(t, fx.callToolWithToken(t, buyerToken, "update_recipe", map[string]any{"id": fx.recipe1.ID, "title": "Stolen"}), "Not authorized")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "delete_recipe", map[string]any{"id": fx.recipe1.ID}), "Not authorized")
	if res := fx.callToolWithToken(t, fx.token, "get_recipe", map[string]any{"id": fx.recipe1.ID}); res.isError {
		t.Fatalf("foreign delete removed recipe1: %s", res.text)
	}
	mustToolError(t, fx.callToolWithToken(t, otherToken, "update_recipe", map[string]any{"id": fx.recipe2.ID, "title": "Other"}), "Not authorized")

	// Staff can update any recipe.
	res = fx.callToolWithToken(t, adminToken, "update_recipe", map[string]any{"id": fx.recipe1.ID, "description": "Staff edited"})
	if got := mapFrom(t, mustToolOK(t, res)["recipe"])["description"]; got != "Staff edited" {
		t.Fatalf("staff update description = %v", got)
	}

	// Staff create -> read -> delete round trip, with tag creation and notification-safe response.
	res = fx.callToolWithToken(t, adminToken, "create_recipe", map[string]any{
		"title":        "MCP Created Sandwich",
		"description":  "Created over MCP",
		"ingredients":  "bread, cheese",
		"instructions": "Assemble.",
		"servings":     0,
		"price":        7.5,
		"tags":         []string{"Vegan", "Brand New"},
	})
	created := mapFrom(t, mustToolOK(t, res)["recipe"])
	if created["title"] != "MCP Created Sandwich" || intFrom(t, created["servings"]) != 1 || created["is_approved"] != true {
		t.Fatalf("created recipe = %+v", created)
	}
	if created["uploaded_by_id"] != float64(fx.admin.ID) {
		t.Fatalf("created uploaded_by_id = %v, want %d", created["uploaded_by_id"], fx.admin.ID)
	}
	createdID := uint(intFrom(t, created["id"]))
	if len(mapsFrom(t, created["tags"])) != 2 {
		t.Fatalf("created tags = %+v", created["tags"])
	}
	res = fx.callToolWithToken(t, fx.token, "get_recipe", map[string]any{"id": createdID})
	if got := mapFrom(t, mustToolOK(t, res)["recipe"])["title"]; got != "MCP Created Sandwich" {
		t.Fatalf("get_recipe created title = %v", got)
	}

	// Env operator token acts as staff for staff tools; created recipe has no owner account.
	res = fx.callTool(t, "create_recipe", map[string]any{"title": "Operator Recipe", "price": 2})
	operatorRecipe := mapFrom(t, mustToolOK(t, res)["recipe"])
	if operatorRecipe["uploaded_by_id"] != nil {
		t.Fatalf("operator recipe uploaded_by_id = %v, want nil", operatorRecipe["uploaded_by_id"])
	}
	if res := fx.callTool(t, "delete_recipe", map[string]any{"id": intFrom(t, operatorRecipe["id"])}); res.isError {
		t.Fatalf("operator delete own created recipe: %s", res.text)
	}

	// Owner can delete their own recipe, and a deleted recipe disappears from reads.
	if res := fx.callToolWithToken(t, buyerToken, "delete_recipe", map[string]any{"id": createdID}); !res.isError {
		t.Fatalf("buyer deleted admin recipe unexpectedly: %s", res.text)
	}
	if res := fx.callToolWithToken(t, adminToken, "delete_recipe", map[string]any{"id": createdID}); res.isError {
		t.Fatalf("admin delete recipe: %s", res.text)
	}
	mustToolError(t, fx.callTool(t, "get_recipe", map[string]any{"id": createdID}), "recipe not found")
	// Owner can delete their own untagged recipe; ordered recipes are protected.
	buyerOwned := &database.Recipe{Title: "Buyer Owned", Slug: "buyer-owned", UploadedByID: &fx.buyer.ID, IsApproved: true}
	mustCreate(t, buyerOwned, database.DB.Create(buyerOwned).Error)
	if res := fx.callToolWithToken(t, buyerToken, "delete_recipe", map[string]any{"id": buyerOwned.ID}); res.isError {
		t.Fatalf("owner delete buyerOwned: %s", res.text)
	}
	var count int64
	database.DB.Model(&database.Recipe{}).Where("id = ?", buyerOwned.ID).Count(&count)
	if count != 0 {
		t.Fatalf("buyerOwned still exists after delete")
	}
	mustToolError(t, fx.callToolWithToken(t, adminToken, "delete_recipe", map[string]any{"id": fx.recipe2.ID}), "existing orders")

	// Validation errors.
	mustToolError(t, fx.callToolWithToken(t, adminToken, "create_recipe", map[string]any{"title": "   "}), "title is required")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "create_recipe", map[string]any{"title": "X", "price": -1}), "price must be zero or greater")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "create_recipe", map[string]any{"title": "X", "bogus": true}), "invalid tool arguments")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "create_recipe", map[string]any{"title": "Spicy Chickpea Sandwich"}), "already exists")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "update_recipe", map[string]any{"id": 0, "title": "X"}), "id must be >= 1")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "update_recipe", map[string]any{"id": 99999, "title": "X"}), "Recipe not found")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "delete_recipe", map[string]any{"id": 99999}), "Recipe not found")
}

func TestMCP_TagWritesStaffOnly(t *testing.T) {
	fx := newMCPFixture(t)
	adminToken, _ := fx.mintToken(t, fx.admin.ID, "admin", "read", "write", "staff")
	buyerToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")

	mustToolError(t, fx.callToolWithToken(t, buyerToken, "create_tag", map[string]any{"name": "Nope"}), "staff scope required")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "update_tag", map[string]any{"id": 1, "name": "Nope"}), "staff scope required")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "delete_tag", map[string]any{"id": 1}), "staff scope required")

	// Env operator token is staff and can manage tags.
	res := fx.callToolWithToken(t, fx.token, "create_tag", map[string]any{"name": "MCP Tag"})
	tag := mapFrom(t, mustToolOK(t, res)["tag"])
	if tag["name"] != "MCP Tag" || tag["slug"] != "mcp-tag" || intFrom(t, tag["id"]) == 0 {
		t.Fatalf("created tag = %+v", tag)
	}
	tagID := intFrom(t, tag["id"])
	mustToolError(t, fx.callToolWithToken(t, fx.token, "create_tag", map[string]any{"name": "MCP Tag"}), "already exists")
	mustToolError(t, fx.callToolWithToken(t, fx.token, "create_tag", map[string]any{"name": " "}), "name is required")

	res = fx.callToolWithToken(t, adminToken, "update_tag", map[string]any{"id": tagID, "name": "Renamed Tag"})
	updated := mapFrom(t, mustToolOK(t, res)["tag"])
	if updated["name"] != "Renamed Tag" || updated["slug"] == "mcp-tag" {
		t.Fatalf("updated tag = %+v", updated)
	}
	res = fx.callToolWithToken(t, fx.token, "list_tags", map[string]any{"search": "renamed"})
	if got := mapsFrom(t, mustToolOK(t, res)["tags"]); len(got) != 1 || got[0]["name"] != "Renamed Tag" {
		t.Fatalf("list_tags updated = %+v", got)
	}
	if res := fx.callToolWithToken(t, adminToken, "delete_tag", map[string]any{"id": tagID}); res.isError {
		t.Fatalf("delete_tag: %s", res.text)
	}
	res = fx.callToolWithToken(t, fx.token, "list_tags", map[string]any{"search": "renamed"})
	if got := mapsFrom(t, mustToolOK(t, res)["tags"]); len(got) != 0 {
		t.Fatalf("deleted tag still listed: %+v", got)
	}
	mustToolError(t, fx.callToolWithToken(t, adminToken, "delete_tag", map[string]any{"id": tagID}), "Tag not found")
}

func TestMCP_OrderWrites(t *testing.T) {
	fx := newMCPFixture(t)
	adminToken, _ := fx.mintToken(t, fx.admin.ID, "admin", "read", "write", "staff")
	buyerToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")

	res := fx.callToolWithToken(t, buyerToken, "create_order", map[string]any{"recipe_id": fx.recipe1.ID})
	order := mapFrom(t, mustToolOK(t, res)["order"])
	if intFrom(t, order["id"]) == 0 || order["status"] != "PENDING" || order["total_price"] != 8.5 {
		t.Fatalf("created order = %+v", order)
	}
	if intFrom(t, order["user_id"]) != int(fx.buyer.ID) || order["username"] != "buyer" {
		t.Fatalf("created order owner = %+v", order)
	}
	if intFrom(t, order["total_quantity"]) != 1 {
		t.Fatalf("created order quantity = %+v", order)
	}
	for _, secret := range []string{"tracking_token", "secret-password-hash", "buyer@example.test"} {
		if strings.Contains(res.raw, secret) {
			t.Fatalf("create_order leaked %q: %s", secret, res.raw)
		}
	}
	createdID := uint(intFrom(t, order["id"]))
	var dbOrder database.Order
	if err := database.DB.First(&dbOrder, createdID).Error; err != nil || dbOrder.UserID != fx.buyer.ID {
		t.Fatalf("db order = %+v err=%v", dbOrder, err)
	}

	// Buyer sees the new order (owner scoping) but other's order stays hidden.
	res = fx.callToolWithToken(t, buyerToken, "list_orders", map[string]any{})
	listed := mustToolOK(t, res)
	if intFrom(t, listed["total"]) != 2 {
		t.Fatalf("buyer orders total = %v, want 2", listed["total"])
	}

	mustToolError(t, fx.callToolWithToken(t, buyerToken, "update_order_status", map[string]any{"id": fx.order1.ID, "status": "COMPLETED"}), "staff scope required")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "update_order_status", map[string]any{"id": fx.order1.ID, "status": "BOGUS"}), "status must be one of")

	res = fx.callToolWithToken(t, adminToken, "update_order_status", map[string]any{"id": fx.order1.ID, "status": "PREPARING"})
	updated := mapFrom(t, mustToolOK(t, res)["order"])
	if updated["status"] != "PREPARING" || intFrom(t, updated["id"]) != int(fx.order1.ID) {
		t.Fatalf("updated order = %+v", updated)
	}
	res = fx.callTool(t, "list_orders", map[string]any{"status": "preparing"})
	found := mapsFrom(t, mustToolOK(t, res)["orders"])
	if len(found) != 1 || intFrom(t, found[0]["id"]) != int(fx.order1.ID) {
		t.Fatalf("list_orders status update not visible: %+v", found)
	}

	// Env operator token is staff for status updates too.
	if res := fx.callTool(t, "update_order_status", map[string]any{"id": fx.order1.ID, "status": "COMPLETED"}); res.isError {
		t.Fatalf("operator update_order_status: %s", res.text)
	}
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "create_order", map[string]any{"recipe_id": 99999}), "Recipe not found")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "create_order", map[string]any{"recipe_id": 0}), "id must be >= 1")
	mustToolError(t, fx.callTool(t, "create_order", map[string]any{"recipe_id": fx.recipe1.ID}), "requires a user-scoped token")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "update_order_status", map[string]any{"id": 99999, "status": "COMPLETED"}), "Order not found")
}

func TestMCP_CartWritesOwnership(t *testing.T) {
	fx := newMCPFixture(t)
	buyerToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")
	otherToken, _ := fx.mintToken(t, fx.other.ID, "other", "read", "write")

	res := fx.callToolWithToken(t, buyerToken, "add_to_cart", map[string]any{"recipe_id": fx.recipe1.ID, "quantity": 2})
	item := mapFrom(t, mustToolOK(t, res)["cart_item"])
	if intFrom(t, item["id"]) == 0 || intFrom(t, item["quantity"]) != 2 {
		t.Fatalf("added cart item = %+v", item)
	}
	if mapFrom(t, item["recipe"])["title"] != "Spicy Chickpea Sandwich" {
		t.Fatalf("cart recipe = %+v", item["recipe"])
	}
	itemID := intFrom(t, item["id"])

	res = fx.callToolWithToken(t, buyerToken, "add_to_cart", map[string]any{"recipe_id": fx.recipe1.ID})
	item = mapFrom(t, mustToolOK(t, res)["cart_item"])
	if intFrom(t, item["quantity"]) != 3 {
		t.Fatalf("incremented cart qty = %v, want 3", item["quantity"])
	}

	// Foreign user can neither update nor remove the buyer's cart item.
	mustToolError(t, fx.callToolWithToken(t, otherToken, "update_cart_item", map[string]any{"id": itemID, "quantity": 9}), "Cart item not found")
	mustToolError(t, fx.callToolWithToken(t, otherToken, "remove_from_cart", map[string]any{"id": itemID}), "Cart item not found")

	res = fx.callToolWithToken(t, buyerToken, "update_cart_item", map[string]any{"id": itemID, "quantity": 5})
	item = mapFrom(t, mustToolOK(t, res)["cart_item"])
	if intFrom(t, item["quantity"]) != 5 {
		t.Fatalf("updated cart qty = %v, want 5", item["quantity"])
	}
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "update_cart_item", map[string]any{"id": itemID, "quantity": 0}), "quantity must be between 1 and 1000")

	if res := fx.callToolWithToken(t, buyerToken, "remove_from_cart", map[string]any{"id": itemID}); res.isError {
		t.Fatalf("remove cart item: %s", res.text)
	}
	var count int64
	database.DB.Model(&database.CartItem{}).Count(&count)
	if count != 0 {
		t.Fatalf("cart items remain after remove: %d", count)
	}
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "remove_from_cart", map[string]any{"id": itemID}), "Cart item not found")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "add_to_cart", map[string]any{"recipe_id": 99999}), "Recipe not found")
	mustToolError(t, fx.callTool(t, "add_to_cart", map[string]any{"recipe_id": fx.recipe1.ID}), "requires a user-scoped token")

	// Other user's cart is independent.
	if res := fx.callToolWithToken(t, otherToken, "add_to_cart", map[string]any{"recipe_id": fx.recipe2.ID, "quantity": 1}); res.isError {
		t.Fatalf("other add_to_cart: %s", res.text)
	}
	var otherItem database.CartItem
	if err := database.DB.Where("user_id = ?", fx.other.ID).First(&otherItem).Error; err != nil || otherItem.RecipeID != fx.recipe2.ID {
		t.Fatalf("other cart item = %+v err=%v", otherItem, err)
	}
}

func TestMCP_RatingWrites(t *testing.T) {
	fx := newMCPFixture(t)
	buyerToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")
	otherToken, _ := fx.mintToken(t, fx.other.ID, "other", "read", "write")
	readOnlyToken, _ := fx.mintToken(t, fx.buyer.ID, "reader", "read")

	// Upsert replaces buyer's existing 3-star rating on recipe2.
	res := fx.callToolWithToken(t, buyerToken, "rate_recipe", map[string]any{"recipe_id": fx.recipe2.ID, "score": 5, "comment": "Updated via MCP"})
	rating := mapFrom(t, mustToolOK(t, res)["rating"])
	if rating["score"] != 5.0 || rating["comment"] != "Updated via MCP" || intFrom(t, rating["user_id"]) != int(fx.buyer.ID) {
		t.Fatalf("rating = %+v", rating)
	}
	res = fx.callTool(t, "get_recipe", map[string]any{"id": fx.recipe2.ID})
	recipe := mapFrom(t, mustToolOK(t, res)["recipe"])
	if recipe["average_rating"] != 5.0 || intFrom(t, recipe["rating_count"]) != 1 {
		t.Fatalf("recipe2 rating after upsert = %v (%v)", recipe["average_rating"], recipe["rating_count"])
	}
	var ratingCount int64
	database.DB.Model(&database.Rating{}).Where("recipe_id = ?", fx.recipe2.ID).Count(&ratingCount)
	if ratingCount != 1 {
		t.Fatalf("rating rows for recipe2 = %d, want 1", ratingCount)
	}

	// Buyer's rating on recipe1 changes independently of other's.
	res = fx.callToolWithToken(t, buyerToken, "rate_recipe", map[string]any{"recipe_id": fx.recipe1.ID, "score": 2})
	if got := mapFrom(t, mustToolOK(t, res)["rating"])["score"]; got != 2.0 {
		t.Fatalf("buyer recipe1 rating = %v", got)
	}
	res = fx.callTool(t, "get_recipe", map[string]any{"id": fx.recipe1.ID})
	recipe = mapFrom(t, mustToolOK(t, res)["recipe"])
	if recipe["average_rating"] != 3.0 || intFrom(t, recipe["rating_count"]) != 2 {
		t.Fatalf("recipe1 rating = %v (%v), want 3 (2)", recipe["average_rating"], recipe["rating_count"])
	}
	var otherRating database.Rating
	if err := database.DB.Where("recipe_id = ? AND user_id = ?", fx.recipe1.ID, fx.other.ID).First(&otherRating).Error; err != nil || otherRating.Score != 4 {
		t.Fatalf("other rating altered: %+v err=%v", otherRating, err)
	}

	// Other user's rating write only affects their own row.
	res = fx.callToolWithToken(t, otherToken, "rate_recipe", map[string]any{"recipe_id": fx.recipe1.ID, "score": 4, "comment": "Other updated"})
	if got := mapFrom(t, mustToolOK(t, res)["rating"]); intFrom(t, got["user_id"]) != int(fx.other.ID) {
		t.Fatalf("other rating user = %v", got["user_id"])
	}

	mustToolError(t, fx.callToolWithToken(t, readOnlyToken, "rate_recipe", map[string]any{"recipe_id": fx.recipe1.ID, "score": 4}), "write scope required")
	mustToolError(t, fx.callTool(t, "rate_recipe", map[string]any{"recipe_id": fx.recipe1.ID, "score": 4}), "requires a user-scoped token")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "rate_recipe", map[string]any{"recipe_id": fx.recipe1.ID, "score": 0}), "score must be greater than 0")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "rate_recipe", map[string]any{"recipe_id": fx.recipe1.ID, "score": 11}), "score must be greater than 0")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "rate_recipe", map[string]any{"recipe_id": 99999, "score": 4}), "Recipe not found")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "rate_recipe", map[string]any{"recipe_id": fx.recipe1.ID, "score": "five"}), "invalid tool arguments")
}

func TestMCP_SettingsAndNotificationWrites(t *testing.T) {
	fx := newMCPFixture(t)
	adminToken, _ := fx.mintToken(t, fx.admin.ID, "admin", "read", "write", "staff")
	buyerToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")
	otherToken, _ := fx.mintToken(t, fx.other.ID, "other", "read", "write")

	// Plant secret settings to prove MCP cannot read or overwrite them.
	var setting database.Setting
	database.DB.First(&setting)
	setting.AIAPIKey = "secret-ai-key-must-not-leak"
	setting.GotifyToken = "secret-gotify-token"
	setting.SMTPPassword = "secret-smtp-password"
	database.DB.Save(&setting)

	mustToolError(t, fx.callToolWithToken(t, buyerToken, "update_settings", map[string]any{"site_name": "Nope"}), "staff scope required")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "update_settings", map[string]any{"ai_api_key": "stolen"}), "invalid tool arguments")
	mustToolError(t, fx.callToolWithToken(t, adminToken, "update_settings", map[string]any{}), "provide at least one")

	res := fx.callToolWithToken(t, adminToken, "update_settings", map[string]any{
		"site_name":        "MCP Sandwitches",
		"site_description": "Updated via MCP",
		"log_level":        "DEBUG",
	})
	settings := mapFrom(t, mustToolOK(t, res)["settings"])
	if settings["site_name"] != "MCP Sandwitches" || settings["site_description"] != "Updated via MCP" || settings["log_level"] != "DEBUG" {
		t.Fatalf("settings response = %+v", settings)
	}
	for _, secret := range []string{"secret-ai-key-must-not-leak", "secret-gotify-token", "secret-smtp-password", "ai_api_key", "gotify_token"} {
		if strings.Contains(res.raw, secret) {
			t.Fatalf("update_settings leaked %q: %s", secret, res.raw)
		}
	}
	database.DB.First(&setting)
	if setting.SiteName != "MCP Sandwitches" || setting.AIAPIKey != "secret-ai-key-must-not-leak" || setting.GotifyToken != "secret-gotify-token" {
		t.Fatalf("db setting after update = %+v", setting)
	}

	// Env operator token is staff for settings too.
	if res := fx.callTool(t, "update_settings", map[string]any{"site_description": "Operator edited"}); res.isError {
		t.Fatalf("operator update_settings: %s", res.text)
	}

	// Device register/unregister: response never echoes the token; foreign
	// unregister does not remove another user's device.
	res = fx.callToolWithToken(t, buyerToken, "register_device", map[string]any{"token": "device-token-abc", "platform": "android"})
	if mustToolOK(t, res)["registered"] != true {
		t.Fatalf("register_device response = %+v", res.structured)
	}
	if strings.Contains(res.raw, "device-token-abc") {
		t.Fatalf("register_device echoed token: %s", res.raw)
	}
	var device database.DeviceToken
	if err := database.DB.Where("token = ?", "device-token-abc").First(&device).Error; err != nil || device.UserID != fx.buyer.ID {
		t.Fatalf("device row = %+v err=%v", device, err)
	}
	// Re-registering from another account reassigns the device, matching REST.
	if res := fx.callToolWithToken(t, otherToken, "register_device", map[string]any{"token": "device-token-abc"}); res.isError {
		t.Fatalf("other register_device: %s", res.text)
	}
	database.DB.Where("token = ?", "device-token-abc").First(&device)
	if device.UserID != fx.other.ID || device.Platform != "android" {
		t.Fatalf("reassigned device = %+v", device)
	}
	if res := fx.callToolWithToken(t, buyerToken, "unregister_device", map[string]any{"token": "device-token-abc"}); res.isError {
		t.Fatalf("buyer unregister_device: %s", res.text)
	}
	var deviceCount int64
	database.DB.Model(&database.DeviceToken{}).Where("token = ?", "device-token-abc").Count(&deviceCount)
	if deviceCount != 1 {
		t.Fatalf("buyer unregistered another user's device token")
	}
	if res := fx.callToolWithToken(t, otherToken, "unregister_device", map[string]any{"token": "device-token-abc"}); res.isError {
		t.Fatalf("other unregister_device: %s", res.text)
	}
	database.DB.Model(&database.DeviceToken{}).Where("token = ?", "device-token-abc").Count(&deviceCount)
	if deviceCount != 0 {
		t.Fatalf("device token remains after owner unregister")
	}
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "register_device", map[string]any{"token": "  "}), "token is required")
	mustToolError(t, fx.callTool(t, "register_device", map[string]any{"token": "x"}), "requires a user-scoped token")

	// Preferences patch only supplied switches and stay scoped to the caller.
	res = fx.callToolWithToken(t, buyerToken, "update_notification_preferences", map[string]any{
		"notify_new_orders": true,
		"notify_web":        false,
	})
	prefs := mapFrom(t, mustToolOK(t, res)["preferences"])
	if prefs["notify_new_orders"] != true || prefs["notify_web"] != false || prefs["notify_new_recipes"] != true {
		t.Fatalf("preferences = %+v", prefs)
	}
	var buyerUser, otherUser database.User
	database.DB.First(&buyerUser, fx.buyer.ID)
	database.DB.First(&otherUser, fx.other.ID)
	if !buyerUser.NotifyNewOrders || buyerUser.NotifyWeb {
		t.Fatalf("buyer prefs not persisted: %+v", buyerUser)
	}
	if otherUser.NotifyNewOrders {
		t.Fatalf("other user's prefs changed: %+v", otherUser)
	}
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "update_notification_preferences", map[string]any{"notify_web": "no"}), "invalid tool arguments")
	mustToolError(t, fx.callTool(t, "update_notification_preferences", map[string]any{"notify_web": true}), "requires a user-scoped token")
}

func TestMCP_UserTokenReadToolsRespectVisibility(t *testing.T) {
	fx := newMCPFixture(t)
	buyerToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")

	res := fx.callToolWithToken(t, buyerToken, "list_recipes", map[string]any{})
	data := mustToolOK(t, res)
	if intFrom(t, data["total"]) != 3 {
		t.Fatalf("non-staff recipe total = %v, want 3 approved", data["total"])
	}
	titles := titlesOf(t, mapsFrom(t, data["recipes"]))
	for _, title := range titles {
		if title == "Secret Draft" {
			t.Fatalf("non-staff list_recipes exposed draft: %v", titles)
		}
	}
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "list_recipes", map[string]any{"is_approved": false}), "requires staff scope")
	mustToolError(t, fx.callToolWithToken(t, buyerToken, "get_recipe", map[string]any{"id": fx.recipe3.ID}), "recipe not found")

	res = fx.callToolWithToken(t, buyerToken, "list_tags", map[string]any{})
	tags := mapsFrom(t, mustToolOK(t, res)["tags"])
	counts := map[string]int{}
	for _, tag := range tags {
		counts[tag["name"].(string)] = intFrom(t, tag["recipe_count"])
	}
	if counts["Spicy"] != 1 || counts["Vegan"] != 2 || counts["Dessert"] != 0 {
		t.Fatalf("non-staff tag counts = %+v", counts)
	}

	res = fx.callToolWithToken(t, buyerToken, "get_stats", map[string]any{})
	stats := mustToolOK(t, res)
	if intFrom(t, mapFrom(t, stats["recipes"])["total"]) != 3 || intFrom(t, mapFrom(t, stats["recipes"])["approved"]) != 3 {
		t.Fatalf("non-staff recipe stats = %+v", stats["recipes"])
	}
	if intFrom(t, mapFrom(t, stats["orders"])["total"]) != 1 {
		t.Fatalf("non-staff order stats = %+v", stats["orders"])
	}

	if res := fx.callToolWithToken(t, buyerToken, "recipe_of_the_day", map[string]any{}); res.isError {
		t.Fatalf("recipe_of_the_day: %s", res.text)
	}
	if res := fx.callToolWithToken(t, buyerToken, "get_recipe", map[string]any{"id": fx.recipe1.ID}); res.isError {
		t.Fatalf("get_recipe approved: %s", res.text)
	}
}

func TestMCP_MutationArgumentValidation(t *testing.T) {
	fx := newMCPFixture(t)
	adminToken, _ := fx.mintToken(t, fx.admin.ID, "admin", "read", "write", "staff")
	buyerToken, _ := fx.mintToken(t, fx.buyer.ID, "buyer", "read", "write")

	cases := []struct {
		name string
		tool string
		args any
		want string
	}{
		{"non-object args", "create_tag", "bad", "invalid tool arguments"},
		{"unknown field", "create_tag", map[string]any{"name": "x", "extra": 1}, "invalid tool arguments"},
		{"wrong id type", "delete_tag", map[string]any{"id": "1"}, "invalid tool arguments"},
		{"negative id", "delete_recipe", map[string]any{"id": -1}, "id must be >= 1"},
		{"zero id", "update_cart_item", map[string]any{"id": 0, "quantity": 1}, "id must be >= 1"},
		{"missing status", "update_order_status", map[string]any{"id": 1}, "status must be one of"},
		{"bad quantity", "update_cart_item", map[string]any{"id": 1, "quantity": 1001}, "quantity must be between 1 and 1000"},
	}
	for _, tc := range cases {
		token := adminToken
		if tc.tool == "update_cart_item" {
			token = buyerToken
		}
		res := fx.callToolWithToken(t, token, tc.tool, tc.args)
		if !res.isError || !strings.Contains(res.text, tc.want) {
			t.Errorf("%s: got isError=%v text=%q, want %q", tc.name, res.isError, res.text, tc.want)
		}
	}

	// Every declared tool has a non-empty description and strict object schema.
	w := fx.postRaw(t, `{"jsonrpc":"2.0","id":"list","method":"tools/list"}`)
	env := decodeEnvelope(t, w)
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(env.Result, &list); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(list.Tools) != 22 {
		t.Fatalf("tools/list count = %d, want 22", len(list.Tools))
	}
	for _, tool := range list.Tools {
		if tool.Description == "" || tool.InputSchema["type"] != "object" || tool.InputSchema["additionalProperties"] != false {
			t.Errorf("tool %s schema/description invalid: %+v", tool.Name, tool)
		}
	}
}

func TestMCP_TokenScopeValidation(t *testing.T) {
	fx := newMCPFixture(t)
	if _, _, err := database.CreateAPIToken(database.DB, fx.buyer.ID, "bad", []string{"read", "admin"}); err == nil {
		t.Fatal("expected unknown scope to be rejected")
	}
	if _, _, err := database.CreateAPIToken(database.DB, fx.buyer.ID, "empty", nil); err == nil {
		t.Fatal("expected empty scope list to be rejected")
	}
	if _, _, err := database.CreateAPIToken(database.DB, 99999, "missing", []string{"read"}); err == nil {
		t.Fatal("expected unknown user to be rejected")
	}
	// A staff-scoped token for a non-staff user never grants staff capability.
	raw, _, err := database.CreateAPIToken(database.DB, fx.buyer.ID, "escalate", []string{"read", "write", "staff"})
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}
	mustToolError(t, fx.callToolWithToken(t, raw, "create_tag", map[string]any{"name": "Nope"}), "staff scope required")

	// Middleware still enforces env disabled semantics from the read-only MCP.
	t.Setenv(middleware.MCPTokenEnv, "")
	if w := fx.post(t, http.MethodPost, "Bearer "+fx.token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("disabled env token: expected 401, got %d", w.Code)
	}
	if w := fx.post(t, http.MethodPost, "Bearer "+raw, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusOK {
		t.Fatalf("personal token with empty env token: expected 200, got %d", w.Code)
	}
}
