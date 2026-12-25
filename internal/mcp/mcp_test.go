package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/config"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
)

type mcpFixture struct {
	handler *Handler
	engine  *gin.Engine
	token   string

	admin   *database.User
	buyer   *database.User
	other   *database.User
	recipe1 database.Recipe // approved, highlighted, Vegan+Spicy, rated 4.5, favorited once
	recipe2 database.Recipe // approved, Vegan, rated 3
	recipe3 database.Recipe // unapproved draft, Spicy
	recipe4 database.Recipe // approved, no tags
	order1  database.Order  // buyer, PENDING, recipe1
	order2  database.Order  // other, COMPLETED, recipe2 x2
}

func ptr[T any](v T) *T { return &v }

func mustCreate(t *testing.T, value any, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("fixture create %T: %v", value, err)
	}
}

func newMCPFixture(t *testing.T) *mcpFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)

	database.Init(&config.Config{
		DatabaseFile: filepath.Join(t.TempDir(), "mcp-test.db"),
		Debug:        false,
		SecretKey:    "mcp-test-secret",
		LanguageCode: "en",
	})
	db := database.DB
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	const secrets = "secret-password-hash-must-not-leak"
	admin := &database.User{Username: "admin", Password: secrets, Email: "admin@example.test", IsStaff: true, IsSuperuser: true, IsActive: true}
	buyer := &database.User{Username: "buyer", Password: secrets, Email: "buyer@example.test", IsActive: true}
	other := &database.User{Username: "other", Password: secrets, Email: "other@example.test", IsActive: true}
	for _, u := range []*database.User{admin, buyer, other} {
		mustCreate(t, u, db.Create(u).Error)
	}

	tagVegan := &database.Tag{Name: "Vegan"}
	tagSpicy := &database.Tag{Name: "Spicy"}
	tagDessert := &database.Tag{Name: "Dessert"}
	for _, tag := range []*database.Tag{tagVegan, tagSpicy, tagDessert} {
		mustCreate(t, tag, db.Create(tag).Error)
	}

	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	r1 := &database.Recipe{
		Title:            "Spicy Chickpea Sandwich",
		Slug:             "spicy-chickpea-sandwich",
		Description:      "A spicy chickpea sandwich",
		Ingredients:      "chickpeas, bread, chili",
		Instructions:     "Mash chickpeas and assemble.",
		Servings:         2,
		Price:            ptr(8.5),
		UploadedByID:     &admin.ID,
		Image:            "/media/recipes/r1.jpg",
		ImageThumbnail:   "/media/recipes/r1-thumb.jpg",
		ImageSmall:       "/media/recipes/r1-small.jpg",
		IsApproved:       true,
		IsHighlighted:    true,
		PrepTime:         ptr(10),
		CookTime:         ptr(5),
		Calories:         ptr(420),
		DailyOrdersCount: 3,
		CreatedAt:        base,
		UpdatedAt:        base,
	}
	r2 := &database.Recipe{
		Title:        "Cheese Toastie",
		Slug:         "cheese-toastie",
		Description:  "Golden cheese toastie",
		Ingredients:  "bread, cheese, butter",
		Instructions: "Grill until golden.",
		Servings:     1,
		Price:        ptr(5.0),
		UploadedByID: &buyer.ID,
		Image:        "/media/recipes/r2.jpg",
		IsApproved:   true,
		CreatedAt:    base.Add(time.Minute),
		UpdatedAt:    base.Add(time.Minute),
	}
	r3 := &database.Recipe{
		Title:        "Secret Draft",
		Slug:         "secret-draft",
		Description:  "Unapproved test draft",
		Ingredients:  "secret sauce, bread",
		Instructions: "Do not publish yet.",
		Servings:     1,
		UploadedByID: &admin.ID,
		IsApproved:   false,
		CreatedAt:    base.Add(2 * time.Minute),
		UpdatedAt:    base.Add(2 * time.Minute),
	}
	r4 := &database.Recipe{
		Title:        "Banana Sandwich",
		Slug:         "banana-sandwich",
		Description:  "Sweet banana sandwich",
		Ingredients:  "banana, bread, honey",
		Instructions: "Slice and assemble.",
		Servings:     1,
		IsApproved:   true,
		CreatedAt:    base.Add(3 * time.Minute),
		UpdatedAt:    base.Add(3 * time.Minute),
	}
	for _, r := range []*database.Recipe{r1, r2, r3, r4} {
		mustCreate(t, r, db.Create(r).Error)
	}
	for _, rel := range []struct {
		recipe *database.Recipe
		tag    *database.Tag
	}{
		{r1, tagVegan}, {r1, tagSpicy}, {r2, tagVegan}, {r3, tagSpicy},
	} {
		if err := db.Model(rel.recipe).Association("Tags").Append(rel.tag); err != nil {
			t.Fatalf("attach tag: %v", err)
		}
	}
	if err := db.Model(r1).Association("FavoritedBy").Append(buyer); err != nil {
		t.Fatalf("attach favorite: %v", err)
	}

	for _, rating := range []database.Rating{
		{RecipeID: r1.ID, UserID: buyer.ID, Score: 5, Comment: "Great"},
		{RecipeID: r1.ID, UserID: other.ID, Score: 4, Comment: "Good"},
		{RecipeID: r2.ID, UserID: buyer.ID, Score: 3, Comment: "Okay"},
	} {
		rating := rating
		mustCreate(t, &rating, db.Create(&rating).Error)
	}

	order1 := &database.Order{UserID: buyer.ID, Status: "PENDING", Completed: false, TotalPrice: 8.5, CreatedAt: base.Add(4 * time.Minute), UpdatedAt: base.Add(4 * time.Minute)}
	mustCreate(t, order1, db.Create(order1).Error)
	mustCreate(t, &database.OrderItem{}, db.Create(&database.OrderItem{OrderID: order1.ID, RecipeID: r1.ID, Quantity: 1, Price: 8.5}).Error)

	order2 := &database.Order{UserID: other.ID, Status: "COMPLETED", Completed: true, TotalPrice: 10, CreatedAt: base.Add(5 * time.Minute), UpdatedAt: base.Add(5 * time.Minute)}
	mustCreate(t, order2, db.Create(order2).Error)
	mustCreate(t, &database.OrderItem{}, db.Create(&database.OrderItem{OrderID: order2.ID, RecipeID: r2.ID, Quantity: 2, Price: 5}).Error)

	token := "mcp-test-token-9f3a7c"
	t.Setenv(middleware.MCPTokenEnv, token)

	h := NewHandler(db)
	engine := gin.New()
	engine.Any("/api/mcp", middleware.MCPAuth(), h.Handle)

	return &mcpFixture{
		handler: h,
		engine:  engine,
		token:   token,
		admin:   admin,
		buyer:   buyer,
		other:   other,
		recipe1: *r1,
		recipe2: *r2,
		recipe3: *r3,
		recipe4: *r4,
		order1:  *order1,
		order2:  *order2,
	}
}

func (fx *mcpFixture) post(t *testing.T, method, auth, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, "/api/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	fx.engine.ServeHTTP(w, req)
	return w
}

func (fx *mcpFixture) postJSON(t *testing.T, payload any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return fx.post(t, http.MethodPost, "Bearer "+fx.token, string(b))
}

func (fx *mcpFixture) postRaw(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	return fx.post(t, http.MethodPost, "Bearer "+fx.token, body)
}

type mcpEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) mcpEnvelope {
	t.Helper()
	var env mcpEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("invalid JSON-RPC envelope (%q): %v", w.Body.String(), err)
	}
	if env.JSONRPC != "2.0" {
		t.Fatalf("envelope jsonrpc = %q, want 2.0", env.JSONRPC)
	}
	return env
}

type toolCall struct {
	structured map[string]any
	isError    bool
	text       string
	raw        string
}

func (fx *mcpFixture) callTool(t *testing.T, name string, args any) toolCall {
	t.Helper()
	w := fx.postJSON(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	})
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
	if !res.IsError {
		var fromText any
		if err := json.Unmarshal([]byte(res.Content[0].Text), &fromText); err != nil {
			t.Fatalf("tool %s: content text is not JSON: %v", name, err)
		}
		if !reflect.DeepEqual(fromText, any(res.StructuredContent)) {
			t.Fatalf("tool %s: structuredContent and text content differ", name)
		}
	}
	return toolCall{
		structured: res.StructuredContent,
		isError:    res.IsError,
		text:       res.Content[0].Text,
		raw:        w.Body.String(),
	}
}

func mapsFrom(t *testing.T, v any) []map[string]any {
	t.Helper()
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("expected array, got %T (%v)", v, v)
	}
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("expected object item, got %T", item)
		}
		out = append(out, m)
	}
	return out
}

func mapFrom(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("expected object, got %T (%v)", v, v)
	}
	return m
}

func intFrom(t *testing.T, v any) int {
	t.Helper()
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("expected number, got %T (%v)", v, v)
	}
	return int(f)
}

func titlesOf(t *testing.T, items []map[string]any) []string {
	t.Helper()
	out := make([]string, len(items))
	for i, it := range items {
		s, _ := it["title"].(string)
		if s == "" {
			s, _ = it["name"].(string)
		}
		out[i] = s
	}
	return out
}

func assertStrings(t *testing.T, label string, got []string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", label, got, want)
	}
}

func TestMCP_Authentication(t *testing.T) {
	fx := newMCPFixture(t)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	// Empty/missing deployment token leaves the endpoint closed even when the
	// presented bearer matches the (empty) environment value.
	t.Setenv(middleware.MCPTokenEnv, "")
	for _, auth := range []string{"", "Bearer " + fx.token, "Bearer anything"} {
		w := fx.post(t, http.MethodPost, auth, ping)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("disabled token with auth %q: expected 401, got %d", auth, w.Code)
		}
		if got := w.Header().Get("WWW-Authenticate"); got != "Bearer" {
			t.Errorf("401 WWW-Authenticate = %q, want Bearer", got)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("401 Cache-Control = %q, want no-store", got)
		}
		env := decodeEnvelope(t, w)
		if env.Error == nil || env.Error.Code != -32001 {
			t.Errorf("401 error = %+v, want -32001", env.Error)
		}
	}

	// A non-empty token becomes active.
	t.Setenv(middleware.MCPTokenEnv, fx.token)

	cases := []struct {
		name string
		auth string
	}{
		{"missing header", ""},
		{"wrong token", "Bearer wrong-" + fx.token},
		{"prefix of token", "Bearer " + fx.token[:len(fx.token)-2]},
		{"empty bearer", "Bearer "},
		{"basic scheme", "Basic dXNlcjpwYXNz"},
		{"bare token", fx.token},
		{"bearer with extra segment", "Bearer " + fx.token + " extra"},
	}
	for _, tc := range cases {
		w := fx.post(t, http.MethodPost, tc.auth, ping)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: expected 401, got %d", tc.name, w.Code)
			continue
		}
		if got := w.Header().Get("WWW-Authenticate"); got != "Bearer" {
			t.Errorf("%s: WWW-Authenticate = %q, want Bearer", tc.name, got)
		}
		if strings.Contains(w.Body.String(), fx.token) {
			t.Errorf("%s: response leaked the configured token", tc.name)
		}
	}

	// A browser session cookie alone is not accepted.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(ping))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "sandwitches_session", Value: "forged-session"})
	fx.engine.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("cookie-only request: expected 401, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"code":-32001`) {
		t.Errorf("cookie-only request: expected JSON-RPC unauthorized body, got %s", w.Body.String())
	}

	// Valid bearer succeeds.
	w = fx.post(t, http.MethodPost, "Bearer "+fx.token, ping)
	if w.Code != http.StatusOK {
		t.Fatalf("valid token: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	env := decodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("valid token ping RPC error: %+v", env.Error)
	}
	if strings.TrimSpace(string(env.Result)) != "{}" {
		t.Errorf("ping result = %s, want {}", env.Result)
	}
	if got := w.Header().Get("MCP-Protocol-Version"); got != mcpLegacyProtocol {
		t.Errorf("ping MCP-Protocol-Version = %q, want %q", got, mcpLegacyProtocol)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("ping Cache-Control = %q, want no-store", got)
	}
}

func TestMCP_InitializeNegotiatesSupportedProtocols(t *testing.T) {
	fx := newMCPFixture(t)

	for _, version := range mcpSupportedProtocols {
		w := fx.postJSON(t, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params": map[string]any{
				"protocolVersion": version,
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "test", "version": "1.0"},
			},
		})
		if w.Code != http.StatusOK {
			t.Fatalf("initialize %s: expected 200, got %d: %s", version, w.Code, w.Body.String())
		}
		if got := w.Header().Get("MCP-Protocol-Version"); got != version {
			t.Errorf("initialize %s: MCP-Protocol-Version = %q", version, got)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("initialize %s: Cache-Control = %q, want no-store", version, got)
		}
		env := decodeEnvelope(t, w)
		if env.Error != nil {
			t.Fatalf("initialize %s: RPC error %+v", version, env.Error)
		}
		var result struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Tools struct {
					ListChanged *bool `json:"listChanged"`
				} `json:"tools"`
			} `json:"capabilities"`
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
			Instructions string `json:"instructions"`
		}
		if err := json.Unmarshal(env.Result, &result); err != nil {
			t.Fatalf("decode initialize result: %v", err)
		}
		if result.ProtocolVersion != version {
			t.Errorf("negotiated protocolVersion = %q, want %q", result.ProtocolVersion, version)
		}
		if result.ServerInfo.Name != ServerName || result.ServerInfo.Version != ServerVersion {
			t.Errorf("serverInfo = %+v, want %s/%s", result.ServerInfo, ServerName, ServerVersion)
		}
		if result.Capabilities.Tools.ListChanged == nil || *result.Capabilities.Tools.ListChanged {
			t.Errorf("capabilities.tools.listChanged = %v, want false", result.Capabilities.Tools.ListChanged)
		}
		if result.Instructions == "" {
			t.Error("initialize instructions must not be empty")
		}
	}

	// Unsupported and missing protocol versions fall back to the legacy revision.
	for _, params := range []map[string]any{
		{"protocolVersion": "1999-01-01"},
		{"protocolVersion": "2025-03-26", "clientInfo": map[string]any{"name": "x"}},
		nil,
	} {
		payload := map[string]any{"jsonrpc": "2.0", "id": 2, "method": "initialize"}
		if params != nil {
			payload["params"] = params
		}
		w := fx.postJSON(t, payload)
		env := decodeEnvelope(t, w)
		var result struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(env.Result, &result); err != nil {
			t.Fatalf("decode initialize: %v", err)
		}
		if len(params) == 2 && params["protocolVersion"] == "2025-03-26" {
			// Included to prove a valid version with extra client fields still negotiates.
			if result.ProtocolVersion != "2025-03-26" {
				t.Errorf("protocolVersion = %q, want 2025-03-26", result.ProtocolVersion)
			}
			continue
		}
		if result.ProtocolVersion != mcpLegacyProtocol {
			t.Errorf("fallback protocolVersion = %q, want %q", result.ProtocolVersion, mcpLegacyProtocol)
		}
		if got := w.Header().Get("MCP-Protocol-Version"); got != mcpLegacyProtocol {
			t.Errorf("fallback header = %q, want %q", got, mcpLegacyProtocol)
		}
	}
}

func TestMCP_LifecycleFramingAndErrors(t *testing.T) {
	fx := newMCPFixture(t)

	// Notifications: no id, 202, empty body.
	for _, body := range []string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`,
	} {
		w := fx.postRaw(t, body)
		if w.Code != http.StatusAccepted {
			t.Errorf("notification %s: expected 202, got %d", body, w.Code)
		}
		if w.Body.Len() != 0 {
			t.Errorf("notification %s: expected empty body, got %q", body, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("notification Cache-Control = %q, want no-store", got)
		}
	}

	// tools/list exposes exactly the read and write toolset with valid schemas.
	w := fx.postRaw(t, `{"jsonrpc":"2.0","id":"list-1","method":"tools/list"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("tools/list: expected 200, got %d", w.Code)
	}
	env := decodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("tools/list RPC error: %+v", env.Error)
	}
	if string(env.ID) != `"list-1"` {
		t.Errorf("tools/list id = %s, want string id preserved", env.ID)
	}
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
	wantNames := []string{
		"list_recipes", "get_recipe", "list_tags", "list_orders", "recipe_of_the_day", "get_stats",
		"create_recipe", "update_recipe", "delete_recipe", "rate_recipe",
		"create_tag", "update_tag", "delete_tag",
		"create_order", "update_order_status",
		"add_to_cart", "update_cart_item", "remove_from_cart",
		"update_settings", "register_device", "unregister_device", "update_notification_preferences",
	}
	if len(list.Tools) != len(wantNames) {
		t.Fatalf("tools/list count = %d, want %d", len(list.Tools), len(wantNames))
	}
	gotNames := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		gotNames = append(gotNames, tool.Name)
		if tool.Description == "" {
			t.Errorf("tool %s has empty description", tool.Name)
		}
		if tool.InputSchema["type"] != "object" {
			t.Errorf("tool %s schema type = %v, want object", tool.Name, tool.InputSchema["type"])
		}
		if tool.InputSchema["additionalProperties"] != false {
			t.Errorf("tool %s additionalProperties = %v, want false", tool.Name, tool.InputSchema["additionalProperties"])
		}
		if _, ok := tool.InputSchema["properties"].(map[string]any); !ok {
			t.Errorf("tool %s schema missing properties object", tool.Name)
		}
	}
	assertStrings(t, "tool names", gotNames, wantNames...)

	// Non-POST returns 405 with Allow: POST.
	w = fx.post(t, http.MethodGet, "Bearer "+fx.token, "")
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: expected 405, got %d", w.Code)
	}
	if got := w.Header().Get("Allow"); got != "POST" {
		t.Errorf("GET Allow = %q, want POST", got)
	}
	if env := decodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32600 {
		t.Errorf("GET error = %+v, want -32600", env.Error)
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
		w = fx.post(t, method, "Bearer "+fx.token, "")
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: expected 405, got %d", method, w.Code)
		}
	}

	badRequests := []struct {
		name   string
		body   string
		status int
		code   int
	}{
		{"malformed json", `{not-json`, http.StatusBadRequest, -32700},
		{"empty body", ``, http.StatusBadRequest, -32700},
		{"batch empty", `[]`, http.StatusBadRequest, -32600},
		{"batch requests", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, http.StatusBadRequest, -32600},
		{"wrong jsonrpc", `{"jsonrpc":"1.0","id":1,"method":"ping"}`, http.StatusBadRequest, -32600},
		{"missing method", `{"jsonrpc":"2.0","id":1}`, http.StatusBadRequest, -32600},
		{"unknown method", `{"jsonrpc":"2.0","id":1,"method":"does/not/exist"}`, http.StatusOK, -32601},
		{"unknown tool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope"}}`, http.StatusOK, -32602},
		{"missing tool name", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`, http.StatusOK, -32602},
		{"missing params", `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, http.StatusOK, -32602},
	}
	for _, tc := range badRequests {
		w := fx.postRaw(t, tc.body)
		if w.Code != tc.status {
			t.Errorf("%s: expected HTTP %d, got %d: %s", tc.name, tc.status, w.Code, w.Body.String())
			continue
		}
		env := decodeEnvelope(t, w)
		if env.Error == nil || env.Error.Code != tc.code {
			t.Errorf("%s: expected RPC error %d, got %+v", tc.name, tc.code, env.Error)
		}
	}

	// Malformed arguments are reported as MCP tool errors, not RPC errors.
	toolErrors := []struct {
		name string
		args any
		want string
	}{
		{"string arguments", "bad", "invalid tool arguments"},
		{"array arguments", []int{1, 2}, "invalid tool arguments"},
		{"unknown field", map[string]any{"search": "x", "bogus": true}, "invalid tool arguments"},
		{"wrong field type", map[string]any{"limit": "5"}, "invalid tool arguments"},
		{"negative limit", map[string]any{"limit": -1}, "limit must be >= 0"},
		{"negative offset", map[string]any{"offset": -1}, "offset must be >= 0"},
	}
	for _, tc := range toolErrors {
		res := fx.callTool(t, "list_recipes", tc.args)
		if !res.isError {
			t.Errorf("%s: expected tool error, got %+v", tc.name, res.structured)
			continue
		}
		if !strings.Contains(res.text, tc.want) {
			t.Errorf("%s: tool error text = %q, want substring %q", tc.name, res.text, tc.want)
		}
		if res.structured != nil {
			t.Errorf("%s: tool error must not carry structuredContent", tc.name)
		}
	}

	// Request bodies over 4 MiB are rejected with 413.
	huge := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("a", mcpMaxRequestBody) + `"}}`
	w = fx.postRaw(t, huge)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: expected 413, got %d", w.Code)
	}
	if env := decodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32600 {
		t.Errorf("oversized body error = %+v, want -32600", env.Error)
	}
}

func TestMCP_ListRecipesFiltersAndPagination(t *testing.T) {
	fx := newMCPFixture(t)

	// Operator scope lists all recipes, newest first.
	res := fx.callTool(t, "list_recipes", map[string]any{})
	if res.isError {
		t.Fatalf("list_recipes error: %s", res.text)
	}
	if got := intFrom(t, res.structured["total"]); got != 4 {
		t.Errorf("total = %d, want 4", got)
	}
	if got := intFrom(t, res.structured["count"]); got != 4 {
		t.Errorf("count = %d, want 4", got)
	}
	if got := intFrom(t, res.structured["limit"]); got != 50 {
		t.Errorf("default limit = %d, want 50", got)
	}
	if got := intFrom(t, res.structured["offset"]); got != 0 {
		t.Errorf("default offset = %d, want 0", got)
	}
	recipes := mapsFrom(t, res.structured["recipes"])
	assertStrings(t, "order", titlesOf(t, recipes), "Banana Sandwich", "Secret Draft", "Cheese Toastie", "Spicy Chickpea Sandwich")

	byTitle := map[string]map[string]any{}
	for _, r := range recipes {
		byTitle[r["title"].(string)] = r
	}
	spicy := byTitle["Spicy Chickpea Sandwich"]
	if spicy["slug"] != "spicy-chickpea-sandwich" || spicy["description"] != "A spicy chickpea sandwich" {
		t.Errorf("spicy summary slug/description = %v / %v", spicy["slug"], spicy["description"])
	}
	if spicy["average_rating"] != 4.5 || intFrom(t, spicy["rating_count"]) != 2 {
		t.Errorf("spicy rating = %v (%v), want 4.5 (2)", spicy["average_rating"], spicy["rating_count"])
	}
	if spicy["price"] != 8.5 || intFrom(t, spicy["servings"]) != 2 {
		t.Errorf("spicy price/servings = %v/%v", spicy["price"], spicy["servings"])
	}
	if spicy["is_approved"] != true || spicy["is_highlighted"] != true {
		t.Errorf("spicy flags = approved:%v highlighted:%v", spicy["is_approved"], spicy["is_highlighted"])
	}
	if intFrom(t, spicy["daily_orders_count"]) != 3 {
		t.Errorf("daily_orders_count = %v, want 3", spicy["daily_orders_count"])
	}
	if spicy["created_at"] != "2026-03-01T10:00:00Z" {
		t.Errorf("created_at = %v", spicy["created_at"])
	}
	if _, ok := spicy["ingredients"]; ok {
		t.Error("list_recipes summary must not include ingredients")
	}
	tagNames := make([]string, 0, 2)
	for _, tag := range mapsFrom(t, spicy["tags"]) {
		tagNames = append(tagNames, tag["name"].(string))
	}
	if len(tagNames) != 2 {
		t.Errorf("spicy tags = %v, want 2", tagNames)
	}
	if _, ok := byTitle["Banana Sandwich"]["tags"].([]any); !ok {
		t.Errorf("banana tags should be empty array, got %T", byTitle["Banana Sandwich"]["tags"])
	}

	filterCases := []struct {
		name string
		args map[string]any
		want []string
	}{
		{"search title", map[string]any{"search": "chickpea"}, []string{"Spicy Chickpea Sandwich"}},
		{"search case-insensitive description", map[string]any{"search": "GOLDEN"}, []string{"Cheese Toastie"}},
		{"search ingredients", map[string]any{"search": "honey"}, []string{"Banana Sandwich"}},
		{"search literal percent", map[string]any{"search": "%"}, []string{}},
		{"search literal underscore", map[string]any{"search": "_"}, []string{}},
		{"tag slug", map[string]any{"tag": "vegan"}, []string{"Cheese Toastie", "Spicy Chickpea Sandwich"}},
		{"tag name case-insensitive", map[string]any{"tag": "SPICY"}, []string{"Secret Draft", "Spicy Chickpea Sandwich"}},
		{"tag unused", map[string]any{"tag": "dessert"}, []string{}},
		{"approved true", map[string]any{"is_approved": true}, []string{"Banana Sandwich", "Cheese Toastie", "Spicy Chickpea Sandwich"}},
		{"approved false", map[string]any{"is_approved": false}, []string{"Secret Draft"}},
		{"highlighted true", map[string]any{"is_highlighted": true}, []string{"Spicy Chickpea Sandwich"}},
		{"highlighted false", map[string]any{"is_highlighted": false}, []string{"Banana Sandwich", "Secret Draft", "Cheese Toastie"}},
		{"combined search and tag", map[string]any{"search": "sandwich", "tag": "vegan"}, []string{"Spicy Chickpea Sandwich"}},
	}
	for _, tc := range filterCases {
		res := fx.callTool(t, "list_recipes", tc.args)
		if res.isError {
			t.Errorf("%s: unexpected tool error: %s", tc.name, res.text)
			continue
		}
		assertStrings(t, tc.name, titlesOf(t, mapsFrom(t, res.structured["recipes"])), tc.want...)
		if got, want := intFrom(t, res.structured["total"]), len(tc.want); got != want {
			t.Errorf("%s: total = %d, want %d", tc.name, got, want)
		}
	}

	// Pagination and clamping.
	res = fx.callTool(t, "list_recipes", map[string]any{"limit": 2, "offset": 1})
	recipes = mapsFrom(t, res.structured["recipes"])
	assertStrings(t, "page", titlesOf(t, recipes), "Secret Draft", "Cheese Toastie")
	if intFrom(t, res.structured["total"]) != 4 || intFrom(t, res.structured["limit"]) != 2 || intFrom(t, res.structured["offset"]) != 1 {
		t.Errorf("pagination metadata = %+v", res.structured)
	}
	res = fx.callTool(t, "list_recipes", map[string]any{"limit": 999})
	if got := intFrom(t, res.structured["limit"]); got != 200 {
		t.Errorf("clamped limit = %d, want 200", got)
	}
	res = fx.callTool(t, "list_recipes", map[string]any{"limit": 0})
	if got := intFrom(t, res.structured["limit"]); got != 50 {
		t.Errorf("zero limit = %d, want default 50", got)
	}
}

func TestMCP_GetRecipeAndListTagsAndToday(t *testing.T) {
	fx := newMCPFixture(t)

	res := fx.callTool(t, "get_recipe", map[string]any{"id": fx.recipe1.ID})
	if res.isError {
		t.Fatalf("get_recipe error: %s", res.text)
	}
	recipe := mapFrom(t, res.structured["recipe"])
	want := map[string]any{
		"id":                 float64(fx.recipe1.ID),
		"title":              "Spicy Chickpea Sandwich",
		"slug":               "spicy-chickpea-sandwich",
		"description":        "A spicy chickpea sandwich",
		"ingredients":        "chickpeas, bread, chili",
		"instructions":       "Mash chickpeas and assemble.",
		"servings":           float64(2),
		"price":              8.5,
		"image":              "/media/recipes/r1.jpg",
		"image_thumbnail":    "/media/recipes/r1-thumb.jpg",
		"is_highlighted":     true,
		"is_approved":        true,
		"uploaded_by_id":     float64(fx.admin.ID),
		"prep_time":          float64(10),
		"cook_time":          float64(5),
		"calories":           float64(420),
		"average_rating":     4.5,
		"rating_count":       float64(2),
		"favorite_count":     float64(1),
		"daily_orders_count": float64(3),
		"created_at":         "2026-03-01T10:00:00Z",
	}
	for key, value := range want {
		if recipe[key] != value {
			t.Errorf("get_recipe %s = %v, want %v", key, recipe[key], value)
		}
	}
	if _, err := time.Parse(time.RFC3339, recipe["updated_at"].(string)); err != nil {
		t.Errorf("get_recipe updated_at = %v: %v", recipe["updated_at"], err)
	}
	if len(mapsFrom(t, recipe["tags"])) != 2 {
		t.Errorf("get_recipe tags = %v", recipe["tags"])
	}
	for _, secret := range []string{"password", "secret-password-hash", "tracking_token", "sandwitches_session"} {
		if strings.Contains(res.raw, secret) {
			t.Errorf("get_recipe leaked %q", secret)
		}
	}

	// Slug lookup is case-insensitive and needs no id.
	res = fx.callTool(t, "get_recipe", map[string]any{"slug": "CHEESE-TOASTIE"})
	if res.isError {
		t.Fatalf("get_recipe by slug error: %s", res.text)
	}
	if got := mapFrom(t, res.structured["recipe"])["title"]; got != "Cheese Toastie" {
		t.Errorf("get_recipe by slug title = %v", got)
	}

	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing identifiers", map[string]any{}, "provide either id or slug"},
		{"blank slug", map[string]any{"slug": "   "}, "provide either id or slug"},
		{"negative id", map[string]any{"id": -1}, "id must be >= 1"},
		{"unknown id", map[string]any{"id": 999999}, "recipe not found"},
		{"unknown slug", map[string]any{"slug": "no-such-recipe"}, "recipe not found"},
		{"unknown argument", map[string]any{"id": fx.recipe1.ID, "extra": true}, "invalid tool arguments"},
	} {
		res := fx.callTool(t, "get_recipe", tc.args)
		if !res.isError || !strings.Contains(res.text, tc.want) {
			t.Errorf("%s: expected tool error containing %q, got isError=%v text=%q", tc.name, tc.want, res.isError, res.text)
		}
	}

	// list_tags with counts, search and pagination.
	res = fx.callTool(t, "list_tags", map[string]any{})
	if res.isError {
		t.Fatalf("list_tags error: %s", res.text)
	}
	tags := mapsFrom(t, res.structured["tags"])
	assertStrings(t, "tags order", titlesOf(t, tags), "Dessert", "Spicy", "Vegan")
	counts := map[string]int{}
	for _, tag := range tags {
		counts[tag["name"].(string)] = intFrom(t, tag["recipe_count"])
		if tag["slug"] == "" || intFrom(t, tag["id"]) == 0 {
			t.Errorf("tag missing id/slug: %+v", tag)
		}
	}
	if counts["Dessert"] != 0 || counts["Spicy"] != 2 || counts["Vegan"] != 2 {
		t.Errorf("tag recipe counts = %+v", counts)
	}
	if intFrom(t, res.structured["total"]) != 3 || intFrom(t, res.structured["count"]) != 3 {
		t.Errorf("list_tags totals = %+v", res.structured)
	}
	res = fx.callTool(t, "list_tags", map[string]any{"search": "veg"})
	assertStrings(t, "tag search", titlesOf(t, mapsFrom(t, res.structured["tags"])), "Vegan")
	res = fx.callTool(t, "list_tags", map[string]any{"limit": 1, "offset": 1})
	assertStrings(t, "tag page", titlesOf(t, mapsFrom(t, res.structured["tags"])), "Spicy")
	if intFrom(t, res.structured["total"]) != 3 || intFrom(t, res.structured["limit"]) != 1 || intFrom(t, res.structured["offset"]) != 1 {
		t.Errorf("tag pagination metadata = %+v", res.structured)
	}
	res = fx.callTool(t, "list_tags", map[string]any{"limit": 999})
	if got := intFrom(t, res.structured["limit"]); got != 200 {
		t.Errorf("tag clamp limit = %d, want 200", got)
	}
	for _, args := range []map[string]any{{"limit": -1}, {"offset": -1}, {"bogus": 1}} {
		if res := fx.callTool(t, "list_tags", args); !res.isError {
			t.Errorf("list_tags %v: expected tool error", args)
		}
	}

	// recipe_of_the_day is deterministic within a run and returns full details.
	first := fx.callTool(t, "recipe_of_the_day", map[string]any{})
	if first.isError {
		t.Fatalf("recipe_of_the_day error: %s", first.text)
	}
	second := fx.callTool(t, "recipe_of_the_day", nil)
	if second.isError {
		t.Fatalf("recipe_of_the_day (nil args) error: %s", second.text)
	}
	wantDate := time.Now().Format("2006-01-02")
	if first.structured["date"] != wantDate || second.structured["date"] != wantDate {
		t.Errorf("recipe_of_the_day date = %v/%v, want %s", first.structured["date"], second.structured["date"], wantDate)
	}
	today := mapFrom(t, first.structured["recipe"])
	again := mapFrom(t, second.structured["recipe"])
	if today["id"] != again["id"] {
		t.Errorf("recipe_of_the_day changed between calls: %v vs %v", today["id"], again["id"])
	}
	if today["title"] == "" || today["ingredients"] == "" || today["instructions"] == "" {
		t.Errorf("recipe_of_the_day not a full recipe: %+v", today)
	}
	if res := fx.callTool(t, "recipe_of_the_day", map[string]any{"bogus": true}); !res.isError {
		t.Error("recipe_of_the_day unknown argument: expected tool error")
	}
}

func TestMCP_OrdersStatsAndNoSecretLeaks(t *testing.T) {
	fx := newMCPFixture(t)

	res := fx.callTool(t, "list_orders", map[string]any{})
	if res.isError {
		t.Fatalf("list_orders error: %s", res.text)
	}
	if intFrom(t, res.structured["total"]) != 2 || intFrom(t, res.structured["count"]) != 2 {
		t.Errorf("orders totals = %+v", res.structured)
	}
	if intFrom(t, res.structured["limit"]) != 50 || intFrom(t, res.structured["offset"]) != 0 {
		t.Errorf("orders paging = %+v", res.structured)
	}
	orders := mapsFrom(t, res.structured["orders"])
	if len(orders) != 2 {
		t.Fatalf("expected 2 orders, got %d", len(orders))
	}
	// Newest first: order2 then order1.
	first, second := orders[0], orders[1]
	if intFrom(t, first["id"]) != int(fx.order2.ID) || first["status"] != "COMPLETED" || first["completed"] != true {
		t.Errorf("first order = %+v", first)
	}
	if first["username"] != "other" || intFrom(t, first["user_id"]) != int(fx.other.ID) {
		t.Errorf("first order buyer = %v/%v", first["username"], first["user_id"])
	}
	if first["total_price"] != 10.0 || intFrom(t, first["item_count"]) != 1 || intFrom(t, first["total_quantity"]) != 2 {
		t.Errorf("first order totals = %+v", first)
	}
	items := mapsFrom(t, first["items"])
	if len(items) != 1 || items[0]["recipe_title"] != "Cheese Toastie" || intFrom(t, items[0]["recipe_id"]) != int(fx.recipe2.ID) || items[0]["price"] != 5.0 || intFrom(t, items[0]["quantity"]) != 2 {
		t.Errorf("first order items = %+v", items)
	}
	if intFrom(t, second["id"]) != int(fx.order1.ID) || second["status"] != "PENDING" || second["completed"] != false || second["username"] != "buyer" {
		t.Errorf("second order = %+v", second)
	}
	if second["total_price"] != 8.5 || intFrom(t, second["total_quantity"]) != 1 {
		t.Errorf("second order totals = %+v", second)
	}

	// Never expose credentials, sessions or tracking tokens.
	for _, secret := range []string{
		"secret-password-hash", "admin@example.test", "buyer@example.test", "other@example.test",
		"tracking_token", "TrackingToken", fx.order1.TrackingToken, fx.order2.TrackingToken,
		"sandwitches_session", "password",
	} {
		if secret != "" && strings.Contains(res.raw, secret) {
			t.Errorf("list_orders leaked %q", secret)
		}
	}

	// Status filters and pagination.
	statusCases := []struct {
		status string
		want   int
		id     uint
	}{
		{"completed", 1, fx.order2.ID},
		{"PENDING", 1, fx.order1.ID},
		{"all", 2, 0},
		{"bogus", 0, 0},
	}
	for _, tc := range statusCases {
		res := fx.callTool(t, "list_orders", map[string]any{"status": tc.status})
		if res.isError {
			t.Errorf("status %s: error %s", tc.status, res.text)
			continue
		}
		got := mapsFrom(t, res.structured["orders"])
		if intFrom(t, res.structured["total"]) != tc.want || len(got) != tc.want {
			t.Errorf("status %s: total=%v count=%d, want %d", tc.status, res.structured["total"], len(got), tc.want)
			continue
		}
		if tc.id != 0 && intFrom(t, got[0]["id"]) != int(tc.id) {
			t.Errorf("status %s: id = %v, want %d", tc.status, got[0]["id"], tc.id)
		}
	}
	res = fx.callTool(t, "list_orders", map[string]any{"limit": 1, "offset": 1})
	orders = mapsFrom(t, res.structured["orders"])
	if len(orders) != 1 || intFrom(t, orders[0]["id"]) != int(fx.order1.ID) {
		t.Errorf("orders page = %+v", orders)
	}
	if intFrom(t, res.structured["limit"]) != 1 || intFrom(t, res.structured["offset"]) != 1 || intFrom(t, res.structured["total"]) != 2 {
		t.Errorf("orders page metadata = %+v", res.structured)
	}
	res = fx.callTool(t, "list_orders", map[string]any{"limit": 999})
	if got := intFrom(t, res.structured["limit"]); got != 200 {
		t.Errorf("orders clamp limit = %d, want 200", got)
	}
	for _, args := range []map[string]any{{"limit": -1}, {"offset": -1}, {"user_id": 1}} {
		if res := fx.callTool(t, "list_orders", args); !res.isError {
			t.Errorf("list_orders %v: expected tool error", args)
		}
	}

	// get_stats aggregates the fixture.
	res = fx.callTool(t, "get_stats", map[string]any{})
	if res.isError {
		t.Fatalf("get_stats error: %s", res.text)
	}
	stats := res.structured
	if stats["generated_at"] == "" {
		t.Error("get_stats missing generated_at")
	} else if _, err := time.Parse(time.RFC3339, stats["generated_at"].(string)); err != nil {
		t.Errorf("get_stats generated_at = %v: %v", stats["generated_at"], err)
	}
	recipes := mapFrom(t, stats["recipes"])
	if intFrom(t, recipes["total"]) != 4 || intFrom(t, recipes["approved"]) != 3 || intFrom(t, recipes["highlighted"]) != 1 {
		t.Errorf("stats recipes = %+v", recipes)
	}
	if intFrom(t, mapFrom(t, stats["tags"])["total"]) != 3 {
		t.Errorf("stats tags = %+v", stats["tags"])
	}
	ratings := mapFrom(t, stats["ratings"])
	if intFrom(t, ratings["total"]) != 3 || ratings["average"] != 4.0 {
		t.Errorf("stats ratings = %+v, want total 3 average 4", ratings)
	}
	orderStats := mapFrom(t, stats["orders"])
	if intFrom(t, orderStats["total"]) != 2 || intFrom(t, orderStats["pending"]) != 1 || intFrom(t, orderStats["completed"]) != 1 {
		t.Errorf("stats orders = %+v", orderStats)
	}
	for _, secret := range []string{"secret-password-hash", "tracking_token", "sandwitches_session"} {
		if strings.Contains(res.raw, secret) {
			t.Errorf("get_stats leaked %q", secret)
		}
	}
	if res := fx.callTool(t, "get_stats", map[string]any{"bogus": true}); !res.isError {
		t.Error("get_stats unknown argument: expected tool error")
	}

	// All tools are read-only: stats unchanged after exercising every tool.
	after := fx.callTool(t, "get_stats", map[string]any{})
	if !reflect.DeepEqual(after.structured["recipes"], stats["recipes"]) ||
		!reflect.DeepEqual(after.structured["tags"], stats["tags"]) ||
		!reflect.DeepEqual(after.structured["ratings"], stats["ratings"]) ||
		!reflect.DeepEqual(after.structured["orders"], stats["orders"]) {
		t.Errorf("stats changed after read-only tool calls: before=%+v after=%+v", stats, after.structured)
	}
}
