package mcp

import (
	"context"
	"errors"
	"fmt"

	"github.com/martynvdijke/sandwitches-go/internal/api"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
)

const maxWriteID = 1<<31 - 1

var allowedOrderStatuses = []string{"PENDING", "PREPARING", "MADE", "SHIPPED", "COMPLETED", "CANCELLED"}

func writeToolDefinitions() []map[string]any {
	idSchema := map[string]any{"type": "integer", "minimum": 1, "maximum": maxWriteID, "description": "Record ID."}
	return []map[string]any{
		{
			"name":        "create_recipe",
			"description": "Create and publish a sandwich recipe. Requires staff scope; the caller becomes the uploader and subscribers are notified just like POST /api/v1/recipes. Returns the full recipe.",
			"inputSchema": inputSchema(map[string]any{
				"title":        map[string]any{"type": "string", "description": "Recipe title (required, unique)."},
				"description":  map[string]any{"type": "string", "description": "Short description."},
				"ingredients":  map[string]any{"type": "string", "description": "Ingredients text."},
				"instructions": map[string]any{"type": "string", "description": "Preparation instructions."},
				"servings":     map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "Servings (defaults to 1)."},
				"price":        map[string]any{"type": "number", "minimum": 0, "description": "Price, zero or greater."},
				"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 50, "description": "Tag names; missing tags are created."},
			}, "title"),
		},
		{
			"name":        "update_recipe",
			"description": "Partially update a recipe. Staff may update any recipe; other users may update only recipes they uploaded. Omitted fields stay unchanged; tags replace the tag list when supplied.",
			"inputSchema": inputSchema(map[string]any{
				"id":           idSchema,
				"title":        map[string]any{"type": "string", "description": "New title (must not be empty)."},
				"description":  map[string]any{"type": "string", "description": "New description."},
				"ingredients":  map[string]any{"type": "string", "description": "New ingredients text."},
				"instructions": map[string]any{"type": "string", "description": "New instructions."},
				"servings":     map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "New servings (>= 1)."},
				"price":        map[string]any{"type": "number", "minimum": 0, "description": "New price, zero or greater."},
				"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 50, "description": "Replacement tag names."},
			}, "id"),
		},
		{
			"name":        "delete_recipe",
			"description": "Delete a recipe. Staff may delete any recipe; other users may delete only recipes they uploaded.",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "rate_recipe",
			"description": "Create or replace the calling user's rating for a recipe (one per user and recipe). Requires a user-scoped token; never rates as another account.",
			"inputSchema": inputSchema(map[string]any{
				"recipe_id": map[string]any{"type": "integer", "minimum": 1, "maximum": maxWriteID, "description": "Recipe ID to rate."},
				"score":     map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": 10, "description": "Rating score, greater than 0 and at most 10."},
				"comment":   map[string]any{"type": "string", "description": "Optional review comment."},
			}, "recipe_id", "score"),
		},
		{
			"name":        "create_tag",
			"description": "Create a recipe tag. Requires staff scope.",
			"inputSchema": inputSchema(map[string]any{"name": map[string]any{"type": "string", "description": "Tag name (required, unique)."}}, "name"),
		},
		{
			"name":        "update_tag",
			"description": "Rename a recipe tag. Requires staff scope.",
			"inputSchema": inputSchema(map[string]any{
				"id":   idSchema,
				"name": map[string]any{"type": "string", "description": "New tag name (required, unique)."},
			}, "id", "name"),
		},
		{
			"name":        "delete_tag",
			"description": "Delete a recipe tag. Requires staff scope.",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "create_order",
			"description": "Place a single-quantity order for a recipe as the calling user. Requires a user-scoped token; the order belongs to that user and staff are notified just like POST /api/v1/orders. Tracking tokens are never returned.",
			"inputSchema": inputSchema(map[string]any{"recipe_id": map[string]any{"type": "integer", "minimum": 1, "maximum": maxWriteID, "description": "Recipe ID to order."}}, "recipe_id"),
		},
		{
			"name":        "update_order_status",
			"description": "Update an order's status. Requires staff scope.",
			"inputSchema": inputSchema(map[string]any{
				"id":     idSchema,
				"status": map[string]any{"type": "string", "enum": allowedOrderStatuses, "description": "New order status."},
			}, "id", "status"),
		},
		{
			"name":        "add_to_cart",
			"description": "Add a recipe to the calling user's cart, incrementing an existing line item. Requires a user-scoped token.",
			"inputSchema": inputSchema(map[string]any{
				"recipe_id": map[string]any{"type": "integer", "minimum": 1, "maximum": maxWriteID, "description": "Recipe ID to add."},
				"quantity":  map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "Quantity to add (default 1)."},
			}, "recipe_id"),
		},
		{
			"name":        "update_cart_item",
			"description": "Set the quantity of a cart item owned by the calling user. Requires a user-scoped token.",
			"inputSchema": inputSchema(map[string]any{
				"id":       idSchema,
				"quantity": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "New quantity."},
			}, "id", "quantity"),
		},
		{
			"name":        "remove_from_cart",
			"description": "Remove a cart item owned by the calling user. Requires a user-scoped token.",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "update_settings",
			"description": "Update safe, non-secret site settings (site_name, site_description, log_level). Requires staff scope; secret and integration settings cannot be changed through MCP.",
			"inputSchema": inputSchema(map[string]any{
				"site_name":        map[string]any{"type": "string", "description": "Site display name."},
				"site_description": map[string]any{"type": "string", "description": "Site description."},
				"log_level":        map[string]any{"type": "string", "description": "Log level (e.g. DEBUG, INFO, WARNING, ERROR)."},
			}),
		},
		{
			"name":        "register_device",
			"description": "Register or refresh a push notification device token for the calling user. Requires a user-scoped token. The token is never echoed back.",
			"inputSchema": inputSchema(map[string]any{
				"token":    map[string]any{"type": "string", "maxLength": 4096, "description": "Device push token."},
				"platform": map[string]any{"type": "string", "maxLength": 20, "description": "Device platform (default android)."},
			}, "token"),
		},
		{
			"name":        "unregister_device",
			"description": "Remove a push notification device token owned by the calling user. Requires a user-scoped token.",
			"inputSchema": inputSchema(map[string]any{
				"token": map[string]any{"type": "string", "maxLength": 4096, "description": "Device push token to remove."},
			}, "token"),
		},
		{
			"name":        "update_notification_preferences",
			"description": "Patch the calling user's notification switches; omitted switches stay unchanged. Requires a user-scoped token.",
			"inputSchema": inputSchema(map[string]any{
				"notify_new_recipes": map[string]any{"type": "boolean", "description": "Notify about new recipes."},
				"notify_new_orders":  map[string]any{"type": "boolean", "description": "Notify about new orders."},
				"notify_web":         map[string]any{"type": "boolean", "description": "Enable web notifications."},
				"notify_push":        map[string]any{"type": "boolean", "description": "Enable push notifications."},
			}),
		},
	}
}

func (h *Handler) requireUser(principal *middleware.MCPPrincipal) (*database.User, error) {
	if principal.UserID == 0 || principal.User == nil {
		return nil, fmt.Errorf("this tool requires a user-scoped token")
	}
	// Reload the current user state so a deactivated or changed account takes
	// effect even if the principal was constructed earlier.
	var user database.User
	if err := h.db.First(&user, principal.UserID).Error; err != nil || !user.IsActive {
		return nil, fmt.Errorf("user account is not active")
	}
	return &user, nil
}

func requireStaff(principal *middleware.MCPPrincipal) error {
	if !principal.IsStaff {
		return fmt.Errorf("staff scope required")
	}
	return nil
}

// staffActor returns the acting user for a staff-only or staff-capable write.
// A personal token uses its live owner; the deployment operator token has no
// account, so it acts as a synthetic staff principal with ID 0.
func (h *Handler) staffActor(principal *middleware.MCPPrincipal) (*database.User, error) {
	if err := requireStaff(principal); err != nil {
		return nil, err
	}
	if principal.UserID != 0 && principal.User != nil {
		return h.requireUser(principal)
	}
	if principal.Scope == "operator" {
		return &database.User{IsStaff: true, IsSuperuser: true}, nil
	}
	return nil, fmt.Errorf("this tool requires a user-scoped token")
}

// writeActor picks the live user for a personal token or the synthetic staff
// actor for the deployment operator token. Used by recipe writes that staff may
// perform without being the uploader.
func (h *Handler) writeActor(principal *middleware.MCPPrincipal) (*database.User, error) {
	if principal.UserID == 0 && principal.IsStaff && principal.Scope == "operator" {
		return h.staffActor(principal)
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	// Effective staff capability comes from the token's staff scope, not only
	// from the account flag. A token without staff scope may still own recipes
	// but must not exercise staff overrides.
	effective := *user
	effective.IsStaff = principal.IsStaff
	effective.IsSuperuser = user.IsSuperuser && principal.IsStaff
	return &effective, nil
}

func mutationError(err error) error {
	var se *api.ServiceError
	if errors.As(err, &se) {
		return errors.New(se.Message)
	}
	logQueryError("mutation", err)
	return errors.New("operation failed")
}

func validateID(id int) (uint, error) {
	if id < 1 {
		return 0, fmt.Errorf("id must be >= 1")
	}
	if id > maxWriteID {
		return 0, fmt.Errorf("id is too large")
	}
	return uint(id), nil
}

// --- Recipe writes ----------------------------------------------------------

func (h *Handler) toolCreateRecipe(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args api.RecipeCreateInput
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if len(args.Tags) > 50 {
		return nil, fmt.Errorf("tags must contain at most 50 items")
	}
	user, err := h.staffActor(principal)
	if err != nil {
		return nil, err
	}
	r, err := api.CreateRecipe(h.db, user, args, "")
	if err != nil {
		return nil, mutationError(err)
	}
	detail, err := h.recipeDetail(r)
	if err != nil {
		logQueryError("create_recipe", err)
		return nil, fmt.Errorf("failed to load created recipe")
	}
	return map[string]any{"recipe": detail}, nil
}

type updateRecipeArgs struct {
	ID           int       `json:"id"`
	Title        *string   `json:"title"`
	Description  *string   `json:"description"`
	Ingredients  *string   `json:"ingredients"`
	Instructions *string   `json:"instructions"`
	Servings     *int      `json:"servings"`
	Price        *float64  `json:"price"`
	Tags         *[]string `json:"tags"`
}

func (h *Handler) toolUpdateRecipe(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args updateRecipeArgs
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	id, err := validateID(args.ID)
	if err != nil {
		return nil, err
	}
	if args.Tags != nil && len(*args.Tags) > 50 {
		return nil, fmt.Errorf("tags must contain at most 50 items")
	}
	user, err := h.writeActor(principal)
	if err != nil {
		return nil, err
	}
	r, err := api.UpdateRecipe(h.db, user, id, api.RecipeUpdateInput{
		Title:        args.Title,
		Description:  args.Description,
		Ingredients:  args.Ingredients,
		Instructions: args.Instructions,
		Servings:     args.Servings,
		Price:        args.Price,
		Tags:         args.Tags,
	})
	if err != nil {
		return nil, mutationError(err)
	}
	detail, err := h.recipeDetail(r)
	if err != nil {
		logQueryError("update_recipe", err)
		return nil, fmt.Errorf("failed to load updated recipe")
	}
	return map[string]any{"recipe": detail}, nil
}

func (h *Handler) toolDeleteRecipe(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	id, err := validateID(args.ID)
	if err != nil {
		return nil, err
	}
	user, err := h.writeActor(principal)
	if err != nil {
		return nil, err
	}
	if err := api.DeleteRecipe(h.db, user, id); err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"deleted": true, "id": id}, nil
}

// --- Rating -----------------------------------------------------------------

type rateRecipeArgs struct {
	RecipeID int     `json:"recipe_id"`
	Score    float64 `json:"score"`
	Comment  string  `json:"comment"`
}

type ratingWriteJSON struct {
	ID        uint    `json:"id"`
	RecipeID  uint    `json:"recipe_id"`
	UserID    uint    `json:"user_id"`
	Score     float64 `json:"score"`
	Comment   string  `json:"comment"`
	Image     string  `json:"image"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

func (h *Handler) toolRateRecipe(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args rateRecipeArgs
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	recipeID, err := validateID(args.RecipeID)
	if err != nil {
		return nil, err
	}
	if args.Score <= 0 || args.Score > 10 {
		return nil, fmt.Errorf("score must be greater than 0 and at most 10")
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	rating, err := api.UpsertRating(h.db, user, recipeID, args.Score, args.Comment, "")
	if err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"rating": ratingWriteJSON{
		ID:        rating.ID,
		RecipeID:  rating.RecipeID,
		UserID:    rating.UserID,
		Score:     rating.Score,
		Comment:   rating.Comment,
		Image:     rating.Image,
		CreatedAt: formatTime(rating.CreatedAt),
		UpdatedAt: formatTime(rating.UpdatedAt),
	}}, nil
}

// --- Tags -------------------------------------------------------------------

func (h *Handler) toolCreateTag(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	user, err := h.staffActor(principal)
	if err != nil {
		return nil, err
	}
	tag, err := api.CreateTag(h.db, user, args.Name)
	if err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"tag": tagJSON{ID: tag.ID, Name: tag.Name, Slug: tag.Slug}}, nil
}

func (h *Handler) toolUpdateTag(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	id, err := validateID(args.ID)
	if err != nil {
		return nil, err
	}
	user, err := h.staffActor(principal)
	if err != nil {
		return nil, err
	}
	tag, err := api.UpdateTag(h.db, user, id, args.Name)
	if err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"tag": tagJSON{ID: tag.ID, Name: tag.Name, Slug: tag.Slug}}, nil
}

func (h *Handler) toolDeleteTag(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	id, err := validateID(args.ID)
	if err != nil {
		return nil, err
	}
	user, err := h.staffActor(principal)
	if err != nil {
		return nil, err
	}
	if err := api.DeleteTag(h.db, user, id); err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"deleted": true, "id": id}, nil
}

// --- Orders -----------------------------------------------------------------

func (h *Handler) toolCreateOrder(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		RecipeID int `json:"recipe_id"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	recipeID, err := validateID(args.RecipeID)
	if err != nil {
		return nil, err
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	order, err := api.CreateOrder(h.db, user, recipeID)
	if err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"order": orderJSONFrom(order)}, nil
}

func (h *Handler) toolUpdateOrderStatus(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		ID     int    `json:"id"`
		Status string `json:"status"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	id, err := validateID(args.ID)
	if err != nil {
		return nil, err
	}
	valid := false
	for _, status := range allowedOrderStatuses {
		if args.Status == status {
			valid = true
			break
		}
	}
	if !valid {
		return nil, fmt.Errorf("status must be one of: PENDING, PREPARING, MADE, SHIPPED, COMPLETED, CANCELLED")
	}
	user, err := h.staffActor(principal)
	if err != nil {
		return nil, err
	}
	order, err := api.UpdateOrderStatus(h.db, user, id, args.Status)
	if err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"order": orderJSONFrom(order)}, nil
}

// --- Cart -------------------------------------------------------------------

func (h *Handler) cartItemJSON(item *database.CartItem) (any, error) {
	summary, err := h.recipeSummary(&item.Recipe)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":         item.ID,
		"recipe":     summary,
		"quantity":   item.Quantity,
		"created_at": formatTime(item.CreatedAt),
		"updated_at": formatTime(item.UpdatedAt),
	}, nil
}

func (h *Handler) toolAddToCart(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		RecipeID int `json:"recipe_id"`
		Quantity int `json:"quantity"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	recipeID, err := validateID(args.RecipeID)
	if err != nil {
		return nil, err
	}
	if args.Quantity < 0 || args.Quantity > 1000 {
		return nil, fmt.Errorf("quantity must be between 1 and 1000")
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	item, err := api.AddCartItem(h.db, user, recipeID, args.Quantity)
	if err != nil {
		return nil, mutationError(err)
	}
	out, err := h.cartItemJSON(item)
	if err != nil {
		logQueryError("add_to_cart", err)
		return nil, fmt.Errorf("failed to load cart item")
	}
	return map[string]any{"cart_item": out}, nil
}

func (h *Handler) toolUpdateCartItem(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		ID       int `json:"id"`
		Quantity int `json:"quantity"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	id, err := validateID(args.ID)
	if err != nil {
		return nil, err
	}
	if args.Quantity < 1 || args.Quantity > 1000 {
		return nil, fmt.Errorf("quantity must be between 1 and 1000")
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	item, err := api.UpdateCartItem(h.db, user, id, args.Quantity)
	if err != nil {
		return nil, mutationError(err)
	}
	out, err := h.cartItemJSON(item)
	if err != nil {
		logQueryError("update_cart_item", err)
		return nil, fmt.Errorf("failed to load cart item")
	}
	return map[string]any{"cart_item": out}, nil
}

func (h *Handler) toolRemoveFromCart(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	id, err := validateID(args.ID)
	if err != nil {
		return nil, err
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	if err := api.RemoveCartItem(h.db, user, id); err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"removed": true, "id": id}, nil
}

// --- Settings and notifications --------------------------------------------

type updateSettingsArgs struct {
	SiteName        *string `json:"site_name"`
	SiteDescription *string `json:"site_description"`
	LogLevel        *string `json:"log_level"`
}

func (h *Handler) toolUpdateSettings(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args updateSettingsArgs
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.SiteName == nil && args.SiteDescription == nil && args.LogLevel == nil {
		return nil, fmt.Errorf("provide at least one of site_name, site_description or log_level")
	}
	user, err := h.staffActor(principal)
	if err != nil {
		return nil, err
	}
	s, err := api.UpdateSettings(h.db, user, api.SettingUpdateInput{
		SiteName:        args.SiteName,
		SiteDescription: args.SiteDescription,
		LogLevel:        args.LogLevel,
	})
	if err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"settings": map[string]any{
		"site_name":        s.SiteName,
		"site_description": s.SiteDescription,
		"log_level":        s.LogLevel,
	}}, nil
}

func (h *Handler) toolRegisterDevice(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		Token    string `json:"token"`
		Platform string `json:"platform"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	if err := api.RegisterDeviceToken(h.db, user, args.Token, args.Platform); err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"registered": true}, nil
}

func (h *Handler) toolUnregisterDevice(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct {
		Token string `json:"token"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	if err := api.UnregisterDeviceToken(h.db, user, args.Token); err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"removed": true}, nil
}

func (h *Handler) toolUpdateNotificationPreferences(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args api.NotificationPreferencesInput
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	user, err := h.requireUser(principal)
	if err != nil {
		return nil, err
	}
	prefs, err := api.UpdateNotificationPreferences(h.db, user, args)
	if err != nil {
		return nil, mutationError(err)
	}
	return map[string]any{"preferences": prefs}, nil
}
