package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupDeviceDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	database.DB = db
	if err := db.AutoMigrate(&database.User{}, &database.DeviceAuthorization{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	ResetDevicePairingLimitersForTest()
}

func deviceTestRouter(loginUser *database.User) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.SetFuncMap(template.FuncMap{
		"add":      func(a, b int) int { return a + b },
		"sub":      func(a, b int) int { return a - b },
		"lower":    strings.ToLower,
		"upper":    strings.ToUpper,
		"title":    strings.Title,
		"contains": strings.Contains,
		"join":     func(sep string, s []string) string { return strings.Join(s, sep) },
		"split":    func(sep, s string) []string { return strings.Split(s, sep) },
		"now":      func() time.Time { return time.Now() },
		"div":      func(a, b int) int { return a / b },
		"mul":      func(a, b int) int { return a * b },
		"mod":      func(a, b int) int { return a % b },
		"seq":      func(n int) []int { return make([]int, n) },
		"dict":     func(values ...interface{}) map[string]interface{} { return map[string]interface{}{} },
		"default":  func(def, val interface{}) interface{} { return def },
		"first": func(s string) string {
			if s == "" {
				return ""
			}
			return string(s[0])
		},
		"urlencode": func(s string) string { return strings.ReplaceAll(s, " ", "+") },
		"has":       func(s string, list []string) bool { return false },
		"floatmul":  func(a float64, b int) float64 { return a * float64(b) },
		"striptags": func(s string) string { return s },
		"truncatechars": func(n int, s string) string {
			if len(s) > n {
				return s[:n] + "..."
			}
			return s
		},
		"safe":             func(s string) template.HTML { return template.HTML(s) },
		"convert_markdown": func(s string) template.HTML { return template.HTML(s) },
		"to_json":          func(v interface{}) string { return fmt.Sprintf("%v", v) },
		"iso8601_duration": func(minutes interface{}) string { return "PT0M" },
		"floatformat":      func(precision int, val interface{}) string { return "0" },
		"version":          func() string { return "test" },
		"umami":            func() template.HTML { return "" },
		"thumb":            func(path string, width int) string { return path },
	})
	loadTestTemplates(r)
	store := cookie.NewStore([]byte("test-secret-12345678901234567890"))
	r.Use(sessions.Sessions(middleware.SessionCookieName, store))
	r.POST("/api/auth/device/start", DeviceAuthStart)
	r.POST("/api/auth/device/poll", DeviceAuthPoll)
	r.GET("/auth/device", middleware.AuthRequired(), middleware.CSRFMiddleware(), DeviceApprovalPage)
	r.POST("/auth/device/approve", middleware.AuthRequired(), middleware.CSRFMiddleware(), DeviceApprove)
	r.POST("/auth/device/deny", middleware.AuthRequired(), middleware.CSRFMiddleware(), DeviceDeny)
	r.GET("/test-login", func(c *gin.Context) {
		if loginUser == nil {
			c.Status(http.StatusNotFound)
			return
		}
		s := sessions.Default(c)
		middleware.SetSessionUser(s, loginUser)
		_ = s.Save()
		c.Status(http.StatusOK)
	})
	r.GET("/session", func(c *gin.Context) {
		s := sessions.Default(c)
		c.JSON(http.StatusOK, gin.H{
			"user_id":     s.Get("user_id"),
			"auth_method": s.Get("auth_method"),
		})
	})
	return r
}

func postJSONReq(t *testing.T, client *http.Client, u string, body interface{}) (*http.Response, map[string]interface{}) {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := client.Post(u, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("POST %s: %v", u, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]interface{}
	_ = json.Unmarshal(raw, &out)
	return resp, out
}

func newDeviceUser(t *testing.T, name string) *database.User {
	t.Helper()
	u := database.User{Username: name, Email: name + "@example.com", Password: "x", IsActive: true, FirstName: "Dev"}
	if err := database.DB.Create(&u).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	return &u
}

func startPairing(t *testing.T, client *http.Client, base string) (string, string) {
	t.Helper()
	resp, out := postJSONReq(t, client, base+"/api/auth/device/start", map[string]string{"device_name": "Living Room TV"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start status %d: %v", resp.StatusCode, out)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control %q, want no-store", got)
	}
	deviceCode, _ := out["device_code"].(string)
	userCode, _ := out["user_code"].(string)
	if deviceCode == "" || userCode == "" {
		t.Fatalf("missing codes: %v", out)
	}
	return deviceCode, userCode
}

func TestDeviceCodeNormalizationAndAlphabet(t *testing.T) {
	cases := map[string]string{
		"K7M4QX":       "K7M4QX",
		"k7m-4qx":      "K7M4QX",
		" k7m 4qx ":    "K7M4QX",
		"K7M_4QX":      "K7M4QX",
		"K7M4QX1":      "", // 1 is excluded from the alphabet
		"K7M4QO":       "", // O is excluded
		"ABC":          "",
		"ABCDEFG":      "",
		"ABCDE!":       "",
		"234567":       "234567",
		"":             "",
		"abcdefgh":     "",
		"abcdef":       "ABCDEF",
		"ABCDE5":       "ABCDE5",
		"A-B-C-D-E-F":  "ABCDEF",
		"A.B.C.D.E.F":  "",
		"AAAAAAAAAAAA": "",
	}
	for in, want := range cases {
		if got := normalizeDeviceUserCode(in); got != want {
			t.Errorf("normalize(%q) = %q, want %q", in, got, want)
		}
	}
	if got := formatDeviceUserCode("K7M4QX"); got != "K7M-4QX" {
		t.Errorf("format = %q", got)
	}
	// Alphabet must exclude ambiguous characters.
	for _, bad := range []rune{'I', 'O', '0', '1'} {
		if strings.ContainsRune(deviceUserCodeAlphabet, bad) {
			t.Errorf("alphabet contains ambiguous %q", bad)
		}
	}
	if len(deviceUserCodeAlphabet) != 32 {
		t.Errorf("alphabet len = %d, want 32", len(deviceUserCodeAlphabet))
	}
}

func TestDeviceStartStoresHashesAndValidates(t *testing.T) {
	setupDeviceDB(t)
	u := newDeviceUser(t, "starter")
	r := deviceTestRouter(u)
	srv := httptest.NewServer(r)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	deviceCode, userCode := startPairing(t, client, srv.URL)
	if len(userCode) != 6 {
		t.Fatalf("user_code length = %d", len(userCode))
	}
	for _, ch := range userCode {
		if !strings.ContainsRune(deviceUserCodeAlphabet, ch) {
			t.Fatalf("user_code contains %q", ch)
		}
	}
	var row database.DeviceAuthorization
	if err := database.DB.First(&row).Error; err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.DeviceCodeHash != hashDeviceSecret(deviceCode) {
		t.Error("device code hash mismatch")
	}
	if row.UserCodeHash != hashDeviceSecret(userCode) {
		t.Error("user code hash mismatch")
	}
	if strings.Contains(row.DeviceCodeHash, deviceCode) || strings.Contains(row.UserCodeHash, userCode) {
		t.Error("raw codes must not be stored")
	}
	if row.DeviceName != "Living Room TV" {
		t.Errorf("device name %q", row.DeviceName)
	}
	if row.ExpiresAt-row.CreatedAt != DevicePairingTTL {
		t.Errorf("TTL = %d", row.ExpiresAt-row.CreatedAt)
	}
}

func TestDevicePairingApproveFlowAndSingleUse(t *testing.T) {
	setupDeviceDB(t)
	user := newDeviceUser(t, "approver")
	r := deviceTestRouter(user)
	srv := httptest.NewServer(r)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	deviceCode, userCode := startPairing(t, client, srv.URL)

	// Poll before approval: pending with Retry-After.
	resp, out := postJSONReq(t, client, srv.URL+"/api/auth/device/poll", map[string]string{"device_code": deviceCode})
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "authorization_pending" {
		t.Fatalf("pending poll = %d %v", resp.StatusCode, out)
	}
	if got := resp.Header.Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q", got)
	}
	// Immediate second poll triggers slow_down.
	resp, out = postJSONReq(t, client, srv.URL+"/api/auth/device/poll", map[string]string{"device_code": deviceCode})
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "slow_down" {
		t.Fatalf("second poll = %d %v", resp.StatusCode, out)
	}
	if got := resp.Header.Get("Retry-After"); got != "5" {
		t.Errorf("slow_down Retry-After = %q", got)
	}

	// Browser must be signed in.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	pageResp, err := noRedirect.Get(srv.URL + "/auth/device?code=" + userCode)
	if err != nil {
		t.Fatal(err)
	}
	pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusFound || !strings.HasPrefix(pageResp.Header.Get("Location"), "/login?next=") {
		t.Fatalf("anonymous page = %d loc=%q", pageResp.StatusCode, pageResp.Header.Get("Location"))
	}
	decoded, _ := url.Parse(pageResp.Header.Get("Location"))
	if !strings.Contains(decoded.Query().Get("next"), "/auth/device?code="+userCode) {
		t.Errorf("next lost code: %q", decoded.Query().Get("next"))
	}

	// Sign in.
	loginResp, err := client.Get(srv.URL + "/test-login")
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("test login = %d", loginResp.StatusCode)
	}
	pageResp, err = client.Get(srv.URL + "/auth/device?code=" + userCode)
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusOK || !strings.Contains(string(pageBody), "Living Room TV") {
		t.Fatalf("approval page = %d body=%s", pageResp.StatusCode, pageBody)
	}
	m := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindSubmatch(pageBody)
	if len(m) != 2 {
		t.Fatalf("csrf token not found in page")
	}
	csrf := string(m[1])

	// Missing CSRF rejected.
	badResp, err := client.PostForm(srv.URL+"/auth/device/approve", url.Values{"code": {userCode}})
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("csrf-less approve = %d", badResp.StatusCode)
	}

	approveResp, err := client.PostForm(srv.URL+"/auth/device/approve", url.Values{"csrf_token": {csrf}, "code": {userCode}})
	if err != nil {
		t.Fatal(err)
	}
	approveBody, _ := io.ReadAll(approveResp.Body)
	approveResp.Body.Close()
	if approveResp.StatusCode != http.StatusOK && approveResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve = %d body=%s", approveResp.StatusCode, approveBody)
	}
	// Poll approved -> session cookie and user payload.
	resp, out = postJSONReq(t, client, srv.URL+"/api/auth/device/poll", map[string]string{"device_code": deviceCode})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approved poll = %d %v", resp.StatusCode, out)
	}
	if out["token_type"] != "Cookie" || out["cookie_name"] != middleware.SessionCookieName {
		t.Fatalf("unexpected poll payload: %v", out)
	}
	if out["token"] == nil || out["token"] == "" {
		t.Error("approved poll returned empty token")
	}
	u, _ := out["user"].(map[string]interface{})
	if u == nil || u["username"] != "approver" {
		t.Fatalf("user payload = %v", out["user"])
	}
	// Session cookie must authenticate /session as the approving user.
	sessResp, err := client.Get(srv.URL + "/session")
	if err != nil {
		t.Fatal(err)
	}
	sessBody, _ := io.ReadAll(sessResp.Body)
	sessResp.Body.Close()
	if !strings.Contains(string(sessBody), `"auth_method":"device"`) || !strings.Contains(string(sessBody), `"user_id":1`) {
		t.Fatalf("session = %s", sessBody)
	}
	// Second poll is invalid_grant.
	resp, out = postJSONReq(t, client, srv.URL+"/api/auth/device/poll", map[string]string{"device_code": deviceCode})
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "invalid_grant" {
		t.Fatalf("replay poll = %d %v", resp.StatusCode, out)
	}
}

func TestDevicePairingDenyAndExpiryAndBadCode(t *testing.T) {
	setupDeviceDB(t)
	user := newDeviceUser(t, "denier")
	r := deviceTestRouter(user)
	srv := httptest.NewServer(r)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	if resp, err := client.Get(srv.URL + "/test-login"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("test login failed: %v", err)
	}

	deviceCode, userCode := startPairing(t, client, srv.URL)
	pageResp, err := client.Get(srv.URL + "/auth/device?code=" + userCode)
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	csrf := string(regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindSubmatch(pageBody)[1])

	// Deny.
	denyResp, err := client.PostForm(srv.URL+"/auth/device/deny", url.Values{"csrf_token": {csrf}, "code": {userCode}})
	if err != nil {
		t.Fatal(err)
	}
	denyResp.Body.Close()
	if denyResp.StatusCode != http.StatusOK && denyResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("deny = %d", denyResp.StatusCode)
	}
	resp, out := postJSONReq(t, client, srv.URL+"/api/auth/device/poll", map[string]string{"device_code": deviceCode})
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "access_denied" {
		t.Fatalf("denied poll = %d %v", resp.StatusCode, out)
	}

	// Expired.
	d2, u2 := startPairing(t, client, srv.URL)
	database.DB.Model(&database.DeviceAuthorization{}).
		Where("user_code_hash = ?", hashDeviceSecret(u2)).
		Update("expires_at", time.Now().Add(-time.Minute).Unix())
	resp, out = postJSONReq(t, client, srv.URL+"/api/auth/device/poll", map[string]string{"device_code": d2})
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "expired_token" {
		t.Fatalf("expired poll = %d %v", resp.StatusCode, out)
	}
	var count int64
	database.DB.Model(&database.DeviceAuthorization{}).Where("device_code_hash = ?", hashDeviceSecret(d2)).Count(&count)
	if count != 0 {
		t.Error("expired row should be deleted after poll")
	}

	// Unknown code.
	resp, out = postJSONReq(t, client, srv.URL+"/api/auth/device/poll", map[string]string{"device_code": "unknown"})
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "invalid_grant" {
		t.Fatalf("unknown poll = %d %v", resp.StatusCode, out)
	}

	// Bad manual code on page and approve.
	badPage, err := client.Get(srv.URL + "/auth/device?code=NOTVALID")
	if err != nil {
		t.Fatal(err)
	}
	bb, _ := io.ReadAll(badPage.Body)
	badPage.Body.Close()
	if badPage.StatusCode != http.StatusBadRequest || !strings.Contains(string(bb), "not valid") {
		t.Fatalf("bad page = %d %s", badPage.StatusCode, bb)
	}
	// Invalid approve returns 400, and 10 failures trigger 429.
	for i := 0; i < 10; i++ {
		ap, err := client.PostForm(srv.URL+"/auth/device/approve", url.Values{"csrf_token": {csrf}, "code": {"ZZZZZZ"}})
		if err != nil {
			t.Fatal(err)
		}
		ap.Body.Close()
	}
	ap, err := client.PostForm(srv.URL+"/auth/device/approve", url.Values{"csrf_token": {csrf}, "code": {"ZZZZZZ"}})
	if err != nil {
		t.Fatal(err)
	}
	ap.Body.Close()
	if ap.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("failed approve after limit = %d, want 429", ap.StatusCode)
	}
}

func TestDeviceStartRateLimit(t *testing.T) {
	setupDeviceDB(t)
	r := deviceTestRouter(nil)
	srv := httptest.NewServer(r)
	defer srv.Close()
	client := &http.Client{}
	for i := 0; i < 5; i++ {
		resp, _ := postJSONReq(t, client, srv.URL+"/api/auth/device/start", map[string]string{"device_name": "x"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("start %d status %d", i, resp.StatusCode)
		}
	}
	resp, _ := postJSONReq(t, client, srv.URL+"/api/auth/device/start", map[string]string{"device_name": "x"})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("6th start status %d, want 429", resp.StatusCode)
	}
}
