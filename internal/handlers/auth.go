package handlers

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/audit"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"github.com/martynvdijke/sandwitches-go/internal/tasks"
	"github.com/martynvdijke/sandwitches-go/internal/utils"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/pbkdf2"
	"gorm.io/gorm"
)

// verifyPassword checks a stored password hash against the supplied password.
// Supports bcrypt (native, used by new signups) and Django PBKDF2 hashes
// (pbkdf2_sha256$..., carried over from the old Django backend) so that
// migrated users can keep logging in with their original passwords.
func verifyPassword(stored, password string) bool {
	if strings.HasPrefix(stored, "$2a$") || strings.HasPrefix(stored, "$2b$") || strings.HasPrefix(stored, "$2y$") {
		return bcrypt.CompareHashAndPassword([]byte(stored), []byte(password)) == nil
	}
	return verifyDjangoPBKDF2(stored, password)
}

// verifyDjangoPBKDF2 verifies a Django PBKDF2-SHA256 hash of the form
// pbkdf2_sha256$iterations$salt$b64hash.
func verifyDjangoPBKDF2(stored, password string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations <= 0 {
		return false
	}
	salt := parts[2]
	expected, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	dk := pbkdf2.Key([]byte(password), []byte(salt), iterations, 32, sha256.New)
	return subtle.ConstantTimeCompare(dk, expected) == 1
}

type SignupForm struct {
	Username    string `form:"username" binding:"required,min=3,max=150"`
	Password1   string `form:"password1" binding:"required,min=8"`
	Password2   string `form:"password2" binding:"required,eqfield=Password1"`
	FirstName   string `form:"first_name"`
	LastName    string `form:"last_name"`
	Email       string `form:"email" binding:"required,email"`
	Bio         string `form:"bio"`
	AcceptTerms bool   `form:"accept_terms"`
}

func SignupPage(c *gin.Context) {
	td := utils.NewTemplateData(c)
	c.HTML(http.StatusOK, "signup.html", td.ToGinH())
}

func Signup(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var form SignupForm
	if err := c.ShouldBind(&form); err != nil {
		audit.LogAuthFailure(c, "auth.signup.failure", form.Username, "signup rejected: invalid form", audit.OutcomeFailure, "invalid_form", nil)
		c.HTML(http.StatusOK, "signup.html", td.With("error", err.Error()).With("form", form).ToGinH())
		return
	}
	if !form.AcceptTerms {
		audit.LogAuthFailure(c, "auth.signup.failure", form.Username, "signup rejected: terms not accepted", audit.OutcomeFailure, "terms_not_accepted", nil)
		c.HTML(http.StatusOK, "signup.html", td.With("error", "You must accept the Terms of use and Privacy policy.").With("form", form).ToGinH())
		return
	}

	var count int64
	database.DB.Model(&database.User{}).Where("username = ?", form.Username).Count(&count)
	if count > 0 {
		audit.LogAuthFailure(c, "auth.signup.failure", form.Username, "signup rejected: username already taken", audit.OutcomeFailure, "username_taken", nil)
		c.HTML(http.StatusOK, "signup.html", td.With("error", "Username already taken").With("form", form).ToGinH())
		return
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(form.Password1), bcrypt.DefaultCost)
	if err != nil {
		audit.LogAuthFailure(c, "auth.signup.failure", form.Username, "signup failed: server error", audit.OutcomeFailure, "server_error", nil)
		c.HTML(http.StatusOK, "signup.html", td.With("error", "Server error").With("form", form).ToGinH())
		return
	}

	user := database.User{
		Username:        form.Username,
		Password:        string(hashed),
		FirstName:       form.FirstName,
		LastName:        form.LastName,
		Email:           form.Email,
		Bio:             form.Bio,
		Language:        "en",
		Theme:           "light",
		IsActive:        true,
		AcceptedTermsAt: ptrTime(time.Now()),
		DateJoined:      time.Now(),
	}

	if err := database.DB.Create(&user).Error; err != nil {
		audit.LogAuthFailure(c, "auth.signup.failure", form.Username, "signup failed: could not create account", audit.OutcomeFailure, "create_failed", nil)
		c.HTML(http.StatusOK, "signup.html", td.With("error", "Could not create account").With("form", form).ToGinH())
		return
	}

	var communityGroup database.Group
	if err := database.DB.Where("name = ?", "community").First(&communityGroup).Error; err == nil {
		database.DB.Model(&user).Association("Favorites").Append(nil)
		database.DB.Exec("INSERT INTO user_groups (user_id, group_id) VALUES (?, ?)", user.ID, communityGroup.ID)
	}

	session := sessions.Default(c)
	middleware.SetSessionUser(session, &user)
	if err := session.Save(); err != nil {
		c.HTML(http.StatusOK, "signup.html", td.With("error", "Session error").ToGinH())
		return
	}

	audit.LogForUser(c, &user, "password", "auth.signup", "user", strconv.FormatUint(uint64(user.ID), 10),
		user.Username+" created account", audit.OutcomeSuccess, map[string]any{"email": user.Email})

	utils.AddFlash(c, "success", "Welcome to Sandwitches!")
	c.Redirect(http.StatusFound, "/")
}

type LoginForm struct {
	Username string `form:"username" binding:"required"`
	Password string `form:"password" binding:"required"`
	Next     string `form:"next"`
}

// demoCredentials is the shared public login advertised on the login page.
// main sets it from config before routing starts; zero value means disabled.
var demoCredentials struct {
	enabled  bool
	username string
	password string
}

// SetDemoCredentials publishes the shared demo login to the web login page.
func SetDemoCredentials(enabled bool, username, password string) {
	demoCredentials.enabled = enabled
	demoCredentials.username = username
	demoCredentials.password = password
}

func ptrTime(t time.Time) *time.Time { return &t }

// demoLoginData adds the demo-login keys every login render needs.
func demoLoginData(h gin.H) gin.H {
	h["demo_enabled"] = demoCredentials.enabled
	if demoCredentials.enabled {
		h["demo_username"] = demoCredentials.username
		h["demo_password"] = demoCredentials.password
	}
	return h
}

// loginLimiter throttles credential stuffing and password guessing per client
// IP and per account. Five failures within 15 minutes lock that key for 15
// minutes; a successful login clears both counters.
var loginLimiter = middleware.NewLoginLimiter(5, 15*time.Minute, 15*time.Minute)

// ResetLoginLimiterForTest clears process-wide limiter state between tests.
func ResetLoginLimiterForTest() { loginLimiter.Reset() }

// safeNext only allows same-origin, absolute-path redirect targets. Anything
// that could send the browser to another host (scheme, host, protocol-relative
// URL, backslash tricks) falls back to the home page.
func safeNext(next string) string {
	next = strings.TrimSpace(next)
	if next == "" {
		return "/"
	}
	if strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.IsAbs() || u.Host != "" || u.Scheme != "" {
		return "/"
	}
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(next, "//") {
		return "/"
	}
	return next
}

func LoginPage(c *gin.Context) {
	next := safeNext(c.Query("next"))
	errMsg := c.Query("error")
	c.HTML(http.StatusOK, "login.html", demoLoginData(gin.H{"next": next, "error": errMsg, "oidc_enabled": loadOIDCConfig().valid()}))
}

func Login(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var form LoginForm
	if err := c.ShouldBind(&form); err != nil {
		c.HTML(http.StatusOK, "login.html", demoLoginData(td.With("error", "Invalid form").With("next", safeNext(form.Next)).ToGinH()))
		return
	}

	if allowed, wait := loginLimiter.Allow(c.ClientIP(), form.Username); !allowed {
		seconds := int(wait.Seconds())
		if seconds < 1 {
			seconds = 1
		}
		c.Header("Retry-After", strconv.Itoa(seconds))
		audit.LogAuthFailure(c, "auth.login.failure", form.Username, "login blocked for "+form.Username+": rate limited", audit.OutcomeDenied, "rate_limited", nil)
		c.HTML(http.StatusTooManyRequests, "login.html", demoLoginData(td.
			With("error", "Too many failed login attempts. Please try again later.").
			With("next", safeNext(form.Next)).
			With("form", form).ToGinH()))
		return
	}

	var user database.User
	if err := database.DB.Where("username = ?", form.Username).First(&user).Error; err != nil {
		loginLimiter.Failure(c.ClientIP(), form.Username)
		audit.LogAuthFailure(c, "auth.login.failure", form.Username, "failed login for "+form.Username+": invalid credentials", audit.OutcomeFailure, "invalid_credentials", nil)
		c.HTML(http.StatusOK, "login.html", demoLoginData(td.With("error", "Invalid username or password").With("next", safeNext(form.Next)).With("form", form).ToGinH()))
		return
	}

	if !verifyPassword(user.Password, form.Password) {
		loginLimiter.Failure(c.ClientIP(), form.Username)
		audit.LogAuthFailure(c, "auth.login.failure", form.Username, "failed login for "+form.Username+": invalid credentials", audit.OutcomeFailure, "invalid_credentials", nil)
		c.HTML(http.StatusOK, "login.html", demoLoginData(td.With("error", "Invalid username or password").With("next", safeNext(form.Next)).With("form", form).ToGinH()))
		return
	}

	loginLimiter.Success(c.ClientIP(), form.Username)

	now := time.Now()
	user.LastLogin = &now
	database.DB.Save(&user)

	session := sessions.Default(c)
	middleware.SetSessionUser(session, &user)
	if err := session.Save(); err != nil {
		c.HTML(http.StatusOK, "login.html", demoLoginData(td.With("error", "Session error").With("next", safeNext(form.Next)).ToGinH()))
		return
	}

	audit.LogForUser(c, &user, "password", "auth.login.success", "user", strconv.FormatUint(uint64(user.ID), 10),
		user.Username+" signed in", audit.OutcomeSuccess, nil)

	utils.AddFlash(c, "success", "Welcome back, "+user.Username+"!")
	c.Redirect(http.StatusFound, safeNext(form.Next))
}

func Logout(c *gin.Context) {
	if user := middleware.GetUser(c); user != nil {
		audit.LogForUser(c, user, "", "auth.logout", "user", strconv.FormatUint(uint64(user.ID), 10),
			user.Username+" signed out", audit.OutcomeSuccess, nil)
	}
	session := sessions.Default(c)
	session.Clear()
	_ = session.Save()
	clearOIDCCookies(c)
	cfg := loadOIDCConfig()
	if cfg.valid() {
		c.Redirect(http.StatusFound, cfg.LogoutURL)
		return
	}
	utils.AddFlash(c, "success", "You have been logged out")
	c.Redirect(http.StatusFound, "/")
}

const resetTokenTTL = 24 * time.Hour

type ForgotPasswordForm struct {
	Email string `form:"email" binding:"required,email"`
}

// generateResetToken returns a cryptographically random, URL-safe token.
func generateResetToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashResetToken hashes a raw reset token so the plaintext is never stored.
func hashResetToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// validResetToken looks up an unused, unexpired reset token by its raw value.
func validResetToken(token string) (*database.PasswordResetToken, error) {
	if token == "" {
		return nil, fmt.Errorf("empty token")
	}
	var rt database.PasswordResetToken
	if err := database.DB.Where("token_hash = ?", hashResetToken(token)).First(&rt).Error; err != nil {
		return nil, err
	}
	if rt.UsedAt != nil {
		return nil, fmt.Errorf("token already used")
	}
	if time.Now().After(rt.ExpiresAt) {
		return nil, fmt.Errorf("token expired")
	}
	return &rt, nil
}

func ForgotPasswordPage(c *gin.Context) {
	td := utils.NewTemplateData(c)
	c.HTML(http.StatusOK, "forgot_password.html", td.ToGinH())
}

func ForgotPassword(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var form ForgotPasswordForm
	if err := c.ShouldBind(&form); err != nil {
		c.HTML(http.StatusOK, "forgot_password.html", td.With("error", "Enter a valid email address").ToGinH())
		return
	}

	// Always report success regardless of whether the account exists so the
	// endpoint cannot be used to enumerate registered emails.
	td.With("sent", true)

	var user database.User
	if err := database.DB.Where("email = ?", form.Email).First(&user).Error; err != nil {
		audit.LogAuthFailure(c, "auth.password.forgot", "", "password reset requested for unknown email", audit.OutcomeFailure, "unknown_email", nil)
		c.HTML(http.StatusOK, "forgot_password.html", td.ToGinH())
		return
	}

	// Invalidate any previously issued tokens for this user (single active token).
	database.DB.Model(&database.PasswordResetToken{}).
		Where("user_id = ? AND used_at IS NULL", user.ID).
		Update("used_at", time.Now())

	token, err := generateResetToken()
	if err != nil {
		log.Printf("password reset token generation failed: %v", err)
		c.HTML(http.StatusOK, "forgot_password.html", td.ToGinH())
		return
	}

	rt := database.PasswordResetToken{
		UserID:    user.ID,
		TokenHash: hashResetToken(token),
		ExpiresAt: time.Now().Add(resetTokenTTL),
	}
	if err := database.DB.Create(&rt).Error; err != nil {
		log.Printf("password reset token save failed: %v", err)
		c.HTML(http.StatusOK, "forgot_password.html", td.ToGinH())
		return
	}

	resetURL := fmt.Sprintf("%s/reset-password?token=%s", baseURL(c), token)
	subject := "Reset your Sandwitches password"
	textBody := fmt.Sprintf("You requested a password reset. Open this link to choose a new password:\n\n%s\n\nIf you didn't request this, you can ignore this email.", resetURL)
	htmlBody := fmt.Sprintf("<p>You requested a password reset. Open this link to choose a new password:</p><p><a href=\"%s\">%s</a></p>", resetURL, resetURL)
	if tasks.EmailEnabled() {
		tasks.SendHTMLEmail(user.Email, subject, textBody, htmlBody)
	} else {
		log.Printf("[password-reset] reset link for %s: %s", user.Email, resetURL)
	}

	audit.LogForUser(c, &user, "password", "auth.password.forgot", "user", strconv.FormatUint(uint64(user.ID), 10),
		user.Username+" requested a password reset", audit.OutcomeSuccess, map[string]any{"email_sent": tasks.EmailEnabled()})

	c.HTML(http.StatusOK, "forgot_password.html", td.ToGinH())
}

type ResetPasswordForm struct {
	Token     string `form:"token" binding:"required"`
	Password1 string `form:"password1" binding:"required,min=8"`
	Password2 string `form:"password2" binding:"required,eqfield=Password1"`
}

func ResetPasswordPage(c *gin.Context) {
	td := utils.NewTemplateData(c)
	token := c.Query("token")
	if _, err := validResetToken(token); err != nil {
		c.HTML(http.StatusOK, "reset_password.html", td.With("error", "This reset link is invalid or has expired.").ToGinH())
		return
	}
	c.HTML(http.StatusOK, "reset_password.html", td.With("token", token).ToGinH())
}

func ResetPassword(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var form ResetPasswordForm
	if err := c.ShouldBind(&form); err != nil {
		audit.LogAuthFailure(c, "auth.password.reset.failure", "", "password reset rejected: invalid form", audit.OutcomeFailure, "invalid_form", nil)
		c.HTML(http.StatusOK, "reset_password.html", td.With("error", "Passwords must match and be at least 8 characters.").With("token", form.Token).ToGinH())
		return
	}

	rt, err := validResetToken(form.Token)
	if err != nil {
		audit.LogAuthFailure(c, "auth.password.reset.failure", "", "password reset rejected: invalid or expired token", audit.OutcomeDenied, "invalid_token", nil)
		c.HTML(http.StatusOK, "reset_password.html", td.With("error", "This reset link is invalid or has expired.").With("token", form.Token).ToGinH())
		return
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(form.Password1), bcrypt.DefaultCost)
	if err != nil {
		c.HTML(http.StatusOK, "reset_password.html", td.With("error", "Server error").With("token", form.Token).ToGinH())
		return
	}

	now := time.Now()
	// Bump the session version in the same write as the new password so every
	// cookie handed out before the reset stops working.
	if err := database.DB.Model(&database.User{}).Where("id = ?", rt.UserID).
		Updates(map[string]interface{}{
			"password":        string(hashed),
			"session_version": gorm.Expr("CASE WHEN session_version < 1 THEN 2 ELSE session_version + 1 END"),
		}).Error; err != nil {
		c.HTML(http.StatusOK, "reset_password.html", td.With("error", "Server error").With("token", form.Token).ToGinH())
		return
	}
	// Any other outstanding reset link for this account is now void.
	database.DB.Model(&database.PasswordResetToken{}).
		Where("user_id = ? AND used_at IS NULL AND id <> ?", rt.UserID, rt.ID).
		Update("used_at", now)
	database.DB.Model(&database.PasswordResetToken{}).Where("id = ?", rt.ID).Update("used_at", now)

	var resetUser database.User
	if err := database.DB.First(&resetUser, rt.UserID).Error; err == nil {
		audit.LogForUser(c, &resetUser, "password", "auth.password.reset", "user", strconv.FormatUint(uint64(resetUser.ID), 10),
			resetUser.Username+" reset their password", audit.OutcomeSuccess, nil)
	} else {
		audit.LogOutcome(c, "auth.password.reset", "user", strconv.FormatUint(uint64(rt.UserID), 10), "password reset completed", audit.OutcomeSuccess, nil)
	}

	utils.AddFlash(c, "success", "Password reset. You can log in now.")
	c.Redirect(http.StatusFound, "/login")
}

func SetupPage(c *gin.Context) {
	var count int64
	database.DB.Model(&database.User{}).Where("is_superuser = ?", true).Count(&count)
	if count > 0 {
		c.Redirect(http.StatusFound, "/")
		return
	}
	td := utils.NewTemplateData(c)
	c.HTML(http.StatusOK, "setup.html", td.ToGinH())
}

func Setup(c *gin.Context) {
	var count int64
	database.DB.Model(&database.User{}).Where("is_superuser = ?", true).Count(&count)
	if count > 0 {
		c.Redirect(http.StatusFound, "/")
		return
	}
	td := utils.NewTemplateData(c)

	var form SignupForm
	if err := c.ShouldBind(&form); err != nil {
		audit.LogAuthFailure(c, "auth.setup.failure", form.Username, "first-admin setup rejected: invalid form", audit.OutcomeFailure, "invalid_form", nil)
		c.HTML(http.StatusOK, "setup.html", td.With("error", err.Error()).With("form", form).ToGinH())
		return
	}
	if !form.AcceptTerms {
		audit.LogAuthFailure(c, "auth.setup.failure", form.Username, "first-admin setup rejected: terms not accepted", audit.OutcomeFailure, "terms_not_accepted", nil)
		c.HTML(http.StatusOK, "setup.html", td.With("error", "You must accept the Terms of use and Privacy policy.").With("form", form).ToGinH())
		return
	}

	hashed, _ := bcrypt.GenerateFromPassword([]byte(form.Password1), bcrypt.DefaultCost)
	user := database.User{
		Username:        form.Username,
		Password:        string(hashed),
		Email:           form.Email,
		IsSuperuser:     true,
		IsStaff:         true,
		IsActive:        true,
		Language:        "en",
		Theme:           "light",
		AcceptedTermsAt: ptrTime(time.Now()),
		DateJoined:      time.Now(),
	}
	database.DB.Create(&user)

	var adminGroup database.Group
	database.DB.Where("name = ?", "admin").First(&adminGroup)
	database.DB.Exec("INSERT INTO user_groups (user_id, group_id) VALUES (?, ?)", user.ID, adminGroup.ID)

	session := sessions.Default(c)
	middleware.SetSessionUser(session, &user)
	_ = session.Save()

	audit.LogForUser(c, &user, "password", "auth.setup", "user", strconv.FormatUint(uint64(user.ID), 10),
		user.Username+" created the first admin account", audit.OutcomeSuccess, map[string]any{"email": user.Email, "role": "superuser"})

	utils.AddFlash(c, "success", "Admin account created")
	c.Redirect(http.StatusFound, "/dashboard/")
}

func AuthUser(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"user": middleware.GetUser(c)})
}
