package handlers

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/audit"
	"github.com/martynvdijke/sandwitches-go/internal/config"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"github.com/martynvdijke/sandwitches-go/internal/utils"
	"gorm.io/gorm"
)

const (
	// DevicePairingTTL is how long the companion has to complete browser
	// approval before the pending request expires.
	DevicePairingTTL = 600
	// DevicePairingInterval is the minimum number of seconds between polls.
	DevicePairingInterval = 2

	deviceUserCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	deviceUserCodeLen      = 6
)

var (
	errDevicePending = errors.New("device authorization pending")
	errDeviceExpired = errors.New("device authorization expired")
	errDeviceInvalid = errors.New("device authorization invalid")
	errDeviceDenied  = errors.New("device authorization denied")
)

type deviceStartResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// hashDeviceSecret returns the SHA-256 hex digest used to store device and
// user codes without keeping their plaintext at rest.
func hashDeviceSecret(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// normalizeDeviceUserCode canonicalises a user-entered 6-character code:
// uppercase, removing spaces, dashes and underscores. It returns "" when the
// value is not exactly 6 characters from the unambiguous alphabet.
func normalizeDeviceUserCode(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(raw) {
		switch r {
		case ' ', '-', '_':
			continue
		}
		if !strings.ContainsRune(deviceUserCodeAlphabet, r) {
			return ""
		}
		b.WriteRune(r)
	}
	if b.Len() != deviceUserCodeLen {
		return ""
	}
	return b.String()
}

// formatDeviceUserCode groups the six characters for display only.
func formatDeviceUserCode(code string) string {
	if len(code) == deviceUserCodeLen {
		return code[:3] + "-" + code[3:]
	}
	return code
}

func generateDeviceUserCode() (string, error) {
	max := big.NewInt(int64(len(deviceUserCodeAlphabet)))
	var b strings.Builder
	for i := 0; i < deviceUserCodeLen; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(deviceUserCodeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

func generateDeviceCode() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// deviceRateLimiter is a small per-key token bucket used by the public
// pairing endpoints so they are not exposed to unrelated API/global caps.
type deviceRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*deviceRateBucket
	rate    float64
	burst   float64
}

type deviceRateBucket struct {
	tokens float64
	last   time.Time
}

func newDeviceRateLimiter(rate, burst float64) *deviceRateLimiter {
	return &deviceRateLimiter{buckets: map[string]*deviceRateBucket{}, rate: rate, burst: burst}
}

func (l *deviceRateLimiter) allow(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	b, ok := l.buckets[key]
	if !ok {
		b = &deviceRateBucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		wait := 1
		if l.rate > 0 {
			wait = int((1 - b.tokens) / l.rate)
			if wait < 1 {
				wait = 1
			}
		}
		return false, wait
	}
	b.tokens--
	return true, 0
}

func (l *deviceRateLimiter) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buckets = map[string]*deviceRateBucket{}
}

var (
	deviceStartLimiter = newDeviceRateLimiter(10.0/3600.0, 5) // 10/hour, burst 5
	devicePollLimiter  = newDeviceRateLimiter(60.0/60.0, 60)  // 60/min
	deviceApproveMu    sync.Mutex
	deviceApproveFails = map[string]deviceFailEntry{}
)

type deviceFailEntry struct {
	count   int
	resetAt time.Time
}

const deviceApproveWindow = 15 * time.Minute

// ResetDevicePairingLimitersForTest clears limiter state between tests.
func ResetDevicePairingLimitersForTest() {
	deviceStartLimiter.reset()
	devicePollLimiter.reset()
	deviceApproveMu.Lock()
	deviceApproveFails = map[string]deviceFailEntry{}
	deviceApproveMu.Unlock()
}

func deviceApproveBlocked(key string, now time.Time) (bool, int) {
	deviceApproveMu.Lock()
	defer deviceApproveMu.Unlock()
	e, ok := deviceApproveFails[key]
	if !ok || !now.Before(e.resetAt) {
		return false, 0
	}
	if e.count >= 10 {
		return true, int(e.resetAt.Sub(now).Seconds()) + 1
	}
	return false, 0
}

func deviceApproveFailure(key string, now time.Time) {
	deviceApproveMu.Lock()
	defer deviceApproveMu.Unlock()
	e, ok := deviceApproveFails[key]
	if !ok || !now.Before(e.resetAt) {
		e = deviceFailEntry{resetAt: now.Add(deviceApproveWindow)}
	}
	e.count++
	deviceApproveFails[key] = e
}

func deviceApproveSuccess(key string) {
	deviceApproveMu.Lock()
	delete(deviceApproveFails, key)
	deviceApproveMu.Unlock()
}

func deviceCleanup() {
	now := time.Now().Unix()
	// Expired pending requests are removed eagerly; terminal rows are kept for
	// a day so audits and status pages do not lose recent outcomes.
	database.DB.Where("expires_at <= ?", now).Delete(&database.DeviceAuthorization{})
	devicePruneTerminal(now)
}

func devicePruneTerminal(now int64) {
	old := now - 24*60*60
	database.DB.Where("expires_at <= ? AND (approved_at IS NOT NULL OR denied_at IS NOT NULL OR consumed_at IS NOT NULL)", old).
		Delete(&database.DeviceAuthorization{})
}

func devicePageBase(c *gin.Context) string {
	return strings.TrimRight(baseURL(c), "/")
}

func truncateDeviceName(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 200 {
		return string(r[:200])
	}
	return s
}

func deviceIP(c *gin.Context) string {
	ip := c.ClientIP()
	if len(ip) > 100 {
		ip = ip[:100]
	}
	return ip
}

// DeviceAuthStart begins a device pairing request. It is public and returns
// the wire device code exactly once; only its hash is stored.
func DeviceAuthStart(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if allowed, wait := deviceStartLimiter.allow("start:" + deviceIP(c)); !allowed {
		c.Header("Retry-After", strconv.Itoa(wait))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate_limited", "error_description": "Too many pairing requests. Try again later."})
		return
	}
	var req struct {
		DeviceName string `json:"device_name"`
	}
	// An empty body is allowed; body decoding errors are ignored so a malformed
	// body still falls back to a default device label.
	_ = c.ShouldBindJSON(&req)
	deviceName := truncateDeviceName(req.DeviceName)
	if deviceName == "" {
		deviceName = truncateDeviceName(c.Request.UserAgent())
	}
	if deviceName == "" {
		deviceName = truncateDeviceName(c.Request.Host)
	}

	deviceCleanup()

	deviceCode, err := generateDeviceCode()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	now := time.Now().Unix()
	row := database.DeviceAuthorization{
		DeviceCodeHash: hashDeviceSecret(deviceCode),
		DeviceName:     deviceName,
		IP:             deviceIP(c),
		CreatedAt:      now,
		ExpiresAt:      now + DevicePairingTTL,
	}
	var userCode string
	created := false
	for attempt := 0; attempt < 3; attempt++ {
		userCode, err = generateDeviceUserCode()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
			return
		}
		row.UserCodeHash = hashDeviceSecret(userCode)
		if err := database.DB.Create(&row).Error; err != nil {
			continue
		}
		created = true
		break
	}
	if !created {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}

	audit.Log(c, "auth.device.start", "device", "", "device pairing started for "+deviceName,
		map[string]any{"device_name": deviceName, "expires_at": row.ExpiresAt})

	verificationURI := devicePageBase(c) + "/auth/device"
	c.JSON(http.StatusOK, deviceStartResponse{
		DeviceCode:              deviceCode,
		UserCode:                userCode,
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURI + "?code=" + url.QueryEscape(userCode),
		ExpiresIn:               DevicePairingTTL,
		Interval:                DevicePairingInterval,
	})
}

func deviceError(c *gin.Context, code, description string, retryAfter int) {
	if retryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
	}
	body := gin.H{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	c.JSON(http.StatusBadRequest, body)
}

type deviceUserJSON struct {
	ID       uint   `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Role     string `json:"role"`
}

func deviceUserRole(u *database.User) string {
	switch {
	case u.IsSuperuser:
		return "admin"
	case u.IsStaff:
		return "staff"
	default:
		return "user"
	}
}

func deviceUserResponse(u *database.User) deviceUserJSON {
	name := strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
	if name == "" {
		name = u.Username
	}
	return deviceUserJSON{
		ID:       u.ID,
		Name:     name,
		Username: u.Username,
		Email:    u.Email,
		Role:     deviceUserRole(u),
	}
}

func sessionCookieValue(c *gin.Context) string {
	resp := &http.Response{Header: c.Writer.Header()}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == middleware.SessionCookieName {
			return cookie.Value
		}
	}
	return ""
}

// DeviceAuthPoll checks a device code and, once approved, consumes it
// atomically and creates the normal signed session cookie for the device.
func DeviceAuthPoll(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if allowed, wait := devicePollLimiter.allow("poll:" + deviceIP(c)); !allowed {
		c.Header("Retry-After", strconv.Itoa(wait))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate_limited", "error_description": "Too many poll requests. Slow down."})
		return
	}
	var req struct {
		DeviceCode string `json:"device_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.DeviceCode) == "" {
		deviceError(c, "invalid_grant", "The device code is invalid.", 0)
		return
	}
	hash := hashDeviceSecret(strings.TrimSpace(req.DeviceCode))

	devicePruneTerminal(time.Now().Unix())
	var row database.DeviceAuthorization
	err := database.DB.Where("device_code_hash = ?", hash).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		deviceError(c, "invalid_grant", "The device code is invalid or was already used.", 0)
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	now := time.Now().Unix()
	if row.ConsumedAt != nil {
		deviceError(c, "invalid_grant", "The device code was already used.", 0)
		return
	}
	if row.ExpiresAt <= now {
		database.DB.Where("device_code_hash = ?", hash).Delete(&database.DeviceAuthorization{})
		deviceError(c, "expired_token", "The pairing request expired.", 0)
		return
	}
	if row.DeniedAt != nil {
		deviceError(c, "access_denied", "The pairing request was denied.", 0)
		return
	}
	if row.UserID != nil && row.ApprovedAt != nil {
		var user database.User
		if err := database.DB.First(&user, *row.UserID).Error; err != nil {
			deviceError(c, "access_denied", "The approving account is no longer available.", 0)
			return
		}
		if !user.IsActive {
			deviceError(c, "access_denied", "The approving account is disabled.", 0)
			return
		}
		closedAt := now
		res := database.DB.Model(&database.DeviceAuthorization{}).
			Where("device_code_hash = ? AND user_id IS NOT NULL AND approved_at IS NOT NULL AND denied_at IS NULL AND consumed_at IS NULL AND expires_at > ?", hash, now).
			Update("consumed_at", closedAt)
		if res.Error != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
			return
		}
		if res.RowsAffected != 1 {
			// Another poll won the race or the row changed state.
			deviceError(c, "invalid_grant", "The device code is invalid or was already used.", 0)
			return
		}
		loginAt := time.Now()
		user.LastLogin = &loginAt
		_ = database.DB.Model(&user).Update("last_login", loginAt).Error
		session := sessions.Default(c)
		session.Clear()
		middleware.SetSessionUser(session, &user)
		session.Set("auth_method", "device")
		if err := session.Save(); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "session_error"})
			return
		}
		audit.LogForUser(c, &user, "device", "auth.device.login", "user", strconv.FormatUint(uint64(user.ID), 10),
			user.Username+" signed in from paired device "+row.DeviceName, audit.OutcomeSuccess,
			map[string]any{"device_name": row.DeviceName})
		token := sessionCookieValue(c)
		expiresIn := int(config.DefaultSessionTTL.Seconds())
		c.JSON(http.StatusOK, gin.H{
			"token":       token,
			"token_type":  "Cookie",
			"cookie_name": middleware.SessionCookieName,
			"expires_in":  expiresIn,
			"user":        deviceUserResponse(&user),
		})
		return
	}

	// Still waiting for the user to approve or deny in the browser.
	if row.LastPolledAt != nil && now-*row.LastPolledAt < DevicePairingInterval {
		database.DB.Model(&database.DeviceAuthorization{}).
			Where("device_code_hash = ?", hash).
			Update("last_polled_at", now)
		deviceError(c, "slow_down", "Polling too quickly. Wait before the next poll.", 5)
		return
	}
	database.DB.Model(&database.DeviceAuthorization{}).
		Where("device_code_hash = ?", hash).
		Update("last_polled_at", now)
	deviceError(c, "authorization_pending", "The user has not approved this sign-in yet.", DevicePairingInterval)
}

type devicePageView struct {
	State        string
	Code         string
	CodeDisplay  string
	Device       string
	IP           string
	CreatedAt    string
	ExpiresAt    string
	Message      string
	Email        string
	SignedInName string
}

func renderDevicePage(c *gin.Context, status int, data devicePageView) {
	if data.Email == "" {
		if u := middleware.GetUser(c); u != nil {
			data.Email = u.Email
			data.SignedInName = u.Username
		}
	}
	td := utils.NewTemplateData(c)
	h := td.With("state", data.State).
		With("code", data.Code).
		With("code_display", data.CodeDisplay).
		With("device", data.Device).
		With("ip", data.IP).
		With("created_at", data.CreatedAt).
		With("expires_at", data.ExpiresAt).
		With("message", data.Message).
		With("email", data.Email).
		With("signed_in_name", data.SignedInName).
		ToGinH()
	c.Header("Cache-Control", "no-store")
	c.HTML(status, "device.html", h)
}

func formatUnixTime(v int64) string {
	if v <= 0 {
		return ""
	}
	return time.Unix(v, 0).UTC().Format("2006-01-02 15:04 UTC")
}

// DeviceApprovalPage shows the browser half of the pairing flow. It requires
// an existing signed-in session and supports manual entry of the 6-character
// code.
func DeviceApprovalPage(c *gin.Context) {
	rawCode := strings.TrimSpace(c.Query("code"))
	statusParam := strings.TrimSpace(c.Query("status"))
	view := devicePageView{Code: rawCode, CodeDisplay: rawCode}
	if u := middleware.GetUser(c); u != nil {
		view.Email = u.Email
		view.SignedInName = u.Username
	}
	if rawCode == "" {
		if statusParam == "denied" {
			view.State = "denied"
			view.Message = "Nothing was approved. You can close this page."
		} else if statusParam == "approved" {
			view.State = "approved"
		} else {
			view.State = "entry"
		}
		renderDevicePage(c, http.StatusOK, view)
		return
	}
	code := normalizeDeviceUserCode(rawCode)
	if code == "" {
		view.State = "invalid"
		view.Message = "That sign-in code is not valid. Enter the 6-character code shown on your device."
		renderDevicePage(c, http.StatusBadRequest, view)
		return
	}
	view.Code = code
	view.CodeDisplay = formatDeviceUserCode(code)

	var row database.DeviceAuthorization
	if err := database.DB.Where("user_code_hash = ?", hashDeviceSecret(code)).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			view.State = "invalid"
			view.Message = "That sign-in code is not valid. Enter the 6-character code shown on your device."
			renderDevicePage(c, http.StatusBadRequest, view)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	view.Device = row.DeviceName
	view.IP = row.IP
	view.CreatedAt = formatUnixTime(row.CreatedAt)
	view.ExpiresAt = formatUnixTime(row.ExpiresAt)
	now := time.Now().Unix()
	switch {
	case row.DeniedAt != nil:
		view.State = "denied"
		view.Message = "This sign-in request was cancelled."
	case row.ApprovedAt != nil || statusParam == "approved":
		view.State = "approved"
		view.Message = "You're signed in. Return to the Sandwitches app; you can close this tab."
	case row.ExpiresAt <= now:
		view.State = "expired"
		view.Message = "This sign-in request has expired. Start again from the Sandwitches app."
	case statusParam == "denied":
		view.State = "denied"
		view.Message = "This sign-in request was cancelled."
	default:
		view.State = "pending"
	}
	status := http.StatusOK
	if view.State == "expired" {
		status = http.StatusBadRequest
	}
	renderDevicePage(c, status, view)
}

func deviceApproveKey(c *gin.Context, user *database.User) string {
	return "approve:" + strconv.FormatUint(uint64(user.ID), 10) + ":" + deviceIP(c)
}

func deviceFailResponse(c *gin.Context, u *database.User, retry int) {
	c.Header("Retry-After", strconv.Itoa(retry))
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate_limited", "error_description": "Too many failed approval attempts. Try again later."})
}

// DeviceApprove binds a pending request to the signed-in user.
func DeviceApprove(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	now := time.Now()
	key := deviceApproveKey(c, user)
	if blocked, retry := deviceApproveBlocked(key, now); blocked {
		deviceFailResponse(c, user, retry)
		return
	}
	rawCode := strings.TrimSpace(c.PostForm("code"))
	view := devicePageView{Code: rawCode, CodeDisplay: rawCode, Email: user.Email, SignedInName: user.Username}
	code := normalizeDeviceUserCode(rawCode)
	if code == "" {
		deviceApproveFailure(key, now)
		view.State = "invalid"
		view.Message = "That sign-in code is not valid. Enter the 6-character code shown on your device."
		renderDevicePage(c, http.StatusBadRequest, view)
		return
	}
	view.Code = code
	view.CodeDisplay = formatDeviceUserCode(code)
	userCodeHash := hashDeviceSecret(code)
	unixNow := now.Unix()
	res := database.DB.Model(&database.DeviceAuthorization{}).
		Where("user_code_hash = ? AND user_id IS NULL AND approved_at IS NULL AND denied_at IS NULL AND consumed_at IS NULL AND expires_at > ?", userCodeHash, unixNow).
		Updates(map[string]interface{}{"user_id": user.ID, "approved_at": unixNow})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	if res.RowsAffected == 1 {
		deviceApproveSuccess(key)
		audit.Log(c, "auth.device.approve", "device", "", user.Username+" approved a device sign-in", nil)
		c.Redirect(http.StatusSeeOther, "/auth/device?code="+url.QueryEscape(code)+"&status=approved")
		return
	}
	// No row changed: allow repeating approval by the same user for a still-live
	// request, otherwise report the actual state.
	var row database.DeviceAuthorization
	err := database.DB.Where("user_code_hash = ?", userCodeHash).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		deviceApproveFailure(key, now)
		view.State = "invalid"
		view.Message = "That sign-in code is not valid. Enter the 6-character code shown on your device."
		renderDevicePage(c, http.StatusBadRequest, view)
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	if row.ExpiresAt <= unixNow {
		deviceApproveFailure(key, now)
		view.State = "expired"
		view.Message = "This sign-in request has expired. Start again from the Sandwitches app."
		renderDevicePage(c, http.StatusBadRequest, view)
		return
	}
	if row.DeniedAt != nil {
		deviceApproveFailure(key, now)
		view.State = "denied"
		view.Message = "This sign-in request was already cancelled."
		renderDevicePage(c, http.StatusBadRequest, view)
		return
	}
	if row.UserID != nil && *row.UserID == user.ID && row.ApprovedAt != nil {
		deviceApproveSuccess(key)
		audit.Log(c, "auth.device.approve", "device", "", user.Username+" re-confirmed a device sign-in", nil)
		c.Redirect(http.StatusSeeOther, "/auth/device?code="+url.QueryEscape(code)+"&status=approved")
		return
	}
	deviceApproveFailure(key, now)
	view.State = "invalid"
	view.Message = "This sign-in request is no longer valid. It may have expired, been cancelled, or already been approved by another account."
	renderDevicePage(c, http.StatusBadRequest, view)
}

// DeviceDeny marks a pending request as denied so the companion poll stops
// with access_denied.
func DeviceDeny(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	code := normalizeDeviceUserCode(c.PostForm("code"))
	if code == "" {
		c.Redirect(http.StatusSeeOther, "/auth/device?status=denied")
		return
	}
	now := time.Now().Unix()
	res := database.DB.Model(&database.DeviceAuthorization{}).
		Where("user_code_hash = ? AND approved_at IS NULL AND consumed_at IS NULL AND denied_at IS NULL", hashDeviceSecret(code)).
		Update("denied_at", now)
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	if res.RowsAffected == 1 {
		audit.Log(c, "auth.device.deny", "device", "", user.Username+" denied a device sign-in", nil)
		c.Redirect(http.StatusSeeOther, "/auth/device?code="+url.QueryEscape(code)+"&status=denied")
		return
	}
	// Repeating deny is fine; anything else falls back to the status page.
	var row database.DeviceAuthorization
	if err := database.DB.Where("user_code_hash = ?", hashDeviceSecret(code)).First(&row).Error; err == nil && row.DeniedAt != nil {
		c.Redirect(http.StatusSeeOther, "/auth/device?code="+url.QueryEscape(code)+"&status=denied")
		return
	}
	c.Redirect(http.StatusSeeOther, "/auth/device?status=denied")
}
