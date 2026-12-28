package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/audit"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"github.com/martynvdijke/sandwitches-go/internal/notifications"
)

// notificationPingInterval keeps proxies and browsers from dropping an idle
// SSE connection without sending a full event.
const notificationPingInterval = 25 * time.Second

// notificationsStream is the Server-Sent Events endpoint for web clients.
func notificationsStream(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}

	service := notifications.Default()
	if service == nil || service.Hub() == nil {
		apiError(c, http.StatusServiceUnavailable, "Notifications are not available")
		return
	}

	events, cancel := service.Hub().Register(user.ID)
	defer cancel()

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	if _, err := fmt.Fprint(c.Writer, ": connected\n\n"); err != nil {
		return
	}
	c.Writer.Flush()

	ticker := time.NewTicker(notificationPingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.Request.Context().Done():
			return
		case ev := <-events:
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(c.Writer, "event: notification\ndata: %s\n\n", payload); err != nil {
				return
			}
			c.Writer.Flush()
		case <-ticker.C:
			if _, err := fmt.Fprint(c.Writer, "event: ping\ndata: {}\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}

type deviceTokenInput struct {
	Token    string `json:"token" binding:"required"`
	Platform string `json:"platform"`
}

// registerDeviceToken upserts an FCM token for the authenticated user.
func registerDeviceToken(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	var input deviceTokenInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := RegisterDeviceToken(database.DB, user, input.Token, input.Platform); err != nil {
		writeMutationError(c, err)
		return
	}
	platform := input.Platform
	if platform == "" {
		platform = "android"
	}
	// Never record the FCM token itself, only that a device was registered.
	audit.Log(c, "device_token.register", "user", strconv.FormatUint(uint64(user.ID), 10),
		user.Username+" registered a push device ("+platform+")", map[string]any{"platform": platform})
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"registered": true}})
}

type deviceTokenDeleteInput struct {
	Token string `json:"token" binding:"required"`
}

// unregisterDeviceToken removes a token owned by the authenticated user.
func unregisterDeviceToken(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	var input deviceTokenDeleteInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := UnregisterDeviceToken(database.DB, user, input.Token); err != nil {
		writeMutationError(c, err)
		return
	}
	// Never record the FCM token itself.
	audit.Log(c, "device_token.unregister", "user", strconv.FormatUint(uint64(user.ID), 10),
		user.Username+" unregistered a push device", nil)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"removed": true}})
}

func notificationPreferences(data gin.H) gin.H {
	return gin.H{"data": data}
}

// getNotificationPreferences returns the four per-user notification switches.
func getNotificationPreferences(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	c.JSON(http.StatusOK, notificationPreferences(gin.H{
		"notify_new_recipes": user.NotifyNewRecipes,
		"notify_new_orders":  user.NotifyNewOrders,
		"notify_web":         user.NotifyWeb,
		"notify_push":        user.NotifyPush,
	}))
}

type notificationPreferencesInput struct {
	NotifyNewRecipes *bool `json:"notify_new_recipes"`
	NotifyNewOrders  *bool `json:"notify_new_orders"`
	NotifyWeb        *bool `json:"notify_web"`
	NotifyPush       *bool `json:"notify_push"`
}

// updateNotificationPreferences patches only the supplied switches.
func updateNotificationPreferences(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	var input notificationPreferencesInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	prefs, err := UpdateNotificationPreferences(database.DB, user, NotificationPreferencesInput{
		NotifyNewRecipes: input.NotifyNewRecipes,
		NotifyNewOrders:  input.NotifyNewOrders,
		NotifyWeb:        input.NotifyWeb,
		NotifyPush:       input.NotifyPush,
	})
	if err != nil {
		writeMutationError(c, err)
		return
	}
	audit.Log(c, "notification.preferences.update", "user", strconv.FormatUint(uint64(user.ID), 10),
		user.Username+" updated notification preferences", map[string]any{
			"notify_new_recipes": prefs["notify_new_recipes"],
			"notify_new_orders":  prefs["notify_new_orders"],
			"notify_web":         prefs["notify_web"],
			"notify_push":        prefs["notify_push"],
		})
	c.JSON(http.StatusOK, notificationPreferences(gin.H{
		"notify_new_recipes": prefs["notify_new_recipes"],
		"notify_new_orders":  prefs["notify_new_orders"],
		"notify_web":         prefs["notify_web"],
		"notify_push":        prefs["notify_push"],
	}))
}
