package audit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/config"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	code := m.Run()
	os.Remove("test_audit_db.sqlite3")
	os.Exit(code)
}

func setupAuditTest(t *testing.T, trustedProxies string) *gin.Engine {
	t.Helper()
	tmp := t.TempDir()
	database.Init(&config.Config{
		DatabaseFile: tmp + "/test.db",
		SecretKey:    "audit-test",
		LanguageCode: "en",
	})
	r := gin.New()
	if err := middleware.ConfigureTrustedProxies(r, trustedProxies); err != nil {
		t.Fatalf("configure trusted proxies: %v", err)
	}
	store := cookie.NewStore([]byte("audit-test"))
	r.Use(sessions.Sessions("sandwitches_session", store))
	r.Use(middleware.OptionalAuth())
	r.Use(Middleware())

	r.POST("/mutate", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/created", func(c *gin.Context) { c.Status(http.StatusCreated) })
	r.POST("/denied", func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) })
	r.POST("/forbidden", func(c *gin.Context) { c.AbortWithStatus(http.StatusForbidden) })
	r.POST("/explicit", func(c *gin.Context) {
		Log(c, "recipe.update", "recipe", "7", "someone updated recipe", map[string]any{"recipe_id": 7})
		c.Status(http.StatusOK)
	})
	r.GET("/read", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/login", func(c *gin.Context) {
		var user database.User
		if err := database.DB.Where("username = ?", c.PostForm("username")).First(&user).Error; err == nil {
			s := sessions.Default(c)
			middleware.SetSessionUser(s, &user)
			_ = s.Save()
		}
		c.Status(http.StatusOK)
	})
	return r
}

func request(r *gin.Engine, method, path, remoteAddr string, headers map[string]string, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	r.ServeHTTP(w, req)
	return w
}

func allAudit(t *testing.T) []database.AuditLog {
	t.Helper()
	var rows []database.AuditLog
	if err := database.DB.Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query audit rows: %v", err)
	}
	return rows
}

func TestAuditSchemaAndUTC(t *testing.T) {
	r := setupAuditTest(t, "none")
	_ = r
	m := database.DB.Migrator()
	if !m.HasTable(&database.AuditLog{}) {
		t.Fatal("audit_logs table was not migrated")
	}
	for _, col := range []string{
		"id", "created_at", "actor_type", "actor_id", "actor_username", "actor_role",
		"auth_method", "ip", "user_agent", "action", "entity_type", "entity_id",
		"summary", "metadata", "outcome", "http_status",
	} {
		if !m.HasColumn(&database.AuditLog{}, col) {
			t.Errorf("audit_logs missing column %q", col)
		}
	}
	var indexes []struct {
		Name string `gorm:"column:name"`
	}
	database.DB.Raw("SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='audit_logs'").Scan(&indexes)
	indexNames := make([]string, 0, len(indexes))
	for _, idx := range indexes {
		indexNames = append(indexNames, idx.Name)
	}
	joined := strings.Join(indexNames, ",")
	for _, want := range []string{"created_at", "actor", "action", "entity", "ip"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected an audit_logs index mentioning %q, got: %s", want, joined)
		}
	}

	// A non-UTC timestamp supplied by a caller is normalised to UTC.
	loc := time.FixedZone("UTC+2", 2*3600)
	Record(database.DB, Entry{
		CreatedAt:     time.Date(2026, 1, 2, 15, 4, 5, 0, loc),
		ActorType:     "user",
		ActorUsername: "utc_user",
		Action:        "test.time",
		Outcome:       OutcomeSuccess,
	})
	rows := allAudit(t)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	want := time.Date(2026, 1, 2, 13, 4, 5, 0, time.UTC)
	if !rows[0].CreatedAt.Equal(want) {
		t.Errorf("created_at = %v, want %v", rows[0].CreatedAt, want)
	}
}

func TestFallbackMiddlewareSuccessFailureDeniedAndSkip(t *testing.T) {
	r := setupAuditTest(t, "none")

	request(r, "POST", "/mutate", "192.0.2.10:1234", map[string]string{"User-Agent": "audit-test-agent/1.0"}, "")
	request(r, "POST", "/created", "192.0.2.11:1234", nil, "")
	request(r, "POST", "/denied", "192.0.2.12:1234", nil, "")
	request(r, "POST", "/forbidden", "192.0.2.13:1234", nil, "")
	request(r, "POST", "/explicit", "192.0.2.14:1234", nil, "")
	request(r, "GET", "/read", "192.0.2.15:1234", nil, "")

	rows := allAudit(t)
	if len(rows) != 5 {
		t.Fatalf("expected 5 audit rows (GET not logged), got %d: %+v", len(rows), rows)
	}

	byAction := map[string]database.AuditLog{}
	for _, row := range rows {
		byAction[row.Action] = row
	}

	okRow, found := byAction["http.post.mutate"]
	if !found {
		t.Fatalf("missing fallback row for /mutate; actions: %v", byAction)
	}
	if okRow.Outcome != OutcomeSuccess || okRow.HTTPStatus != 200 || okRow.ActorType != "anonymous" {
		t.Errorf("unexpected /mutate row: %+v", okRow)
	}
	if okRow.IP != "192.0.2.10" {
		t.Errorf("IP = %q, want 192.0.2.10", okRow.IP)
	}
	if okRow.UserAgent != "audit-test-agent/1.0" {
		t.Errorf("UserAgent = %q", okRow.UserAgent)
	}
	if okRow.EntityType != "" || !strings.Contains(okRow.Summary, "POST /mutate") {
		t.Errorf("unexpected fallback summary/entity: %+v", okRow)
	}

	denied, ok := byAction["http.post.denied"]
	if !ok || denied.Outcome != OutcomeDenied || denied.HTTPStatus != 401 {
		t.Errorf("expected denied row for 401, got %+v", denied)
	}
	forbidden, ok := byAction["http.post.forbidden"]
	if !ok || forbidden.Outcome != OutcomeDenied || forbidden.HTTPStatus != 403 {
		t.Errorf("expected denied row for 403, got %+v", forbidden)
	}
	created, ok := byAction["http.post.created"]
	if !ok || created.Outcome != OutcomeSuccess || created.HTTPStatus != 201 {
		t.Errorf("expected success row for 201, got %+v", created)
	}

	// Explicit record suppressed the generic fallback and kept its rich action.
	if _, found := byAction["http.post.explicit"]; found {
		t.Error("explicitly audited request also produced a fallback row")
	}
	explicit, found := byAction["recipe.update"]
	if !found || explicit.EntityType != "recipe" || explicit.EntityID != "7" || explicit.Summary != "someone updated recipe" {
		t.Errorf("unexpected explicit row: %+v", explicit)
	}
}

func TestFallbackMiddlewareAuthenticatedActorAndTrustedProxy(t *testing.T) {
	// No proxies trusted: a spoofed X-Forwarded-For must be ignored.
	r := setupAuditTest(t, "none")
	user := database.User{Username: "proxyuser", Password: "x", IsActive: true, IsStaff: false}
	database.DB.Create(&user)
	w := request(r, "POST", "/login", "192.0.2.50:5555", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, "username=proxyuser")
	if w.Code != 200 {
		t.Fatalf("login route returned %d", w.Code)
	}
	cookies := w.Result().Cookies()
	req := httptest.NewRequest("POST", "/mutate", nil)
	req.RemoteAddr = "192.0.2.50:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	var rows []database.AuditLog
	database.DB.Order("id DESC").Find(&rows)
	if len(rows) == 0 {
		t.Fatal("no audit rows")
	}
	row := rows[0]
	if row.ActorUsername != "proxyuser" || row.ActorID != user.ID || row.ActorRole != "user" || row.ActorType != "user" {
		t.Errorf("actor snapshot wrong: %+v", row)
	}
	if row.AuthMethod != "session" {
		t.Errorf("auth_method = %q, want session", row.AuthMethod)
	}
	if row.IP != "192.0.2.50" {
		t.Errorf("untrusted X-Forwarded-For was used: IP = %q, want 192.0.2.50", row.IP)
	}

	// With 127.0.0.1 trusted, the forwarded client address is adopted.
	r2 := setupAuditTest(t, "127.0.0.1")
	req2 := httptest.NewRequest("POST", "/mutate", nil)
	req2.RemoteAddr = "127.0.0.1:5555"
	req2.Header.Set("X-Forwarded-For", "203.0.113.99")
	rec2 := httptest.NewRecorder()
	r2.ServeHTTP(rec2, req2)

	var rows2 []database.AuditLog
	database.DB.Order("id DESC").Find(&rows2)
	if len(rows2) == 0 {
		t.Fatal("no audit rows for trusted proxy case")
	}
	if rows2[0].IP != "203.0.113.99" {
		t.Errorf("trusted X-Forwarded-For was not adopted: IP = %q", rows2[0].IP)
	}
}

func TestRedactionDropsSecretsFromMetadata(t *testing.T) {
	setupAuditTest(t, "none")
	Record(database.DB, Entry{
		ActorType:     "user",
		ActorUsername: "redact_user",
		Action:        "test.redaction",
		Summary:       "safe summary",
		Outcome:       OutcomeSuccess,
		Metadata: map[string]any{
			"recipe_id":           42,
			"title":               "Reuben",
			"password":            "hunter2",
			"password_hash":       "$2a$10$abcdefghijklmnopqrstuv",
			"session_token":       "sw_secret_token",
			"api_key":             "sk-live-123456",
			"authorization":       "Bearer abc.def.ghi",
			"cookie":              "sandwitches_session=xyz",
			"fcm_service_account": "{\"private_key\":\"-----BEGIN PRIVATE KEY-----\"}",
			"nested": map[string]any{
				"keep":          "ok",
				"client_secret": "nested-secret",
			},
			"lines": []map[string]any{
				{"recipe_id": 42, "title": "Reuben", "quantity": 2},
			},
		},
	})
	UserAgentTest := "Mozilla/5.0 " + strings.Repeat("A", 800)
	Record(database.DB, Entry{
		ActorType: "user",
		Action:    "test.ua",
		Outcome:   OutcomeSuccess,
		UserAgent: UserAgentTest,
	})

	rows := allAudit(t)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	meta := rows[0].Metadata
	for _, secret := range []string{"hunter2", "abcdefghijklmnopqrstuv", "sw_secret_token", "sk-live-123456", "Bearer abc.def.ghi", "sandwitches_session=xyz", "BEGIN PRIVATE KEY", "nested-secret"} {
		if strings.Contains(meta, secret) {
			t.Errorf("metadata leaked secret %q: %s", secret, meta)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(meta), &parsed); err != nil {
		t.Fatalf("metadata is not valid JSON: %v (%s)", err, meta)
	}
	if parsed["title"] != "Reuben" || parsed["recipe_id"].(float64) != 42 {
		t.Errorf("safe metadata fields were lost: %s", meta)
	}
	nested, _ := parsed["nested"].(map[string]any)
	if nested == nil || nested["keep"] != "ok" {
		t.Errorf("safe nested field lost: %s", meta)
	}
	if _, leaked := nested["client_secret"]; leaked {
		t.Errorf("nested secret key survived: %s", meta)
	}
	lines, _ := parsed["lines"].([]any)
	if len(lines) != 1 {
		t.Errorf("lines array lost: %s", meta)
	}
	if len(rows[1].UserAgent) > 512 {
		t.Errorf("user agent not truncated: len=%d", len(rows[1].UserAgent))
	}
}

func TestListFiltersAndPagination(t *testing.T) {
	setupAuditTest(t, "none")
	base := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	Record(database.DB, Entry{CreatedAt: base, ActorUsername: "alice", ActorID: 1, Action: "order.create", EntityType: "order", EntityID: "10", IP: "192.0.2.1", Outcome: OutcomeSuccess})
	Record(database.DB, Entry{CreatedAt: base.Add(time.Hour), ActorUsername: "bob", ActorID: 2, Action: "recipe.update", EntityType: "recipe", EntityID: "5", IP: "192.0.2.2", Outcome: OutcomeSuccess})
	Record(database.DB, Entry{CreatedAt: base.Add(2 * time.Hour), ActorUsername: "alice", ActorID: 1, Action: "auth.login.failure", EntityType: "user", IP: "192.0.2.3", Outcome: OutcomeFailure})

	page, err := List(database.DB, Filters{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if page.Total != 3 || len(page.Items) != 3 {
		t.Fatalf("expected 3 rows, got total=%d items=%d", page.Total, len(page.Items))
	}
	if page.Items[0].Action != "auth.login.failure" {
		t.Errorf("expected newest first, got %s", page.Items[0].Action)
	}
	if p, _ := List(database.DB, Filters{Actor: "alice"}); p.Total != 2 {
		t.Errorf("actor filter expected 2, got %d", p.Total)
	}
	if p, _ := List(database.DB, Filters{Actor: "1"}); p.Total != 2 {
		t.Errorf("actor id filter expected 2, got %d", p.Total)
	}
	if p, _ := List(database.DB, Filters{Action: "recipe.*"}); p.Total != 1 {
		t.Errorf("wildcard action filter expected 1, got %d", p.Total)
	}
	if p, _ := List(database.DB, Filters{EntityType: "order", EntityID: "10"}); p.Total != 1 {
		t.Errorf("entity filter expected 1, got %d", p.Total)
	}
	if p, _ := List(database.DB, Filters{IP: "192.0.2.2"}); p.Total != 1 {
		t.Errorf("ip filter expected 1, got %d", p.Total)
	}
	if p, _ := List(database.DB, Filters{Outcome: OutcomeFailure}); p.Total != 1 {
		t.Errorf("outcome filter expected 1, got %d", p.Total)
	}
	if p, _ := List(database.DB, Filters{From: "2026-02-01", To: "2026-02-01"}); p.Total != 3 {
		t.Errorf("inclusive date filter expected 3, got %d", p.Total)
	}
	if p, _ := List(database.DB, Filters{From: base.Add(30 * time.Minute).Format(time.RFC3339), To: base.Add(90 * time.Minute).Format(time.RFC3339)}); p.Total != 1 {
		t.Errorf("narrow time-range filter expected 1, got %d", p.Total)
	}
	paged, _ := List(database.DB, Filters{Limit: 1, Offset: 1})
	if paged.Total != 3 || len(paged.Items) != 1 || paged.Items[0].Action != "recipe.update" {
		t.Errorf("pagination wrong: %+v", paged)
	}
}
