package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/config"
)

func TestNewSessionStoreMaxAge(t *testing.T) {
	cases := []struct {
		name string
		ttl  time.Duration
		want int
	}{
		{"default", config.DefaultSessionTTL, 7776000},
		{"custom", 720 * time.Hour, 720 * 3600},
		{"zero falls back", 0, 7776000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			cfg := &config.Config{SecretKey: "test-secret", SessionTTL: tc.ttl}
			r := gin.New()
			r.Use(sessions.Sessions("sandwitches_session", newSessionStore(cfg)))
			r.GET("/set", func(c *gin.Context) {
				s := sessions.Default(c)
				s.Set("user_id", 1)
				if err := s.Save(); err != nil {
					t.Errorf("save session: %v", err)
				}
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/set", nil)
			r.ServeHTTP(w, req)
			var sessionCookie *http.Cookie
			for _, c := range w.Result().Cookies() {
				if c.Name == "sandwitches_session" {
					sessionCookie = c
				}
			}
			if sessionCookie == nil {
				t.Fatal("no session cookie issued")
			}
			if sessionCookie.MaxAge != tc.want {
				t.Fatalf("MaxAge = %d, want %d", sessionCookie.MaxAge, tc.want)
			}
			if !sessionCookie.HttpOnly {
				t.Error("session cookie should be HttpOnly")
			}
			if !sessionCookie.Secure {
				t.Error("session cookie should be Secure when Debug is false")
			}
		})
	}
}
