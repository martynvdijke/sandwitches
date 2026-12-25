package api

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/notifications"
	"gorm.io/gorm"
)

// ServiceError is a validation, authorization or not-found failure from a
// shared mutation. Handlers translate it to the API error envelope; MCP tools
// translate it to an MCP tool error with the same message.
type ServiceError struct {
	Status  int
	Message string
}

func (e *ServiceError) Error() string { return e.Message }

func svcErr(status int, message string) error {
	return &ServiceError{Status: status, Message: message}
}

// writeMutationError writes a shared mutation failure as the standard API
// error envelope.
func writeMutationError(c *gin.Context, err error) {
	var se *ServiceError
	if errors.As(err, &se) {
		apiError(c, se.Status, se.Message)
		return
	}
	apiError(c, http.StatusInternalServerError, "Something went wrong")
}

// CreateRecipe creates a recipe as user. Only staff or superusers may create
// recipes, matching POST /api/v1/recipes.
func CreateRecipe(db *gorm.DB, user *database.User, input RecipeCreateInput, imagePath string) (*database.Recipe, error) {
	if user == nil {
		return nil, svcErr(403, "Not authorized")
	}
	if !user.IsStaff && !user.IsSuperuser {
		return nil, svcErr(403, "Only admins can create recipes")
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return nil, svcErr(400, "title is required")
	}
	if input.Servings < 1 {
		input.Servings = 1
	}
	if input.Price != nil && (math.IsNaN(*input.Price) || math.IsInf(*input.Price, 0) || *input.Price < 0) {
		return nil, svcErr(400, "price must be zero or greater")
	}

	r := database.Recipe{
		Title:        title,
		Description:  input.Description,
		Ingredients:  input.Ingredients,
		Instructions: input.Instructions,
		Servings:     input.Servings,
		Price:        input.Price,
		Image:        imagePath,
		IsApproved:   true,
	}
	if user.ID != 0 {
		uploaderID := user.ID
		r.UploadedByID = &uploaderID
	}
	if err := db.Create(&r).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, svcErr(409, "A recipe with that title already exists")
		}
		return nil, svcErr(500, "Could not create recipe")
	}

	attachRecipeTags(db, r.ID, input.Tags)

	// Announce the recipe to users who opted in. Admin-created recipes are
	// announced too: this endpoint is the API equivalent of publishing.
	notifications.Default().NotifyNewRecipe(user.ID, r.ID, r.Title, "/recipes/"+r.Slug)

	db.Preload("Tags").Preload("FavoritedBy").First(&r, r.ID)
	return &r, nil
}

// UpdateRecipe applies a partial update as user. Staff may update any recipe;
// other users may update only recipes they uploaded.
func UpdateRecipe(db *gorm.DB, user *database.User, id uint, input RecipeUpdateInput) (*database.Recipe, error) {
	if user == nil {
		return nil, svcErr(403, "Not authorized")
	}
	var r database.Recipe
	if err := db.First(&r, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, svcErr(404, "Recipe not found")
		}
		return nil, svcErr(500, "Could not update recipe")
	}
	if !user.IsStaff && (r.UploadedByID == nil || *r.UploadedByID != user.ID) {
		return nil, svcErr(403, "Not authorized")
	}

	updates := map[string]interface{}{}
	if input.Title != nil {
		if strings.TrimSpace(*input.Title) == "" {
			return nil, svcErr(400, "title must not be empty")
		}
		updates["title"] = *input.Title
	}
	if input.Description != nil {
		updates["description"] = *input.Description
	}
	if input.Ingredients != nil {
		updates["ingredients"] = *input.Ingredients
	}
	if input.Instructions != nil {
		updates["instructions"] = *input.Instructions
	}
	if input.Servings != nil {
		if *input.Servings < 1 {
			return nil, svcErr(400, "servings must be >= 1")
		}
		updates["servings"] = *input.Servings
	}
	if input.Price != nil {
		if math.IsNaN(*input.Price) || math.IsInf(*input.Price, 0) || *input.Price < 0 {
			return nil, svcErr(400, "price must be zero or greater")
		}
		updates["price"] = *input.Price
	}
	if len(updates) > 0 {
		if err := db.Model(&r).Updates(updates).Error; err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return nil, svcErr(409, "A recipe with that title already exists")
			}
			return nil, svcErr(500, "Could not update recipe")
		}
	}

	if input.Tags != nil {
		if err := db.Exec("DELETE FROM recipe_tags WHERE recipe_id = ?", r.ID).Error; err != nil {
			return nil, svcErr(500, "Could not update recipe tags")
		}
		attachRecipeTags(db, r.ID, *input.Tags)
	}

	db.Preload("Tags").Preload("FavoritedBy").First(&r, id)
	return &r, nil
}

// DeleteRecipe deletes a recipe as user, enforcing the same staff/uploader
// ownership rule as DELETE /api/v1/recipes/:id.
func DeleteRecipe(db *gorm.DB, user *database.User, id uint) error {
	if user == nil {
		return svcErr(403, "Not authorized")
	}
	var r database.Recipe
	if err := db.First(&r, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return svcErr(404, "Recipe not found")
		}
		return svcErr(500, "Could not delete recipe")
	}
	if !user.IsStaff && (r.UploadedByID == nil || *r.UploadedByID != user.ID) {
		return svcErr(403, "Not authorized")
	}
	var ordered int64
	if err := db.Model(&database.OrderItem{}).Where("recipe_id = ?", r.ID).Count(&ordered).Error; err != nil {
		return svcErr(500, "Could not delete recipe")
	}
	if ordered > 0 {
		return svcErr(409, "Recipe has existing orders and cannot be deleted")
	}
	tx := db.Begin()
	if err := tx.Exec("DELETE FROM recipe_tags WHERE recipe_id = ?", r.ID).Error; err != nil {
		tx.Rollback()
		return svcErr(500, "Could not delete recipe")
	}
	if err := tx.Exec("DELETE FROM user_favorites WHERE recipe_id = ?", r.ID).Error; err != nil {
		tx.Rollback()
		return svcErr(500, "Could not delete recipe")
	}
	if err := tx.Where("recipe_id = ?", r.ID).Delete(&database.Rating{}).Error; err != nil {
		tx.Rollback()
		return svcErr(500, "Could not delete recipe")
	}
	if err := tx.Delete(&r).Error; err != nil {
		tx.Rollback()
		return svcErr(500, "Could not delete recipe")
	}
	if err := tx.Commit().Error; err != nil {
		return svcErr(500, "Could not delete recipe")
	}
	return nil
}

// UpsertRating creates or replaces the caller's rating for one recipe.
func UpsertRating(db *gorm.DB, user *database.User, recipeID uint, score float64, comment string, imagePath string) (*database.Rating, error) {
	if user == nil {
		return nil, svcErr(403, "Please sign in")
	}
	if recipeID == 0 {
		return nil, svcErr(404, "Recipe not found")
	}
	var recipe database.Recipe
	if err := db.First(&recipe, recipeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, svcErr(404, "Recipe not found")
		}
		return nil, svcErr(500, "Could not save rating")
	}
	if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 10 {
		return nil, svcErr(400, "score must be between 0 and 10")
	}

	var rating database.Rating
	if err := db.Where("recipe_id = ? AND user_id = ?", recipeID, user.ID).First(&rating).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, svcErr(500, "Could not save rating")
	}
	rating.RecipeID = recipeID
	rating.UserID = user.ID
	rating.Score = score
	rating.Comment = comment
	if imagePath != "" {
		rating.Image = imagePath
	}
	if err := db.Save(&rating).Error; err != nil {
		return nil, svcErr(500, "Could not save rating")
	}
	rating.User = *user
	return &rating, nil
}

// CreateTag creates a recipe tag. Staff only.
func CreateTag(db *gorm.DB, user *database.User, name string) (*database.Tag, error) {
	if user == nil || !user.IsStaff {
		return nil, svcErr(403, "Not authorized")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, svcErr(400, "name is required")
	}
	tag := database.Tag{Name: name}
	if err := db.Create(&tag).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, svcErr(409, "Tag already exists")
		}
		return nil, svcErr(500, "Could not create tag")
	}
	return &tag, nil
}

// UpdateTag renames a recipe tag. Staff only.
func UpdateTag(db *gorm.DB, user *database.User, id uint, name string) (*database.Tag, error) {
	if user == nil || !user.IsStaff {
		return nil, svcErr(403, "Not authorized")
	}
	var tag database.Tag
	if err := db.First(&tag, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, svcErr(404, "Tag not found")
		}
		return nil, svcErr(500, "Could not update tag")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, svcErr(400, "name is required")
	}
	tag.Name = name
	tag.Slug = ""
	if err := db.Save(&tag).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, svcErr(409, "Tag already exists")
		}
		return nil, svcErr(500, "Could not update tag")
	}
	return &tag, nil
}

// DeleteTag deletes a recipe tag. Staff only.
func DeleteTag(db *gorm.DB, user *database.User, id uint) error {
	if user == nil || !user.IsStaff {
		return svcErr(403, "Not authorized")
	}
	var tag database.Tag
	if err := db.First(&tag, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return svcErr(404, "Tag not found")
		}
		return svcErr(500, "Could not delete tag")
	}
	if err := db.Delete(&tag).Error; err != nil {
		return svcErr(500, "Could not delete tag")
	}
	return nil
}

// CreateOrder places a single-quantity order for user. The order belongs to
// the caller; any existing recipe may be ordered, matching POST /api/v1/orders.
func CreateOrder(db *gorm.DB, user *database.User, recipeID uint) (*database.Order, error) {
	if user == nil {
		return nil, svcErr(403, "Please sign in")
	}
	if recipeID == 0 {
		return nil, svcErr(400, "Recipe not found")
	}
	var recipe database.Recipe
	if err := db.First(&recipe, recipeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, svcErr(400, "Recipe not found")
		}
		return nil, svcErr(500, "Failed to create order")
	}

	price := 0.0
	if recipe.Price != nil {
		price = *recipe.Price
	}

	tx := db.Begin()
	order := database.Order{UserID: user.ID, Status: "PENDING", TotalPrice: price}
	if err := tx.Create(&order).Error; err != nil {
		tx.Rollback()
		return nil, svcErr(500, "Failed to create order")
	}
	if err := tx.Create(&database.OrderItem{OrderID: order.ID, RecipeID: recipe.ID, Quantity: 1, Price: price}).Error; err != nil {
		tx.Rollback()
		return nil, svcErr(500, "Failed to create order")
	}
	if err := tx.Commit().Error; err != nil {
		return nil, svcErr(500, "Failed to create order")
	}

	notifications.Default().NotifyNewOrder(order.ID,
		user.Username+" placed order #"+uintToString(order.ID), "/dashboard/orders")

	db.Preload("Items.Recipe").Preload("User").First(&order, order.ID)
	return &order, nil
}

// UpdateOrderStatus sets an order's status. Staff only, matching
// PATCH /api/v1/orders/:id.
func UpdateOrderStatus(db *gorm.DB, user *database.User, orderID uint, status string) (*database.Order, error) {
	if user == nil || !user.IsStaff {
		return nil, svcErr(403, "Not authorized")
	}
	status = strings.TrimSpace(status)
	if status == "" {
		return nil, svcErr(400, "status is required")
	}
	var order database.Order
	if err := db.First(&order, orderID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, svcErr(404, "Order not found")
		}
		return nil, svcErr(500, "Failed to update order")
	}
	if err := db.Model(&database.Order{}).Where("id = ?", order.ID).Update("status", status).Error; err != nil {
		return nil, svcErr(500, "Failed to update order")
	}
	db.Preload("Items.Recipe").Preload("User").First(&order, order.ID)
	return &order, nil
}

// AddCartItem adds quantity of a recipe to user's cart, incrementing an
// existing line item for the same recipe.
func AddCartItem(db *gorm.DB, user *database.User, recipeID uint, quantity int) (*database.CartItem, error) {
	if user == nil {
		return nil, svcErr(403, "Please sign in")
	}
	if recipeID == 0 {
		return nil, svcErr(400, "recipe_id is required")
	}
	var recipe database.Recipe
	if err := db.First(&recipe, recipeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, svcErr(404, "Recipe not found")
		}
		return nil, svcErr(500, "Could not add to cart")
	}
	if quantity < 1 {
		quantity = 1
	}
	if quantity > 1000 {
		return nil, svcErr(400, "quantity must be <= 1000")
	}

	var item database.CartItem
	err := db.Where("user_id = ? AND recipe_id = ?", user.ID, recipeID).First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		item = database.CartItem{UserID: user.ID, RecipeID: recipeID, Quantity: quantity}
		if err := db.Create(&item).Error; err != nil {
			return nil, svcErr(500, "Could not add to cart")
		}
	} else if err != nil {
		return nil, svcErr(500, "Could not add to cart")
	} else {
		item.Quantity += quantity
		if item.Quantity > 1000 {
			item.Quantity = 1000
		}
		if err := db.Save(&item).Error; err != nil {
			return nil, svcErr(500, "Could not add to cart")
		}
	}

	db.Preload("Recipe.Tags").Preload("Recipe.FavoritedBy").First(&item, item.ID)
	return &item, nil
}

// UpdateCartItem sets the quantity of a cart item owned by user.
func UpdateCartItem(db *gorm.DB, user *database.User, itemID uint, quantity int) (*database.CartItem, error) {
	if user == nil {
		return nil, svcErr(403, "Please sign in")
	}
	if quantity < 1 {
		return nil, svcErr(400, "quantity must be >= 1")
	}
	if quantity > 1000 {
		return nil, svcErr(400, "quantity must be <= 1000")
	}
	var item database.CartItem
	if err := db.Where("id = ? AND user_id = ?", itemID, user.ID).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, svcErr(404, "Cart item not found")
		}
		return nil, svcErr(500, "Could not update cart item")
	}
	item.Quantity = quantity
	if err := db.Save(&item).Error; err != nil {
		return nil, svcErr(500, "Could not update cart item")
	}
	db.Preload("Recipe.Tags").Preload("Recipe.FavoritedBy").First(&item, item.ID)
	return &item, nil
}

// RemoveCartItem removes one cart item owned by user.
func RemoveCartItem(db *gorm.DB, user *database.User, itemID uint) error {
	if user == nil {
		return svcErr(403, "Please sign in")
	}
	var item database.CartItem
	if err := db.Where("id = ? AND user_id = ?", itemID, user.ID).First(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return svcErr(404, "Cart item not found")
		}
		return svcErr(500, "Could not remove cart item")
	}
	if err := db.Delete(&item).Error; err != nil {
		return svcErr(500, "Could not remove cart item")
	}
	return nil
}

// UpdateSettings applies a partial settings update. Staff only.
func UpdateSettings(db *gorm.DB, user *database.User, input SettingUpdateInput) (*database.Setting, error) {
	if user == nil || !user.IsStaff {
		return nil, svcErr(403, "Not authorized")
	}
	var s database.Setting
	db.First(&s)
	applySettingUpdates(&s, input)
	if err := db.Save(&s).Error; err != nil {
		return nil, svcErr(500, "Could not update settings")
	}
	return &s, nil
}

type NotificationPreferencesInput struct {
	NotifyNewRecipes *bool `json:"notify_new_recipes"`
	NotifyNewOrders  *bool `json:"notify_new_orders"`
	NotifyWeb        *bool `json:"notify_web"`
	NotifyPush       *bool `json:"notify_push"`
}

// UpdateNotificationPreferences patches only the supplied switches and returns
// the fresh values.
func UpdateNotificationPreferences(db *gorm.DB, user *database.User, input NotificationPreferencesInput) (map[string]bool, error) {
	if user == nil {
		return nil, svcErr(403, "Please sign in")
	}
	updates := map[string]interface{}{}
	if input.NotifyNewRecipes != nil {
		updates["notify_new_recipes"] = *input.NotifyNewRecipes
	}
	if input.NotifyNewOrders != nil {
		updates["notify_new_orders"] = *input.NotifyNewOrders
	}
	if input.NotifyWeb != nil {
		updates["notify_web"] = *input.NotifyWeb
	}
	if input.NotifyPush != nil {
		updates["notify_push"] = *input.NotifyPush
	}
	if len(updates) > 0 {
		if err := db.Model(&database.User{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
			return nil, svcErr(500, "Could not update preferences")
		}
	}
	var fresh database.User
	if err := db.First(&fresh, user.ID).Error; err != nil {
		return nil, svcErr(500, "Could not update preferences")
	}
	return map[string]bool{
		"notify_new_recipes": fresh.NotifyNewRecipes,
		"notify_new_orders":  fresh.NotifyNewOrders,
		"notify_web":         fresh.NotifyWeb,
		"notify_push":        fresh.NotifyPush,
	}, nil
}

// RegisterDeviceToken upserts an FCM token for user, reassigning it if it was
// previously stored for another account on the same install.
func RegisterDeviceToken(db *gorm.DB, user *database.User, token string, platform string) error {
	if user == nil {
		return svcErr(403, "Please sign in")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return svcErr(422, "token is required")
	}
	if len(token) > 4096 {
		return svcErr(422, "token is too long")
	}
	if platform == "" {
		platform = "android"
	}
	if len(platform) > 20 {
		return svcErr(422, "platform is too long")
	}

	now := time.Now()
	var device database.DeviceToken
	err := db.Where("token = ?", token).First(&device).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		device = database.DeviceToken{
			UserID:     user.ID,
			Token:      token,
			Platform:   platform,
			LastSeenAt: now,
		}
		if err := db.Create(&device).Error; err != nil {
			return svcErr(500, "Could not register device")
		}
		return nil
	}
	if err != nil {
		return svcErr(500, "Could not register device")
	}
	// The token may have been issued to another account on the same install;
	// reassigning it is the intended behaviour.
	if err := db.Model(&device).Updates(map[string]interface{}{
		"user_id":      user.ID,
		"platform":     platform,
		"last_seen_at": now,
		"updated_at":   now,
	}).Error; err != nil {
		return svcErr(500, "Could not register device")
	}
	return nil
}

// UnregisterDeviceToken removes a token owned by user.
func UnregisterDeviceToken(db *gorm.DB, user *database.User, token string) error {
	if user == nil {
		return svcErr(403, "Please sign in")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return svcErr(422, "token is required")
	}
	if err := db.Where("token = ? AND user_id = ?", token, user.ID).Delete(&database.DeviceToken{}).Error; err != nil {
		return svcErr(500, "Could not remove device")
	}
	return nil
}

func uintToString(v uint) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
