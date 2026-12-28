package api

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/audit"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"github.com/martynvdijke/sandwitches-go/internal/utils"
	"gorm.io/gorm"
)

var mediaRoot string

func SetMediaRoot(root string) { mediaRoot = root }

// demoAuth is the shared public login advertised to API clients. main sets it
// from config; the zero value means disabled.
var demoAuth struct {
	enabled  bool
	username string
	password string
}

// SetDemoCredentials publishes the shared demo login to GET /api/v1/auth/config.
func SetDemoCredentials(enabled bool, username, password string) {
	demoAuth.enabled = enabled
	demoAuth.username = username
	demoAuth.password = password
}

// authConfig is a public capability probe used by the mobile app and other
// clients to decide whether to offer the shared demo sign-in.
func authConfig(c *gin.Context) {
	demo := gin.H{"enabled": demoAuth.enabled}
	if demoAuth.enabled {
		demo["username"] = demoAuth.username
		demo["password"] = demoAuth.password
	}
	c.JSON(http.StatusOK, gin.H{"demo": demo})
}

func RegisterRoutes(r *gin.RouterGroup) {
	r.GET("/openapi.json", openapiJSON)
	r.GET("/docs", swaggerUI)
	r.GET("/redoc", redocUI)

	api := r.Group("/v1")
	{
		api.GET("/ping", ping)
		api.GET("/auth/config", authConfig)
		api.GET("/settings", getSettings)
		api.POST("/settings", middleware.AuthRequired(), updateSettings)

		api.GET("/me", middleware.AuthRequired(), me)
		api.DELETE("/me", middleware.AuthRequired(), deleteMe)
		api.GET("/me/export", middleware.AuthRequired(), exportMe)

		api.GET("/users", users)

		api.GET("/recipes", getRecipes)
		api.POST("/recipes", middleware.AuthRequired(), createRecipe)
		api.GET("/recipes/:id", getRecipe)
		api.PATCH("/recipes/:id", middleware.AuthRequired(), updateRecipe)
		api.DELETE("/recipes/:id", middleware.AuthRequired(), deleteRecipe)
		api.GET("/recipes/:id/scale-ingredients", scaleIngredients)
		api.GET("/recipes/:id/rating", getRecipeRating)
		api.GET("/recipes/:id/ratings", getRecipeRatings)
		api.POST("/recipes/:id/ratings", middleware.AuthRequired(), createRating)

		api.GET("/recipe-of-the-day", recipeOfTheDay)

		api.GET("/tags", getTags)
		api.POST("/tags", middleware.AuthRequired(), createTag)
		api.GET("/tags/:id", getTag)
		api.PATCH("/tags/:id", middleware.AuthRequired(), updateTag)
		api.DELETE("/tags/:id", middleware.AuthRequired(), deleteTag)

		api.GET("/orders/track/:token", trackOrder)
		api.GET("/orders", middleware.AuthRequired(), getOrders)
		api.POST("/orders", middleware.AuthRequired(), createOrder)
		api.GET("/orders/:id", middleware.AuthRequired(), getOrder)
		api.PATCH("/orders/:id", middleware.AuthRequired(), updateOrderStatus)

		api.GET("/cart", middleware.AuthRequired(), getCart)
		api.POST("/cart", middleware.AuthRequired(), addToCartAPI)
		api.PATCH("/cart/:id", middleware.AuthRequired(), updateCartAPI)
		api.DELETE("/cart/:id", middleware.AuthRequired(), deleteCartAPI)

		api.GET("/notifications/stream", middleware.AuthRequired(), notificationsStream)
		api.POST("/notifications/devices", middleware.AuthRequired(), registerDeviceToken)
		api.DELETE("/notifications/devices", middleware.AuthRequired(), unregisterDeviceToken)
		api.GET("/notifications/preferences", middleware.AuthRequired(), getNotificationPreferences)
		api.PUT("/notifications/preferences", middleware.AuthRequired(), updateNotificationPreferences)
	}
}

func ping(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok", "message": "pong"})
}

func getSettings(c *gin.Context) {
	var s database.Setting
	database.DB.First(&s)
	c.JSON(http.StatusOK, settingToDTO(&s))
}

func updateSettings(c *gin.Context) {
	user := middleware.GetUser(c)
	var input SettingUpdateInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	changed := []string{}
	if input.SiteName != nil {
		changed = append(changed, "site_name")
	}
	if input.SiteDescription != nil {
		changed = append(changed, "site_description")
	}
	if input.Email != nil {
		changed = append(changed, "email")
	}
	if input.AIConnectionPoint != nil {
		changed = append(changed, "ai_connection_point")
	}
	if input.AIModel != nil {
		changed = append(changed, "ai_model")
	}
	if input.AIAPIKey != nil && *input.AIAPIKey != "" && *input.AIAPIKey != secretMask {
		changed = append(changed, "ai_api_key")
	}
	if input.LogLevel != nil {
		changed = append(changed, "log_level")
	}
	if input.GotifyURL != nil {
		changed = append(changed, "gotify_url")
	}
	if input.GotifyToken != nil && *input.GotifyToken != "" && *input.GotifyToken != secretMask {
		changed = append(changed, "gotify_token")
	}
	if input.OTelEndpoint != nil {
		changed = append(changed, "otel_endpoint")
	}
	if input.OTelEnabled != nil {
		changed = append(changed, "otel_enabled")
	}
	s, err := UpdateSettings(database.DB, user, input)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	audit.Log(c, "settings.update", "settings", "1", "updated instance settings via API",
		map[string]any{"changed_fields": changed, "log_level": s.LogLevel, "otel_enabled": s.OTelEnabled})
	c.JSON(http.StatusOK, settingToDTO(s))
}

func me(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	c.JSON(http.StatusOK, userToDTO(user))
}

func users(c *gin.Context) {
	query := database.DB.Model(&database.User{})
	var total int64
	query.Count(&total)

	paginated := wantsPagination(c)
	pg, ok := parsePagination(c)
	if !ok {
		return
	}

	var users []database.User
	query.Limit(pg.limit).Offset(pg.offset).Find(&users)

	items := usersToPublicDTOs(users)
	if paginated {
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
		return
	}
	c.JSON(http.StatusOK, items)
}

type RecipeCreateInput struct {
	Title        string   `json:"title" binding:"required"`
	Description  string   `json:"description"`
	Ingredients  string   `json:"ingredients"`
	Instructions string   `json:"instructions"`
	Servings     int      `json:"servings"`
	Price        *float64 `json:"price"`
	Tags         []string `json:"tags"`
}

type RecipeUpdateInput struct {
	Title        *string   `json:"title"`
	Description  *string   `json:"description"`
	Ingredients  *string   `json:"ingredients"`
	Instructions *string   `json:"instructions"`
	Servings     *int      `json:"servings"`
	Price        *float64  `json:"price"`
	Tags         *[]string `json:"tags"`
}

func recipeToJSON(r *database.Recipe) gin.H {
	tags := make([]gin.H, len(r.Tags))
	for i, t := range r.Tags {
		tags[i] = gin.H{"id": t.ID, "name": t.Name, "slug": t.Slug}
	}
	favoriteIDs := make([]uint, len(r.FavoritedBy))
	for i, u := range r.FavoritedBy {
		favoriteIDs[i] = u.ID
	}
	var avgRating float64
	database.DB.Model(&database.Rating{}).Where("recipe_id = ?", r.ID).Select("COALESCE(AVG(score), 0)").Scan(&avgRating)

	return gin.H{
		"id":                 r.ID,
		"title":              r.Title,
		"slug":               r.Slug,
		"description":        r.Description,
		"ingredients":        r.Ingredients,
		"instructions":       r.Instructions,
		"servings":           r.Servings,
		"price":              r.Price,
		"image":              r.Image,
		"image_thumbnail":    r.ImageThumbnail,
		"image_small":        r.ImageSmall,
		"image_medium":       r.ImageMedium,
		"image_large":        r.ImageLarge,
		"is_highlighted":     r.IsHighlighted,
		"is_approved":        r.IsApproved,
		"prep_time":          r.PrepTime,
		"cook_time":          r.CookTime,
		"calories":           r.Calories,
		"uploaded_by":        r.UploadedByID,
		"tags":               tags,
		"favorited_by":       favoriteIDs,
		"average_rating":     math.Round(avgRating*10) / 10,
		"daily_orders_count": r.DailyOrdersCount,
		"created_at":         r.CreatedAt,
		"updated_at":         r.UpdatedAt,
	}
}

func getRecipes(c *gin.Context) {
	query := database.DB.Model(&database.Recipe{})

	// Filters (AND semantics).
	if s := c.Query("search"); s != "" {
		like := "%" + s + "%"
		query = query.Where("LOWER(title) LIKE ? OR LOWER(description) LIKE ? OR LOWER(ingredients) LIKE ?",
			strings.ToLower(like), strings.ToLower(like), strings.ToLower(like))
	}
	if tagSlug := c.Query("tag"); tagSlug != "" {
		query = query.Joins("JOIN recipe_tags rt ON rt.recipe_id = recipes.id").
			Joins("JOIN tags t ON t.id = rt.tag_id").
			Where("t.slug = ?", tagSlug)
	}
	if v := c.Query("is_approved"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			apiError(c, http.StatusUnprocessableEntity, "is_approved must be true or false")
			return
		}
		query = query.Where("is_approved = ?", b)
	}
	if v := c.Query("uploaded_by"); v != "" {
		uid, err := strconv.Atoi(v)
		if err != nil {
			apiError(c, http.StatusUnprocessableEntity, "uploaded_by must be an integer")
			return
		}
		query = query.Where("uploaded_by_id = ?", uid)
	}

	var total int64
	query.Count(&total)

	paginated := wantsPagination(c)
	pg, ok := parsePagination(c)
	if !ok {
		return
	}

	var recipes []database.Recipe
	query.Preload("Tags").Preload("FavoritedBy").Limit(pg.limit).Offset(pg.offset).Find(&recipes)

	result := make([]gin.H, len(recipes))
	for i, r := range recipes {
		result[i] = recipeToJSON(&r)
	}

	if paginated {
		serveWithETag(c, gin.H{"items": result, "total": total})
		return
	}
	serveWithETag(c, result)
}

func createRecipe(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Not authorized")
		return
	}
	if !user.IsStaff && !user.IsSuperuser {
		apiError(c, http.StatusForbidden, "Only admins can create recipes")
		return
	}

	var input RecipeCreateInput
	var imagePath string
	isMultipart := strings.HasPrefix(c.Request.Header.Get("Content-Type"), "multipart/form-data") || strings.HasPrefix(c.ContentType(), "multipart/form-data")
	if isMultipart {
		var err error
		input, imagePath, err = parseRecipeMultipart(c)
		if err != nil {
			apiError(c, http.StatusBadRequest, err.Error())
			return
		}
	} else if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}

	r, err := CreateRecipe(database.DB, user, input, imagePath)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	audit.Log(c, "recipe.create", "recipe", strconv.FormatUint(uint64(r.ID), 10),
		user.Username+" created recipe "+r.Title,
		map[string]any{"recipe_id": r.ID, "title": r.Title, "tags": input.Tags, "source": "api"})
	c.JSON(http.StatusCreated, recipeToJSON(r))
}

// parseRecipeMultipart reads the admin recipe form. The image is saved before
// the recipe row is created so a bad upload cannot leave a half-created recipe.
func parseRecipeMultipart(c *gin.Context) (RecipeCreateInput, string, error) {
	var input RecipeCreateInput
	input.Title = strings.TrimSpace(c.PostForm("title"))
	input.Description = c.PostForm("description")
	input.Ingredients = c.PostForm("ingredients")
	input.Instructions = c.PostForm("instructions")

	if v := strings.TrimSpace(c.PostForm("servings")); v != "" {
		servings, err := strconv.Atoi(v)
		if err != nil {
			return input, "", fmt.Errorf("servings must be an integer")
		}
		input.Servings = servings
	}
	if v := strings.TrimSpace(c.PostForm("price")); v != "" {
		price, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return input, "", fmt.Errorf("price must be a number")
		}
		if price < 0 {
			return input, "", fmt.Errorf("price must be zero or greater")
		}
		input.Price = &price
	}

	tagValues := c.PostFormArray("tags")
	if raw := c.PostForm("tags_string"); raw != "" {
		tagValues = append(tagValues, raw)
	}
	input.Tags = splitTagNames(tagValues)

	imagePath := ""
	file, err := c.FormFile("image")
	if err != nil {
		if err != http.ErrMissingFile {
			return input, "", fmt.Errorf("could not read image: %w", err)
		}
	} else if file != nil {
		dir := filepath.Join(mediaRoot, "recipes")
		if mediaRoot == "" {
			dir = filepath.Join("media", "recipes")
		}
		saved, err := utils.SaveUploadedFile(file, dir, "recipes")
		if err != nil {
			return input, "", fmt.Errorf("could not save image: %w", err)
		}
		imagePath = saved
	}

	return input, imagePath, nil
}

func splitTagNames(values []string) []string {
	seen := make(map[string]bool)
	var tags []string
	for _, value := range values {
		for _, name := range strings.Split(value, ",") {
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			tags = append(tags, name)
		}
	}
	return tags
}

func attachRecipeTags(db *gorm.DB, recipeID uint, tagNames []string) {
	for _, tagName := range tagNames {
		tagName = strings.TrimSpace(tagName)
		if tagName == "" {
			continue
		}
		var tag database.Tag
		db.Where("name = ?", tagName).FirstOrCreate(&tag, database.Tag{Name: tagName})
		db.Exec("INSERT INTO recipe_tags (recipe_id, tag_id) VALUES (?, ?)", recipeID, tag.ID)
	}
}

func getRecipe(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var r database.Recipe
	if err := database.DB.Preload("Tags").Preload("FavoritedBy").First(&r, id).Error; err != nil {
		apiError(c, http.StatusNotFound, "Recipe not found")
		return
	}
	c.JSON(http.StatusOK, recipeToJSON(&r))
}

func updateRecipe(c *gin.Context) {
	user := middleware.GetUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var input RecipeUpdateInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	r, err := UpdateRecipe(database.DB, user, uint(id), input)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	changed := []string{}
	if input.Title != nil {
		changed = append(changed, "title")
	}
	if input.Description != nil {
		changed = append(changed, "description")
	}
	if input.Ingredients != nil {
		changed = append(changed, "ingredients")
	}
	if input.Instructions != nil {
		changed = append(changed, "instructions")
	}
	if input.Servings != nil {
		changed = append(changed, "servings")
	}
	if input.Price != nil {
		changed = append(changed, "price")
	}
	if input.Tags != nil {
		changed = append(changed, "tags")
	}
	audit.Log(c, "recipe.update", "recipe", strconv.FormatUint(uint64(r.ID), 10),
		user.Username+" updated recipe "+r.Title,
		map[string]any{"recipe_id": r.ID, "title": r.Title, "changed_fields": changed, "source": "api"})
	c.JSON(http.StatusOK, recipeToJSON(r))
}

func deleteRecipe(c *gin.Context) {
	user := middleware.GetUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var existing database.Recipe
	_ = database.DB.First(&existing, id).Error
	if err := DeleteRecipe(database.DB, user, uint(id)); err != nil {
		writeMutationError(c, err)
		return
	}
	actor := "anonymous"
	if user != nil {
		actor = user.Username
	}
	audit.Log(c, "recipe.delete", "recipe", strconv.Itoa(id),
		actor+" deleted recipe "+existing.Title,
		map[string]any{"recipe_id": id, "title": existing.Title, "source": "api"})
	c.JSON(http.StatusNoContent, nil)
}

type ScaledIngredient struct {
	OriginalLine string   `json:"original_line"`
	ScaledLine   string   `json:"scaled_line"`
	Quantity     *float64 `json:"quantity"`
	Unit         string   `json:"unit"`
	Name         string   `json:"name"`
}

func scaleIngredients(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	targetStr := c.Query("target_servings")
	if targetStr == "" {
		apiError(c, http.StatusUnprocessableEntity, "target_servings is required")
		return
	}
	target, err := strconv.Atoi(targetStr)
	if err != nil {
		apiError(c, http.StatusUnprocessableEntity, "target_servings must be an integer")
		return
	}
	if target < 1 {
		target = 1
	}

	var r database.Recipe
	if err := database.DB.First(&r, id).Error; err != nil {
		apiError(c, http.StatusNotFound, "Recipe not found")
		return
	}

	current := r.Servings
	if current <= 0 {
		current = 1
	}

	lines := utils.ParseIngredientLines(r.Ingredients)
	result := make([]ScaledIngredient, len(lines))
	for i, p := range lines {
		scaled := utils.ScaleIngredient(p, float64(current), float64(target))
		result[i] = ScaledIngredient{
			OriginalLine: p.OriginalLine,
			ScaledLine:   utils.FormatScaledIngredient(scaled),
			Quantity:     &scaled.Quantity,
			Unit:         scaled.Unit,
			Name:         scaled.Name,
		}
	}
	c.JSON(http.StatusOK, result)
}

func getRecipeRating(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var avg float64
	var count int64
	database.DB.Model(&database.Rating{}).Where("recipe_id = ?", id).Select("COALESCE(AVG(score), 0)").Scan(&avg)
	database.DB.Model(&database.Rating{}).Where("recipe_id = ?", id).Count(&count)
	c.JSON(http.StatusOK, gin.H{"average": math.Round(avg*10) / 10, "count": count})
}

type RatingInput struct {
	Score   float64 `json:"score" binding:"required"`
	Comment string  `json:"comment"`
}

func createRating(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))

	var score float64
	var comment string
	var imagePath string
	isMultipart := strings.HasPrefix(c.Request.Header.Get("Content-Type"), "multipart/form-data") || strings.HasPrefix(c.ContentType(), "multipart/form-data")

	if isMultipart {
		scoreStr := c.PostForm("score")
		if scoreStr == "" {
			apiError(c, http.StatusUnprocessableEntity, "score is required")
			return
		}
		var err error
		score, err = strconv.ParseFloat(scoreStr, 64)
		if err != nil {
			apiError(c, http.StatusUnprocessableEntity, "score must be a number")
			return
		}
		comment = c.PostForm("comment")
		if file, err := c.FormFile("image"); err == nil && file != nil {
			dir := filepath.Join(mediaRoot, "ratings")
			if mediaRoot == "" {
				dir = filepath.Join("media", "ratings")
			}
			if saved, err := utils.SaveUploadedFile(file, dir, "ratings"); err == nil {
				imagePath = saved
			}
		}
	} else {
		var input RatingInput
		if err := c.ShouldBindJSON(&input); err != nil {
			apiError(c, http.StatusBadRequest, err.Error())
			return
		}
		score = input.Score
		comment = input.Comment
	}

	rating, err := UpsertRating(database.DB, user, uint(id), score, comment, imagePath)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	var recipe database.Recipe
	_ = database.DB.First(&recipe, uint(id)).Error
	title := recipe.Title
	if title == "" {
		title = "recipe #" + strconv.Itoa(id)
	}
	audit.Log(c, "recipe.rate", "recipe", strconv.Itoa(id),
		user.Username+" rated "+title,
		map[string]any{"recipe_id": id, "title": title, "score": score, "rating_id": rating.ID, "source": "api"})
	c.JSON(http.StatusCreated, ratingToDTO(rating))
}

func getRecipeRatings(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var recipe database.Recipe
	if err := database.DB.First(&recipe, id).Error; err != nil {
		apiError(c, http.StatusNotFound, "Recipe not found")
		return
	}
	query := database.DB.Model(&database.Rating{}).Where("recipe_id = ?", id).Preload("User")
	var total int64
	query.Count(&total)

	paginated := wantsPagination(c)
	pg, ok := parsePagination(c)
	if !ok {
		return
	}

	var ratings []database.Rating
	query.Order("updated_at DESC").Limit(pg.limit).Offset(pg.offset).Find(&ratings)

	items := make([]RatingDTO, len(ratings))
	for i, r := range ratings {
		items[i] = ratingToDTO(&r)
	}
	if paginated {
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
		return
	}
	c.JSON(http.StatusOK, items)
}

func trackOrder(c *gin.Context) {
	token := c.Param("token")
	var order database.Order
	if err := database.DB.Preload("Items.Recipe").Preload("Items.Recipe.Tags").Where("tracking_token = ?", token).First(&order).Error; err != nil {
		apiError(c, http.StatusNotFound, "Order not found")
		return
	}
	c.JSON(http.StatusOK, orderToDetailDTO(&order))
}

func recipeOfTheDay(c *gin.Context) {
	now := time.Now()
	dayKey := strconv.Itoa(now.Year()) + "-" + strconv.Itoa(now.YearDay())

	var count int64
	database.DB.Model(&database.Recipe{}).Count(&count)

	recipeOfTheDayCache.mu.Lock()
	if recipeOfTheDayCache.day == dayKey && recipeOfTheDayCache.count == count && recipeOfTheDayCache.body != nil {
		body := recipeOfTheDayCache.body
		recipeOfTheDayCache.mu.Unlock()
		serveETagBody(c, body)
		return
	}
	recipeOfTheDayCache.mu.Unlock()

	var payload interface{}
	var recipes []database.Recipe
	database.DB.Preload("Tags").Preload("FavoritedBy").Find(&recipes)
	if len(recipes) == 0 {
		payload = nil
	} else {
		// Seed deterministically from the local calendar day so the "recipe of the
		// day" is stable for all requests within one local day (v2.x seeded with
		// date.today().toordinal()).
		seed := int64(now.Year())*1000 + int64(now.YearDay())
		rng := rand.New(rand.NewSource(seed))
		r := recipes[rng.Intn(len(recipes))]
		payload = recipeToJSON(&r)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		apiError(c, http.StatusInternalServerError, "Failed to encode response")
		return
	}

	recipeOfTheDayCache.mu.Lock()
	recipeOfTheDayCache.day = dayKey
	recipeOfTheDayCache.count = count
	recipeOfTheDayCache.body = body
	recipeOfTheDayCache.mu.Unlock()

	serveETagBody(c, body)
}

func getTags(c *gin.Context) {
	query := database.DB.Model(&database.Tag{})
	var total int64
	query.Count(&total)

	paginated := wantsPagination(c)
	pg, ok := parsePagination(c)
	if !ok {
		return
	}

	var tags []database.Tag
	query.Limit(pg.limit).Offset(pg.offset).Find(&tags)

	items := tagsToDTOs(tags)
	if paginated {
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
		return
	}
	c.JSON(http.StatusOK, items)
}

func createTag(c *gin.Context) {
	user := middleware.GetUser(c)
	var input struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	tag, err := CreateTag(database.DB, user, input.Name)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	audit.Log(c, "tag.create", "tag", strconv.FormatUint(uint64(tag.ID), 10), "created tag "+tag.Name,
		map[string]any{"tag_id": tag.ID, "name": tag.Name, "source": "api"})
	c.JSON(http.StatusCreated, tagToDTO(tag))
}

func getTag(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var tag database.Tag
	if err := database.DB.First(&tag, id).Error; err != nil {
		apiError(c, http.StatusNotFound, "Tag not found")
		return
	}
	c.JSON(http.StatusOK, tagToDTO(&tag))
}

func updateTag(c *gin.Context) {
	user := middleware.GetUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var input struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	var existingTag database.Tag
	_ = database.DB.First(&existingTag, id).Error
	tag, err := UpdateTag(database.DB, user, uint(id), input.Name)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	audit.Log(c, "tag.update", "tag", strconv.FormatUint(uint64(tag.ID), 10),
		"renamed tag "+existingTag.Name+" to "+tag.Name,
		map[string]any{"tag_id": tag.ID, "old_name": existingTag.Name, "new_name": tag.Name, "source": "api"})
	c.JSON(http.StatusOK, tagToDTO(tag))
}

func deleteTag(c *gin.Context) {
	user := middleware.GetUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var existing database.Tag
	_ = database.DB.First(&existing, id).Error
	if err := DeleteTag(database.DB, user, uint(id)); err != nil {
		writeMutationError(c, err)
		return
	}
	audit.Log(c, "tag.delete", "tag", strconv.Itoa(id), "deleted tag "+existing.Name,
		map[string]any{"tag_id": id, "name": existing.Name, "source": "api"})
	c.JSON(http.StatusNoContent, nil)
}

func getOrders(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	query := database.DB.Model(&database.Order{}).Preload("Items.Recipe")
	if !user.IsStaff {
		query = query.Where("user_id = ?", user.ID)
	}
	var total int64
	query.Count(&total)

	paginated := wantsPagination(c)
	pg, ok := parsePagination(c)
	if !ok {
		return
	}

	var orders []database.Order
	query.Limit(pg.limit).Offset(pg.offset).Find(&orders)

	items := ordersToDTOs(orders)
	if paginated {
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
		return
	}
	c.JSON(http.StatusOK, items)
}

type CreateOrderInput struct {
	RecipeID int `json:"recipe_id" binding:"required"`
}

func createOrder(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	var input CreateOrderInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	order, err := CreateOrder(database.DB, user, uint(input.RecipeID))
	if err != nil {
		writeMutationError(c, err)
		return
	}
	lines := make([]map[string]any, 0, len(order.Items))
	for _, item := range order.Items {
		lines = append(lines, map[string]any{
			"recipe_id": item.RecipeID,
			"title":     item.Recipe.Title,
			"quantity":  item.Quantity,
			"price":     item.Price,
		})
	}
	audit.Log(c, "order.create", "order", strconv.FormatUint(uint64(order.ID), 10),
		user.Username+" placed order #"+strconv.FormatInt(int64(order.ID), 10)+" ("+audit.SummaryOrderLines(lines)+")",
		map[string]any{"order_id": order.ID, "total": order.TotalPrice, "lines": lines, "source": "api"})
	c.JSON(http.StatusCreated, orderToDTO(order))
}

func getOrder(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	var order database.Order
	query := database.DB.Preload("Items.Recipe")
	if !user.IsStaff {
		query = query.Where("user_id = ?", user.ID)
	}
	if err := query.First(&order, id).Error; err != nil {
		apiError(c, http.StatusNotFound, "Order not found")
		return
	}
	c.JSON(http.StatusOK, orderToDetailDTO(&order))
}

func updateOrderStatus(c *gin.Context) {
	user := middleware.GetUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var input struct {
		Status string `json:"status" binding:"required"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	var existing database.Order
	_ = database.DB.First(&existing, id).Error
	order, err := UpdateOrderStatus(database.DB, user, uint(id), input.Status)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	actor := "admin"
	if user != nil {
		actor = user.Username
	}
	audit.Log(c, "order.status.update", "order", strconv.Itoa(id),
		actor+" changed order #"+strconv.Itoa(id)+" status from "+existing.Status+" to "+order.Status,
		map[string]any{"order_id": id, "order_user_id": order.UserID, "from_status": existing.Status, "to_status": order.Status, "source": "api"})
	c.JSON(http.StatusOK, gin.H{"status": order.Status})
}

func getCart(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	query := database.DB.Model(&database.CartItem{}).
		Preload("Recipe.Tags").Preload("Recipe.FavoritedBy").
		Where("user_id = ?", user.ID)
	var total int64
	query.Count(&total)

	paginated := wantsPagination(c)
	pg, ok := parsePagination(c)
	if !ok {
		return
	}

	var items []database.CartItem
	query.Limit(pg.limit).Offset(pg.offset).Find(&items)

	dto := cartItemsToDTOs(items)
	if paginated {
		c.JSON(http.StatusOK, gin.H{"items": dto, "total": total})
		return
	}
	c.JSON(http.StatusOK, dto)
}

type CartItemInput struct {
	RecipeID int `json:"recipe_id" binding:"required"`
	Quantity int `json:"quantity"`
}

func addToCartAPI(c *gin.Context) {
	user := middleware.GetUser(c)
	if user == nil {
		apiError(c, http.StatusForbidden, "Please sign in")
		return
	}
	var input CartItemInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	item, err := AddCartItem(database.DB, user, uint(input.RecipeID), input.Quantity)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	meta := map[string]any{"recipe_id": item.RecipeID, "title": item.Recipe.Title, "quantity": item.Quantity, "cart_item_id": item.ID, "source": "api"}
	if item.Recipe.Price != nil {
		meta["price"] = *item.Recipe.Price
	}
	audit.Log(c, "cart.item.add", "cart_item", strconv.FormatUint(uint64(item.ID), 10),
		user.Username+" added "+item.Recipe.Title+" to cart (qty "+strconv.Itoa(item.Quantity)+")", meta)
	c.JSON(http.StatusCreated, cartItemToDTO(item))
}

type CartItemUpdateInput struct {
	Quantity int `json:"quantity" binding:"required"`
}

func updateCartAPI(c *gin.Context) {
	user := middleware.GetUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var input CartItemUpdateInput
	if err := c.ShouldBindJSON(&input); err != nil {
		apiError(c, http.StatusBadRequest, err.Error())
		return
	}
	var existing database.CartItem
	_ = database.DB.Preload("Recipe").Where("id = ?", id).First(&existing).Error
	item, err := UpdateCartItem(database.DB, user, uint(id), input.Quantity)
	if err != nil {
		writeMutationError(c, err)
		return
	}
	title := item.Recipe.Title
	if title == "" {
		title = existing.Recipe.Title
	}
	audit.Log(c, "cart.item.update", "cart_item", strconv.FormatUint(uint64(item.ID), 10),
		user.Username+" updated "+title+" quantity to "+strconv.Itoa(input.Quantity),
		map[string]any{"recipe_id": item.RecipeID, "title": title, "quantity": input.Quantity,
			"previous_quantity": existing.Quantity, "cart_item_id": item.ID, "source": "api"})
	c.JSON(http.StatusOK, cartItemToDTO(item))
}

func deleteCartAPI(c *gin.Context) {
	user := middleware.GetUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var existing database.CartItem
	_ = database.DB.Preload("Recipe").Where("id = ?", id).First(&existing).Error
	if err := RemoveCartItem(database.DB, user, uint(id)); err != nil {
		writeMutationError(c, err)
		return
	}
	actor := "anonymous"
	if user != nil {
		actor = user.Username
	}
	audit.Log(c, "cart.item.remove", "cart_item", strconv.Itoa(id),
		actor+" removed "+existing.Recipe.Title+" from cart",
		map[string]any{"recipe_id": existing.RecipeID, "title": existing.Recipe.Title, "quantity": existing.Quantity, "cart_item_id": id, "source": "api"})
	c.JSON(http.StatusNoContent, nil)
}
