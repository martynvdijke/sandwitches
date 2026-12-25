package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"time"

	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"gorm.io/gorm"
)

func inputSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func limitSchema() map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     1,
		"maximum":     mcpMaxListLimit,
		"description": fmt.Sprintf("Maximum number of items to return (default %d, max %d).", mcpDefaultListLimit, mcpMaxListLimit),
	}
}

func offsetSchema() map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     0,
		"description": "Number of matching items to skip (default 0).",
	}
}

func readToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "list_recipes",
			"description": "List sandwich recipes, newest first, with optional search on title/description/ingredients, tag filter, approval/highlight filters and pagination. Read-only.",
			"inputSchema": inputSchema(map[string]any{
				"search":         map[string]any{"type": "string", "description": "Case-insensitive text matched against title, description and ingredients."},
				"tag":            map[string]any{"type": "string", "description": "Only recipes carrying this tag (slug or name, case-insensitive)."},
				"is_approved":    map[string]any{"type": "boolean", "description": "Filter by approval state. Non-staff callers only see approved recipes."},
				"is_highlighted": map[string]any{"type": "boolean", "description": "Filter by whether the recipe is highlighted."},
				"limit":          limitSchema(),
				"offset":         offsetSchema(),
			}),
		},
		{
			"name":        "get_recipe",
			"description": "Get one recipe in full: description, ingredients, instructions, servings, price, images, tags, rating summary, favorite count and timestamps. Provide id or slug.",
			"inputSchema": inputSchema(map[string]any{
				"id":   map[string]any{"type": "integer", "minimum": 1, "description": "Recipe ID."},
				"slug": map[string]any{"type": "string", "description": "Recipe slug, case-insensitive (alternative to id)."},
			}),
		},
		{
			"name":        "list_tags",
			"description": "List recipe tags with their IDs, slugs and recipe counts, with optional name/slug search and pagination. Read-only.",
			"inputSchema": inputSchema(map[string]any{
				"search": map[string]any{"type": "string", "description": "Case-insensitive substring matched against tag name and slug."},
				"limit":  limitSchema(),
				"offset": offsetSchema(),
			}),
		},
		{
			"name":        "list_orders",
			"description": "List sandwich orders, newest first, with their line items, quantities, prices and the buyer's public username. The deployment token has operator scope and sees every order; never includes credentials or tracking tokens. Read-only.",
			"inputSchema": inputSchema(map[string]any{
				"status": map[string]any{"type": "string", "description": "Optional case-insensitive order status filter (e.g. PENDING, COMPLETED). Use \"all\" or omit for every status."},
				"limit":  limitSchema(),
				"offset": offsetSchema(),
			}),
		},
		{
			"name":        "recipe_of_the_day",
			"description": "Get the recipe of the day: a deterministic daily pick from the catalog based on the local calendar date, with full recipe details. Read-only.",
			"inputSchema": inputSchema(nil),
		},
		{
			"name":        "get_stats",
			"description": "Get read-only aggregate statistics: recipe totals (approved, highlighted), tag count, rating count and average, and order counts (pending, completed). Read-only.",
			"inputSchema": inputSchema(nil),
		},
	}
}

func toolDefinitions() []map[string]any {
	return append(readToolDefinitions(), writeToolDefinitions()...)
}

func toolExists(name string) bool {
	for _, t := range toolDefinitions() {
		if t["name"] == name {
			return true
		}
	}
	return false
}

// --- JSON views -------------------------------------------------------------

type tagJSON struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type recipeSummary struct {
	ID               uint      `json:"id"`
	Title            string    `json:"title"`
	Slug             string    `json:"slug"`
	Description      string    `json:"description"`
	Servings         int       `json:"servings"`
	Price            *float64  `json:"price"`
	Image            string    `json:"image"`
	ImageThumbnail   string    `json:"image_thumbnail"`
	ImageSmall       string    `json:"image_small"`
	ImageMedium      string    `json:"image_medium"`
	ImageLarge       string    `json:"image_large"`
	IsHighlighted    bool      `json:"is_highlighted"`
	IsApproved       bool      `json:"is_approved"`
	PrepTime         *int      `json:"prep_time"`
	CookTime         *int      `json:"cook_time"`
	Calories         *int      `json:"calories"`
	Tags             []tagJSON `json:"tags"`
	AverageRating    float64   `json:"average_rating"`
	RatingCount      int64     `json:"rating_count"`
	DailyOrdersCount int       `json:"daily_orders_count"`
	CreatedAt        string    `json:"created_at"`
	UpdatedAt        string    `json:"updated_at"`
}

type recipeDetail struct {
	ID               uint      `json:"id"`
	Title            string    `json:"title"`
	Slug             string    `json:"slug"`
	Description      string    `json:"description"`
	Ingredients      string    `json:"ingredients"`
	Instructions     string    `json:"instructions"`
	Servings         int       `json:"servings"`
	Price            *float64  `json:"price"`
	Image            string    `json:"image"`
	ImageThumbnail   string    `json:"image_thumbnail"`
	ImageSmall       string    `json:"image_small"`
	ImageMedium      string    `json:"image_medium"`
	ImageLarge       string    `json:"image_large"`
	IsHighlighted    bool      `json:"is_highlighted"`
	IsApproved       bool      `json:"is_approved"`
	UploadedByID     *uint     `json:"uploaded_by_id"`
	PrepTime         *int      `json:"prep_time"`
	CookTime         *int      `json:"cook_time"`
	Calories         *int      `json:"calories"`
	Tags             []tagJSON `json:"tags"`
	AverageRating    float64   `json:"average_rating"`
	RatingCount      int64     `json:"rating_count"`
	FavoriteCount    int64     `json:"favorite_count"`
	DailyOrdersCount int       `json:"daily_orders_count"`
	CreatedAt        string    `json:"created_at"`
	UpdatedAt        string    `json:"updated_at"`
}

type orderItemJSON struct {
	RecipeID    uint    `json:"recipe_id"`
	RecipeTitle string  `json:"recipe_title"`
	Quantity    int     `json:"quantity"`
	Price       float64 `json:"price"`
}

type orderJSON struct {
	ID            uint            `json:"id"`
	UserID        uint            `json:"user_id"`
	Username      string          `json:"username,omitempty"`
	Status        string          `json:"status"`
	Completed     bool            `json:"completed"`
	TotalPrice    float64         `json:"total_price"`
	ItemCount     int             `json:"item_count"`
	TotalQuantity int             `json:"total_quantity"`
	Items         []orderItemJSON `json:"items"`
	CreatedAt     string          `json:"created_at"`
	UpdatedAt     string          `json:"updated_at"`
}

type tagWithCount struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	RecipeCount int64  `json:"recipe_count"`
}

func orderJSONFrom(o *database.Order) orderJSON {
	lineItems := make([]orderItemJSON, 0, len(o.Items))
	totalQuantity := 0
	for _, it := range o.Items {
		lineItems = append(lineItems, orderItemJSON{
			RecipeID:    it.RecipeID,
			RecipeTitle: it.Recipe.Title,
			Quantity:    it.Quantity,
			Price:       it.Price,
		})
		totalQuantity += it.Quantity
	}
	return orderJSON{
		ID:            o.ID,
		UserID:        o.UserID,
		Username:      o.User.Username,
		Status:        o.Status,
		Completed:     o.Completed,
		TotalPrice:    o.TotalPrice,
		ItemCount:     len(lineItems),
		TotalQuantity: totalQuantity,
		Items:         lineItems,
		CreatedAt:     formatTime(o.CreatedAt),
		UpdatedAt:     formatTime(o.UpdatedAt),
	}
}

func tagsToJSON(tags []database.Tag) []tagJSON {
	out := make([]tagJSON, 0, len(tags))
	for _, t := range tags {
		out = append(out, tagJSON{ID: t.ID, Name: t.Name, Slug: t.Slug})
	}
	return out
}

func (h *Handler) recipeRating(recipeID uint) (average float64, count int64, err error) {
	var row struct {
		Count int64   `gorm:"column:count"`
		Avg   float64 `gorm:"column:avg"`
	}
	if err := h.db.Model(&database.Rating{}).
		Select("COUNT(*) AS count, COALESCE(AVG(score), 0) AS avg").
		Where("recipe_id = ?", recipeID).
		Scan(&row).Error; err != nil {
		return 0, 0, err
	}
	return math.Round(row.Avg*10) / 10, row.Count, nil
}

func (h *Handler) recipeSummary(r *database.Recipe) (recipeSummary, error) {
	avg, count, err := h.recipeRating(r.ID)
	if err != nil {
		return recipeSummary{}, err
	}
	return recipeSummary{
		ID:               r.ID,
		Title:            r.Title,
		Slug:             r.Slug,
		Description:      r.Description,
		Servings:         r.Servings,
		Price:            r.Price,
		Image:            r.Image,
		ImageThumbnail:   r.ImageThumbnail,
		ImageSmall:       r.ImageSmall,
		ImageMedium:      r.ImageMedium,
		ImageLarge:       r.ImageLarge,
		IsHighlighted:    r.IsHighlighted,
		IsApproved:       r.IsApproved,
		PrepTime:         r.PrepTime,
		CookTime:         r.CookTime,
		Calories:         r.Calories,
		Tags:             tagsToJSON(r.Tags),
		AverageRating:    avg,
		RatingCount:      count,
		DailyOrdersCount: r.DailyOrdersCount,
		CreatedAt:        formatTime(r.CreatedAt),
		UpdatedAt:        formatTime(r.UpdatedAt),
	}, nil
}

func (h *Handler) recipeDetail(r *database.Recipe) (recipeDetail, error) {
	avg, count, err := h.recipeRating(r.ID)
	if err != nil {
		return recipeDetail{}, err
	}
	var favorites int64
	if err := h.db.Table("user_favorites").Where("recipe_id = ?", r.ID).Count(&favorites).Error; err != nil {
		return recipeDetail{}, err
	}
	return recipeDetail{
		ID:               r.ID,
		Title:            r.Title,
		Slug:             r.Slug,
		Description:      r.Description,
		Ingredients:      r.Ingredients,
		Instructions:     r.Instructions,
		Servings:         r.Servings,
		Price:            r.Price,
		Image:            r.Image,
		ImageThumbnail:   r.ImageThumbnail,
		ImageSmall:       r.ImageSmall,
		ImageMedium:      r.ImageMedium,
		ImageLarge:       r.ImageLarge,
		IsHighlighted:    r.IsHighlighted,
		IsApproved:       r.IsApproved,
		UploadedByID:     r.UploadedByID,
		PrepTime:         r.PrepTime,
		CookTime:         r.CookTime,
		Calories:         r.Calories,
		Tags:             tagsToJSON(r.Tags),
		AverageRating:    avg,
		RatingCount:      count,
		FavoriteCount:    favorites,
		DailyOrdersCount: r.DailyOrdersCount,
		CreatedAt:        formatTime(r.CreatedAt),
		UpdatedAt:        formatTime(r.UpdatedAt),
	}, nil
}

// escapeLike escapes SQLite LIKE wildcards so user search text is matched
// literally. Pair with ESCAPE '\' in the query.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// --- Tools ------------------------------------------------------------------

type listRecipesArgs struct {
	Search        string `json:"search"`
	Tag           string `json:"tag"`
	IsApproved    *bool  `json:"is_approved"`
	IsHighlighted *bool  `json:"is_highlighted"`
	Limit         int    `json:"limit"`
	Offset        int    `json:"offset"`
}

func (h *Handler) toolListRecipes(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args listRecipesArgs
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := validatePaging(args.Limit, args.Offset); err != nil {
		return nil, err
	}
	limit := clampLimit(args.Limit)

	q := h.db.Model(&database.Recipe{})
	if search := strings.TrimSpace(args.Search); search != "" {
		like := "%" + escapeLike(strings.ToLower(search)) + "%"
		q = q.Where("LOWER(title) LIKE ? ESCAPE '\\' OR LOWER(description) LIKE ? ESCAPE '\\' OR LOWER(ingredients) LIKE ? ESCAPE '\\'", like, like, like)
	}
	if tag := strings.ToLower(strings.TrimSpace(args.Tag)); tag != "" {
		q = q.Where("id IN (SELECT rt.recipe_id FROM recipe_tags rt JOIN tags t ON t.id = rt.tag_id WHERE LOWER(t.slug) = ? OR LOWER(t.name) = ?)", tag, tag)
	}
	if args.IsApproved != nil {
		if !principal.IsStaff && !*args.IsApproved {
			return nil, fmt.Errorf("is_approved=false requires staff scope")
		}
		q = q.Where("is_approved = ?", *args.IsApproved)
	} else if !principal.IsStaff {
		q = q.Where("is_approved = ?", true)
	}
	if args.IsHighlighted != nil {
		q = q.Where("is_highlighted = ?", *args.IsHighlighted)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		logQueryError("list_recipes", err)
		return nil, fmt.Errorf("failed to query recipes")
	}
	var recipes []database.Recipe
	if err := q.Preload("Tags").Order("created_at DESC, id DESC").Limit(limit).Offset(args.Offset).Find(&recipes).Error; err != nil {
		logQueryError("list_recipes", err)
		return nil, fmt.Errorf("failed to query recipes")
	}

	items := make([]recipeSummary, 0, len(recipes))
	for i := range recipes {
		item, err := h.recipeSummary(&recipes[i])
		if err != nil {
			logQueryError("list_recipes", err)
			return nil, fmt.Errorf("failed to query recipes")
		}
		items = append(items, item)
	}
	return map[string]any{
		"recipes": items,
		"count":   len(items),
		"total":   total,
		"limit":   limit,
		"offset":  args.Offset,
	}, nil
}

type getRecipeArgs struct {
	ID   int    `json:"id"`
	Slug string `json:"slug"`
}

func (h *Handler) toolGetRecipe(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args getRecipeArgs
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.ID < 0 {
		return nil, fmt.Errorf("id must be >= 1")
	}
	slug := strings.TrimSpace(args.Slug)
	if args.ID == 0 && slug == "" {
		return nil, fmt.Errorf("provide either id or slug")
	}

	q := h.db.Preload("Tags")
	if args.ID > 0 {
		q = q.Where("id = ?", args.ID)
	} else {
		q = q.Where("LOWER(slug) = ?", strings.ToLower(slug))
	}
	var recipe database.Recipe
	if err := q.First(&recipe).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("recipe not found")
		}
		logQueryError("get_recipe", err)
		return nil, fmt.Errorf("failed to query recipe")
	}
	if !principal.IsStaff && !recipe.IsApproved {
		return nil, fmt.Errorf("recipe not found")
	}
	detail, err := h.recipeDetail(&recipe)
	if err != nil {
		logQueryError("get_recipe", err)
		return nil, fmt.Errorf("failed to query recipe")
	}
	return map[string]any{"recipe": detail}, nil
}

type listTagsArgs struct {
	Search string `json:"search"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

func (h *Handler) tagRecipeCount(tagID uint, principal *middleware.MCPPrincipal) (int64, error) {
	q := h.db.Table("recipe_tags").
		Joins("JOIN recipes ON recipes.id = recipe_tags.recipe_id").
		Where("recipe_tags.tag_id = ?", tagID)
	if !principal.IsStaff {
		q = q.Where("recipes.is_approved = ?", true)
	}
	var count int64
	err := q.Count(&count).Error
	return count, err
}

func (h *Handler) toolListTags(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args listTagsArgs
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := validatePaging(args.Limit, args.Offset); err != nil {
		return nil, err
	}
	limit := clampLimit(args.Limit)

	q := h.db.Model(&database.Tag{})
	if search := strings.TrimSpace(args.Search); search != "" {
		like := "%" + escapeLike(strings.ToLower(search)) + "%"
		q = q.Where("LOWER(name) LIKE ? ESCAPE '\\' OR LOWER(slug) LIKE ? ESCAPE '\\'", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		logQueryError("list_tags", err)
		return nil, fmt.Errorf("failed to query tags")
	}
	var tags []database.Tag
	if err := q.Order("name ASC, id ASC").Limit(limit).Offset(args.Offset).Find(&tags).Error; err != nil {
		logQueryError("list_tags", err)
		return nil, fmt.Errorf("failed to query tags")
	}
	items := make([]tagWithCount, 0, len(tags))
	for _, t := range tags {
		count, err := h.tagRecipeCount(t.ID, principal)
		if err != nil {
			logQueryError("list_tags", err)
			return nil, fmt.Errorf("failed to query tags")
		}
		items = append(items, tagWithCount{ID: t.ID, Name: t.Name, Slug: t.Slug, RecipeCount: count})
	}
	return map[string]any{
		"tags":   items,
		"count":  len(items),
		"total":  total,
		"limit":  limit,
		"offset": args.Offset,
	}, nil
}

type listOrdersArgs struct {
	Status string `json:"status"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

func (h *Handler) toolListOrders(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args listOrdersArgs
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := validatePaging(args.Limit, args.Offset); err != nil {
		return nil, err
	}
	limit := clampLimit(args.Limit)
	if !principal.IsStaff && principal.UserID == 0 {
		return nil, fmt.Errorf("not authorized")
	}

	q := h.db.Model(&database.Order{})
	if !principal.IsStaff {
		q = q.Where("user_id = ?", principal.UserID)
	}
	if status := strings.TrimSpace(args.Status); status != "" && !strings.EqualFold(status, "all") {
		q = q.Where("LOWER(status) = ?", strings.ToLower(status))
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		logQueryError("list_orders", err)
		return nil, fmt.Errorf("failed to query orders")
	}
	var orders []database.Order
	if err := q.Preload("User").Preload("Items.Recipe").
		Order("created_at DESC, id DESC").
		Limit(limit).Offset(args.Offset).Find(&orders).Error; err != nil {
		logQueryError("list_orders", err)
		return nil, fmt.Errorf("failed to query orders")
	}
	items := make([]orderJSON, 0, len(orders))
	for i := range orders {
		items = append(items, orderJSONFrom(&orders[i]))
	}
	return map[string]any{
		"orders": items,
		"count":  len(items),
		"total":  total,
		"limit":  limit,
		"offset": args.Offset,
	}, nil
}

func (h *Handler) toolRecipeOfTheDay(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct{}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	now := time.Now()
	q := h.db.Preload("Tags")
	if !principal.IsStaff {
		q = q.Where("is_approved = ?", true)
	}
	var recipes []database.Recipe
	if err := q.Find(&recipes).Error; err != nil {
		logQueryError("recipe_of_the_day", err)
		return nil, fmt.Errorf("failed to query recipes")
	}
	if len(recipes) == 0 {
		return map[string]any{
			"date":   now.Format("2006-01-02"),
			"recipe": nil,
		}, nil
	}
	// Deterministic per local calendar day, matching GET /api/v1/recipe-of-the-day.
	seed := int64(now.Year())*1000 + int64(now.YearDay())
	rng := rand.New(rand.NewSource(seed))
	pick := recipes[rng.Intn(len(recipes))]
	detail, err := h.recipeDetail(&pick)
	if err != nil {
		logQueryError("recipe_of_the_day", err)
		return nil, fmt.Errorf("failed to query recipe")
	}
	return map[string]any{
		"date":   now.Format("2006-01-02"),
		"recipe": detail,
	}, nil
}

func (h *Handler) toolGetStats(ctx context.Context, principal *middleware.MCPPrincipal, rawArgs []byte) (any, error) {
	var args struct{}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if !principal.IsStaff && principal.UserID == 0 {
		return nil, fmt.Errorf("not authorized")
	}

	recipeScope := func() *gorm.DB {
		q := h.db.Model(&database.Recipe{})
		if !principal.IsStaff {
			q = q.Where("is_approved = ?", true)
		}
		return q
	}

	var totalRecipes, approvedRecipes, highlightedRecipes int64
	if err := recipeScope().Count(&totalRecipes).Error; err != nil {
		logQueryError("get_stats", err)
		return nil, fmt.Errorf("failed to query statistics")
	}
	if err := recipeScope().Where("is_approved = ?", true).Count(&approvedRecipes).Error; err != nil {
		logQueryError("get_stats", err)
		return nil, fmt.Errorf("failed to query statistics")
	}
	if err := recipeScope().Where("is_highlighted = ?", true).Count(&highlightedRecipes).Error; err != nil {
		logQueryError("get_stats", err)
		return nil, fmt.Errorf("failed to query statistics")
	}

	var totalTags int64
	if err := h.db.Model(&database.Tag{}).Count(&totalTags).Error; err != nil {
		logQueryError("get_stats", err)
		return nil, fmt.Errorf("failed to query statistics")
	}

	ratingQuery := func() *gorm.DB {
		q := h.db.Model(&database.Rating{})
		if !principal.IsStaff {
			q = q.Joins("JOIN recipes ON recipes.id = ratings.recipe_id").Where("recipes.is_approved = ?", true)
		}
		return q
	}
	var ratingRow struct {
		Count int64   `gorm:"column:count"`
		Avg   float64 `gorm:"column:avg"`
	}
	if err := ratingQuery().Select("COUNT(*) AS count, COALESCE(AVG(ratings.score), 0) AS avg").Scan(&ratingRow).Error; err != nil {
		logQueryError("get_stats", err)
		return nil, fmt.Errorf("failed to query statistics")
	}

	orderQuery := func() *gorm.DB {
		q := h.db.Model(&database.Order{})
		if !principal.IsStaff {
			q = q.Where("user_id = ?", principal.UserID)
		}
		return q
	}
	var totalOrders, pendingOrders, completedOrders int64
	if err := orderQuery().Count(&totalOrders).Error; err != nil {
		logQueryError("get_stats", err)
		return nil, fmt.Errorf("failed to query statistics")
	}
	if err := orderQuery().Where("LOWER(status) = ?", "pending").Count(&pendingOrders).Error; err != nil {
		logQueryError("get_stats", err)
		return nil, fmt.Errorf("failed to query statistics")
	}
	if err := orderQuery().Where("completed = ?", true).Count(&completedOrders).Error; err != nil {
		logQueryError("get_stats", err)
		return nil, fmt.Errorf("failed to query statistics")
	}

	return map[string]any{
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"recipes": map[string]any{
			"total":       totalRecipes,
			"approved":    approvedRecipes,
			"highlighted": highlightedRecipes,
		},
		"tags": map[string]any{
			"total": totalTags,
		},
		"ratings": map[string]any{
			"total":   ratingRow.Count,
			"average": math.Round(ratingRow.Avg*10) / 10,
		},
		"orders": map[string]any{
			"total":     totalOrders,
			"pending":   pendingOrders,
			"completed": completedOrders,
		},
	}, nil
}
