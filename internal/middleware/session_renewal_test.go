package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/database"
)

func seedSessionCookie(t *testing.T, values map[interface{}]interface{}) *http.Cookie {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := cookie.NewStore([]byte("test-secret-12345678901234567890"))
	r := gin.New()
	r.Use(sessions.Sessions("sandwitches_session", store))
	r.GET("/seed", func(c *gin.Context) {
		s := sessions.Default(c)
		for k, v := range values {
			s.Set(k, v)
		}
		if err := s.Save(); err != nil {
			t.Errorf("save seed session: %v", err)
		}
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/seed", nil))
	for _, c := range w.Result().Cookies() {
		if c.Name == "sandwitches_session" {
			return c
		}
	}
	t.Fatal("seed did not issue session cookie")
	return nil
}

func setupRefreshRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	store := cookie.NewStore([]byte("test-secret-12345678901234567890"))
	r := gin.New()
	r.Use(sessions.Sessions("sandwitches_session", store))
	// Simulate OptionalAuth having resolved the user.
	r.Use(func(c *gin.Context) {
		c.Set("user", &database.User{ID: 1})
		c.Next()
	})
	r.Use(RefreshSession(time.Hour))
	r.GET("/test", func(c *gin.Context) {
		s := sessions.Default(c)
		c.JSON(http.StatusOK, gin.H{
			"user_id":    s.Get("user_id"),
			"csrf_token": s.Get("csrf_token"),
			"renewed":    s.Get("session_renewed_at"),
		})
	})
	return r
}

func TestRefreshSessionRenewsStaleCookieAndKeepsValues(t *testing.T) {
	old := time.Now().Add(-2 * time.Hour).Unix()
	seed := seedSessionCookie(t, map[interface{}]interface{}{
		"user_id":           uint(1),
		"csrf_token":        "csrf-value",
		sessionRenewedAtKey: old,
		"session_version":   1,
	})
	r := setupRefreshRouter()

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.AddCookie(seed)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var renewed *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "sandwitches_session" {
			renewed = c
		}
	}
	if renewed == nil {
		t.Fatal("stale authenticated session was not renewed")
	}
	if !strings.Contains(w.Body.String(), `"csrf_token":"csrf-value"`) {
		t.Fatalf("csrf token lost after renewal: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"user_id":1`) {
		t.Fatalf("user_id lost after renewal: %s", w.Body.String())
	}

	// A fresh renewal timestamp must not trigger another Set-Cookie.
	req2 := httptest.NewRequest(http.MethodGet, "/test", nil)
	req2.AddCookie(renewed)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("second status %d: %s", w2.Code, w2.Body.String())
	}
	for _, c := range w2.Result().Cookies() {
		if c.Name == "sandwitches_session" {
			t.Fatal("fresh session should not be renewed again within interval")
		}
	}
	if !strings.Contains(w2.Body.String(), `"csrf_token":"csrf-value"`) {
		t.Fatalf("csrf token lost after round trip: %s", w2.Body.String())
	}
}

func TestRefreshSessionSkipsAnonymous(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := cookie.NewStore([]byte("test-secret-12345678901234567890"))
	r := gin.New()
	r.Use(sessions.Sessions("sandwitches_session", store))
	r.Use(RefreshSession(time.Hour))
	r.GET("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if len(w.Result().Cookies()) != 0 {
		t.Fatalf("anonymous request should not set cookies, got %v", w.Result().Cookies())
	}
}
