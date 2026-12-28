package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/api"
	"github.com/martynvdijke/sandwitches-go/internal/audit"
	"github.com/martynvdijke/sandwitches-go/internal/config"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/demo"
	"github.com/martynvdijke/sandwitches-go/internal/handlers"
	"github.com/martynvdijke/sandwitches-go/internal/mcp"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"github.com/martynvdijke/sandwitches-go/internal/notifications"
	"github.com/martynvdijke/sandwitches-go/internal/render"
	"github.com/martynvdijke/sandwitches-go/internal/tasks"
	"github.com/martynvdijke/sandwitches-go/internal/telemetry"
	"go.opentelemetry.io/otel/trace"
)

var Version = "dev"

func main() {
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tel := telemetry.Setup(ctx, Version)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tel.Shutdown(shutdownCtx); err != nil {
			log.Printf("Telemetry shutdown error: %v", err)
		}
	}()

	setupLogFile(cfg, tel.LogWriter)
	log.Printf("Telemetry enabled: %t", tel.Enabled)

	database.Init(cfg)
	notifications.Init(database.DB)
	tasks.Init(cfg)

	djangoDB := os.Getenv("Django_DB_PATH")
	if djangoDB == "" {
		for _, p := range []string{"db.sqlite3", "/config/db.sqlite3"} {
			if _, err := os.Stat(p); err == nil {
				djangoDB = p
				break
			}
		}
	}
	if djangoDB != "" {
		log.Printf("Checking for Django database at: %s", djangoDB)
		if err := database.MigrateFromDjango(djangoDB); err != nil {
			log.Printf("Django migration skipped: %v", err)
		}
	}

	// Drop legacy Django tables (django_*, sandwitches_*, auth_*) after a
	// verified backup, once, so the database no longer contains dead tables.
	database.CleanupLegacy(cfg)

	// The shared demo login is public by design. Failure to provision it is
	// logged but never prevents the instance from starting. Advertise the
	// credentials only after provisioning succeeded, otherwise the login page
	// and API would offer a demo login that cannot work.
	demoAvailable := false
	if err := demo.Ensure(context.Background(), database.DB, cfg); err != nil {
		log.Printf("Demo account not available: %v", err)
	} else {
		demoAvailable = cfg.DemoUserEnabled
	}

	handlers.SetMediaRoot(cfg.MediaRoot)
	api.SetMediaRoot(cfg.MediaRoot)
	handlers.SetLegalConfig(cfg)
	handlers.SetDemoCredentials(demoAvailable, cfg.DemoUserUsername, cfg.DemoUserPassword)
	api.SetDemoCredentials(demoAvailable, cfg.DemoUserUsername, cfg.DemoUserPassword)

	router := setupRouter(cfg, tel)

	port := "6270"
	if p := os.Getenv("PORT"); p != "" {
		port = p
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Starting server on :%s", port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Failed to start server: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("Shutting down server...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Server shutdown error: %v", err)
	}
}

// newSessionStore builds the signed-cookie session store. gin-contrib's cookie
// store only updates the HTTP cookie options; the embedded gorilla CookieStore
// keeps its securecookie codec at the default 30-day max age unless MaxAge is
// applied as well. Without that, the signed value is rejected server-side after
// 30 days even though the browser holds a longer-lived cookie.
func newSessionStore(cfg *config.Config) sessions.Store {
	sessionTTL := cfg.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = config.DefaultSessionTTL
	}
	sessionMaxAge := int(sessionTTL.Seconds())
	store := cookie.NewStore([]byte(cfg.SecretKey))
	if m, ok := store.(interface{ MaxAge(int) }); ok {
		m.MaxAge(sessionMaxAge)
	} else {
		log.Printf("Warning: session store does not support MaxAge; signed session lifetime may be capped")
	}
	store.Options(sessions.Options{
		Path:     "/",
		MaxAge:   sessionMaxAge,
		HttpOnly: true,
		Secure:   !cfg.Debug,
	})
	return store
}

func setupRouter(cfg *config.Config, tel *telemetry.Telemetry) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	if cfg.Debug {
		gin.SetMode(gin.DebugMode)
	}

	router := gin.New()
	if err := middleware.ConfigureTrustedProxies(router, cfg.TrustedProxies); err != nil {
		log.Printf("Warning: could not configure trusted proxies: %v", err)
	}
	if h := tel.GinMiddleware(); h != nil {
		router.Use(h)
	}
	if h := tel.MetricsMiddleware(); h != nil {
		router.Use(h)
	}
	router.Use(middleware.RequestID())
	router.Use(gin.LoggerWithFormatter(func(param gin.LogFormatterParams) string {
		rid, _ := param.Keys["request_id"].(string)
		if rid == "" {
			rid = "-"
		}
		tid := "-"
		if sc := trace.SpanContextFromContext(param.Request.Context()); sc.IsValid() {
			tid = sc.TraceID().String()
		}
		return fmt.Sprintf("[%s] %s %s %d %s request_id=%s trace_id=%s\n",
			param.TimeStamp.Format("2006-01-02 15:04:05"),
			param.Method,
			param.Path,
			param.StatusCode,
			param.Latency,
			rid,
			tid,
		)
	}))
	router.Use(gin.Recovery())

	sessionTTL := cfg.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = config.DefaultSessionTTL
	}
	router.Use(sessions.Sessions("sandwitches_session", newSessionStore(cfg)))

	router.SetFuncMap(template.FuncMap{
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
		"seq": func(n int) []int {
			s := make([]int, n)
			for i := range s {
				s[i] = i
			}
			return s
		},
		"dict": func(values ...interface{}) map[string]interface{} {
			m := make(map[string]interface{})
			for i := 0; i < len(values); i += 2 {
				m[fmt.Sprint(values[i])] = values[i+1]
			}
			return m
		},
		"default": func(def, val interface{}) interface{} {
			if val == nil || val == "" {
				return def
			}
			return val
		},
		"first": func(s string) string {
			if len(s) > 0 {
				return string(s[0])
			} else {
				return ""
			}
		},
		"urlencode": func(s string) string { return strings.ReplaceAll(s, " ", "+") },
		"has": func(s string, list []string) bool {
			for _, v := range list {
				if v == s {
					return true
				}
			}
			return false
		},
		"floatmul": func(a float64, b int) float64 { return a * float64(b) },
		"striptags": func(s string) string {
			return strings.Map(func(r rune) rune {
				if r == '<' || r == '>' {
					return -1
				}
				return r
			}, s)
		},
		"truncatechars": func(n int, s string) string {
			runes := []rune(s)
			if len(runes) > n {
				return string(runes[:n]) + "..."
			}
			return s
		},
		"safe": func(s string) template.HTML { return template.HTML(s) },
		"convert_markdown": func(s string) template.HTML {
			md := s
			md = strings.ReplaceAll(md, "\n\n", "</p><p>")
			md = "<p>" + md + "</p>"
			md = strings.ReplaceAll(md, "**", "<strong>")
			md = strings.ReplaceAll(md, "__", "<em>")
			return template.HTML(md)
		},
		"to_json": func(v interface{}) template.JS {
			b, _ := json.Marshal(v)
			return template.JS(string(b))
		},
		"iso8601_duration": func(minutes interface{}) string {
			m := 0
			switch v := minutes.(type) {
			case int:
				m = v
			case *int:
				if v != nil {
					m = *v
				}
			}
			return fmt.Sprintf("PT%dM", m)
		},
		"floatformat": func(precision int, val interface{}) string {
			f := 0.0
			switch v := val.(type) {
			case float64:
				f = v
			case *float64:
				if v != nil {
					f = *v
				}
			}
			return fmt.Sprintf("%."+fmt.Sprint(precision)+"f", f)
		},
		"version": func() string { return Version },
		"umami": func() template.HTML {
			host := strings.TrimSuffix(os.Getenv("UMAMI_HOST"), "/")
			id := os.Getenv("UMAMI_WEBSITE_ID")
			if host == "" || id == "" {
				return ""
			}
			if !strings.Contains(host, "://") {
				host = "https://" + strings.TrimPrefix(host, "/")
			}
			// ponytail: host/id from env (admin-controlled), escape id only.
			// data-do-not-track makes Umami honour the browser DNT signal for
			// signed-out visitors, who have no account-level opt-out.
			return template.HTML(`<script defer src="` + host + `/script.js" data-website-id="` + template.HTMLEscapeString(id) + `" data-do-not-track="true"></script>`)
		},
		"thumb": func(path string, width int) string {
			if path == "" || strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "data:") {
				return path
			}
			trimmed := strings.TrimPrefix(path, "/media")
			return "/thumb" + trimmed + "?w=" + strconv.Itoa(width)
		},
	})

	templatesDir := "templates"
	tmpl := template.New("").Funcs(router.FuncMap)
	filepath.Walk(templatesDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		relPath, _ := filepath.Rel(templatesDir, path)
		relPath = filepath.ToSlash(relPath)
		b, err := os.ReadFile(path)
		if err != nil {
			log.Fatalf("Failed to read template %s: %v", path, err)
		}
		content := string(b)
		if strings.Contains(content, "{{ define ") || strings.Contains(content, "{{ block ") {
			tmpl = template.Must(tmpl.Parse(content))
		} else {
			tmpl = template.Must(tmpl.Parse(`{{ define "` + relPath + `" }}` + content + `{{ end }}`))
		}
		return nil
	})
	router.HTMLRender = render.HTMLRender{Template: tmpl}

	router.StaticFS("/static", http.Dir("static"))
	router.StaticFS("/media", http.Dir(cfg.MediaRoot))
	router.GET("/thumb/*path", handlers.Thumbnail)
	router.StaticFile("/favicon.ico", "static/icons/favicon.svg")

	// MCP server (Streamable HTTP, JSON-RPC 2.0) guarded by bearer tokens: the
	// optional SANDWITCHES_MCP_TOKEN deployment token (staff/operator) or hashed
	// personal tokens in api_tokens (owning user + scopes). Registered before the
	// browser-session, CSRF and SPA/static fallback middleware so cookies,
	// CSRF tokens and OIDC redirects never apply to this route.
	router.Any("/api/mcp", audit.Middleware(), middleware.MCPAuth(), mcp.NewHandler(database.DB).Handle)

	router.Use(middleware.OptionalAuth())
	renewalInterval := sessionTTL / 4
	if renewalInterval > 24*time.Hour {
		renewalInterval = 24 * time.Hour
	}
	if renewalInterval <= 0 {
		renewalInterval = time.Hour
	}
	router.Use(middleware.RefreshSession(renewalInterval))
	router.Use(audit.Middleware())

	// Legal pages must stay readable without an account. They are registered
	// before the CSRF group so anonymous store reviewers do not get a session
	// cookie just by reading the policy.
	router.GET("/privacy", handlers.PrivacyPage)
	router.GET("/terms", handlers.TermsPage)
	router.GET("/account/delete", handlers.AccountDeletePage)

	router.GET("/feeds/latest", handlers.LatestRecipesFeed)

	router.GET("/setup", handlers.SetupPage)
	router.POST("/setup", handlers.Setup)

	router.GET("/signup", handlers.SignupPage)
	router.POST("/signup", handlers.Signup)

	router.GET("/login", handlers.LoginPage)
	router.POST("/login", handlers.Login)
	router.GET("/login/oidc", handlers.OIDCLogin)
	router.GET("/api/auth/oidc/callback", handlers.OIDCCallback)
	router.GET("/api/auth/oidc/status", handlers.OIDCStatus)
	router.POST("/api/auth/mobile/exchange", handlers.MobileAuthExchange)

	// 6-character device pairing: public JSON endpoints and Signed-in browser
	// approval page, registered before the SPA/session middleware.
	router.POST("/api/auth/device/start", handlers.DeviceAuthStart)
	router.POST("/api/auth/device/poll", handlers.DeviceAuthPoll)
	router.GET("/auth/device", middleware.AuthRequired(), middleware.CSRFMiddleware(), handlers.DeviceApprovalPage)
	router.POST("/auth/device/approve", middleware.AuthRequired(), middleware.CSRFMiddleware(), handlers.DeviceApprove)
	router.POST("/auth/device/deny", middleware.AuthRequired(), middleware.CSRFMiddleware(), handlers.DeviceDeny)

	router.GET("/forgot-password", handlers.ForgotPasswordPage)
	router.POST("/forgot-password", handlers.ForgotPassword)
	router.GET("/reset-password", handlers.ResetPasswordPage)
	router.POST("/reset-password", handlers.ResetPassword)

	router.GET("/logout", handlers.Logout)

	web := router.Group("/")
	web.Use(middleware.CSRFMiddleware())
	{
		web.GET("/", handlers.Index)
		web.GET("/recipes/:slug", handlers.RecipeDetail)
		web.GET("/recipes/:slug/cooking", handlers.RecipeCooking)
		web.GET("/orders/track/:token", handlers.OrderTracker)

		web.GET("/favorites", middleware.AuthRequired(), handlers.Favorites)
		web.GET("/community", middleware.AuthRequired(), handlers.Community)
		web.POST("/community", middleware.AuthRequired(), handlers.Community)

		web.GET("/profile", middleware.AuthRequired(), handlers.UserProfile)
		web.POST("/profile", middleware.AuthRequired(), handlers.UserProfile)

		web.GET("/settings", middleware.AuthRequired(), handlers.UserSettings)
		web.POST("/settings", middleware.AuthRequired(), handlers.UserSettings)
		// registered outside the CSRF group below so AuthRequired runs first

		web.GET("/orders/:id", middleware.AuthRequired(), handlers.UserOrderDetail)

		web.GET("/cart", middleware.AuthRequired(), handlers.ViewCart)
		web.POST("/cart/add/:id", middleware.AuthRequired(), handlers.AddToCart)
		web.POST("/cart/remove/:id", middleware.AuthRequired(), handlers.RemoveFromCart)
		web.POST("/cart/update/:id", middleware.AuthRequired(), handlers.UpdateCartQuantity)
		web.POST("/cart/checkout", middleware.AuthRequired(), handlers.Checkout)

		web.POST("/recipes/order/:id", middleware.AuthRequired(), handlers.OrderRecipe)

		web.POST("/recipes/rate/:id", middleware.AuthRequired(), handlers.RecipeRate)
		web.POST("/recipes/favorite/:id", middleware.AuthRequired(), handlers.ToggleFavorite)

		admin := web.Group("/dashboard", middleware.StaffRequired())
		{
			admin.GET("", handlers.AdminDashboard)

			admin.GET("/recipes", handlers.AdminRecipeList)
			admin.GET("/recipes/add", handlers.AdminRecipeAdd)
			admin.POST("/recipes/add", handlers.AdminRecipeAdd)
			admin.GET("/recipes/:id/edit", handlers.AdminRecipeEdit)
			admin.POST("/recipes/:id/edit", handlers.AdminRecipeEdit)
			admin.GET("/recipes/:id/delete", handlers.AdminRecipeDelete)
			admin.POST("/recipes/:id/delete", handlers.AdminRecipeDelete)
			admin.POST("/recipes/:id/approve", handlers.AdminRecipeApprove)
			admin.POST("/recipes/:id/rotate", handlers.AdminRecipeRotate)

			admin.GET("/approvals", handlers.AdminRecipeApprovalList)

			admin.GET("/users", handlers.AdminUserList)
			admin.GET("/users/:id/edit", handlers.AdminUserEdit)
			admin.POST("/users/:id/edit", handlers.AdminUserEdit)
			admin.GET("/users/:id/delete", handlers.AdminUserDelete)
			admin.POST("/users/:id/delete", handlers.AdminUserDelete)

			admin.GET("/tags", handlers.AdminTagList)
			admin.GET("/tags/add", handlers.AdminTagAdd)
			admin.POST("/tags/add", handlers.AdminTagAdd)
			admin.GET("/tags/:id/edit", handlers.AdminTagEdit)
			admin.POST("/tags/:id/edit", handlers.AdminTagEdit)
			admin.GET("/tags/:id/delete", handlers.AdminTagDelete)
			admin.POST("/tags/:id/delete", handlers.AdminTagDelete)

			admin.GET("/orders", handlers.AdminOrderList)
			admin.POST("/orders/:id/status", handlers.AdminOrderUpdateStatus)

			admin.GET("/ratings", handlers.AdminRatingList)
			admin.GET("/ratings/:id/delete", handlers.AdminRatingDelete)
			admin.POST("/ratings/:id/delete", handlers.AdminRatingDelete)

			admin.GET("/settings", handlers.AdminSettings)
			admin.POST("/settings", handlers.AdminSettings)
			admin.POST("/settings/test-email", handlers.AdminTestEmail)

			admin.GET("/logs", handlers.AdminLogs)
			admin.POST("/logs", handlers.AdminLogs)
			admin.GET("/audit", handlers.AdminAuditLogs)
			admin.GET("/tasks", handlers.AdminTasks)
		}
	}

	router.GET("/api/admin/audit", middleware.StaffRequired(), handlers.AdminAuditAPI)

	// Account deletion: authenticate before CSRF so signed-out users are
	// redirected to login instead of getting a bare 403.
	router.POST("/settings/account/delete", middleware.AuthRequired(), middleware.CSRFMiddleware(), handlers.DeleteAccount)

	apiGroup := router.Group("/api")
	apiGroup.Use(middleware.CORS(cfg.APICORSOrigins))
	apiGroup.Use(middleware.RateLimit(cfg.APIRateLimitRate, cfg.APIRateLimitBurst))
	api.RegisterRoutes(apiGroup)

	return router
}
