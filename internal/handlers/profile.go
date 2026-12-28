package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/audit"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"github.com/martynvdijke/sandwitches-go/internal/utils"
	"gorm.io/gorm"
)

func UserProfile(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	td := utils.NewTemplateData(c)

	if c.Request.Method == "POST" {
		changed := []string{}
		if v := c.PostForm("first_name"); v != user.FirstName {
			changed = append(changed, "first_name")
			user.FirstName = v
		}
		if v := c.PostForm("last_name"); v != user.LastName {
			changed = append(changed, "last_name")
			user.LastName = v
		}
		if v := c.PostForm("email"); v != user.Email {
			changed = append(changed, "email")
			user.Email = v
		}
		if v := c.PostForm("bio"); v != user.Bio {
			changed = append(changed, "bio")
			user.Bio = v
		}
		database.DB.Save(user)
		audit.Log(c, "user.profile.update", "user", strconv.FormatUint(uint64(user.ID), 10),
			user.Username+" updated their profile", map[string]any{"changed_fields": changed})
		utils.AddFlash(c, "success", "Profile updated")
		c.Redirect(http.StatusFound, "/profile")
		return
	}

	var orders []database.Order
	status := c.Query("status")
	query := database.DB.Preload("Items.Recipe").Where("user_id = ?", user.ID)
	if status != "" {
		query = query.Where("status = ?", status)
	}

	sort := c.Query("sort")
	switch sort {
	case "date_asc":
		query = query.Order("created_at ASC")
	case "price_asc":
		query = query.Order("total_price ASC")
	case "price_desc":
		query = query.Order("total_price DESC")
	default:
		query = query.Order("created_at DESC")
	}

	page, perPage, offset := utils.GetPagination(c, 5)
	var total int64
	query.Session(&gorm.Session{}).Count(&total)
	pagination := utils.NewPagination(page, perPage, total)

	query.Limit(perPage).Offset(offset).Find(&orders)

	c.HTML(http.StatusOK, "profile.html", td.With("orders", orders).
		With("current_status", status).
		With("current_sort", c.Query("sort")).
		With("status_choices", OrderStatusChoices).
		With("pagination", pagination).
		ToGinH())
}

func UserSettings(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	td := utils.NewTemplateData(c)

	if c.Request.Method == "POST" {
		user.Language = c.PostForm("language")
		user.Theme = c.PostForm("theme")
		user.AnalyticsOptOut = c.PostForm("analytics_opt_out") == "on"
		user.NotifyNewRecipes = c.PostForm("notify_new_recipes") != ""
		user.NotifyNewOrders = c.PostForm("notify_new_orders") != ""
		user.NotifyWeb = c.PostForm("notify_web") != ""
		user.NotifyPush = c.PostForm("notify_push") != ""
		database.DB.Save(user)
		audit.Log(c, "user.settings.update", "user", strconv.FormatUint(uint64(user.ID), 10),
			user.Username+" updated their settings", map[string]any{
				"language":           user.Language,
				"theme":              user.Theme,
				"analytics_opt_out":  user.AnalyticsOptOut,
				"notify_new_recipes": user.NotifyNewRecipes,
				"notify_new_orders":  user.NotifyNewOrders,
				"notify_web":         user.NotifyWeb,
				"notify_push":        user.NotifyPush,
			})
		utils.AddFlash(c, "success", "Settings saved")
		c.Redirect(http.StatusFound, "/settings")
		return
	}

	c.HTML(http.StatusOK, "settings.html", td.With("user", user).ToGinH())
}

func UserOrderDetail(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	td := utils.NewTemplateData(c)

	id, _ := strconv.Atoi(c.Param("id"))
	var order database.Order
	if err := database.DB.Preload("Items.Recipe").Where("id = ? AND user_id = ?", id, user.ID).First(&order).Error; err != nil {
		c.HTML(http.StatusNotFound, "error.html", gin.H{"error": "Order not found"})
		return
	}

	c.HTML(http.StatusOK, "order_detail.html", td.With("order", order).ToGinH())
}

var OrderStatusChoices = []struct {
	Code  string
	Label string
}{
	{"PENDING", "Pending"},
	{"PREPARING", "Preparing"},
	{"MADE", "Made"},
	{"SHIPPED", "Shipped"},
	{"COMPLETED", "Completed"},
	{"CANCELLED", "Cancelled"},
}
