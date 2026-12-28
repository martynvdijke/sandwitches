package handlers

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/account"
	"github.com/martynvdijke/sandwitches-go/internal/audit"
	"github.com/martynvdijke/sandwitches-go/internal/database"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"github.com/martynvdijke/sandwitches-go/internal/tasks"
	"github.com/martynvdijke/sandwitches-go/internal/utils"
	"gorm.io/gorm"
)

func AdminDashboard(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var recipeCount, userCount, tagCount int64
	database.DB.Model(&database.Recipe{}).Count(&recipeCount)
	database.DB.Model(&database.User{}).Count(&userCount)
	database.DB.Model(&database.Tag{}).Count(&tagCount)

	var recentRecipes []database.Recipe
	database.DB.Order("created_at DESC").Limit(5).Find(&recentRecipes)

	var pendingRecipes []database.Recipe
	database.DB.Preload("UploadedBy").
		Joins("JOIN user_groups ON recipes.uploaded_by_id = user_groups.user_id").
		Joins("JOIN groups ON user_groups.group_id = groups.id").
		Where("groups.name = ? AND recipes.is_approved = ?", "community", false).
		Order("recipes.created_at DESC").Find(&pendingRecipes)

	var recentOrders []database.Order
	database.DB.Preload("User").Preload("Items.Recipe").Order("created_at DESC").Limit(5).Find(&recentOrders)

	now := time.Now().Truncate(24 * time.Hour)
	endDate := now
	startDate := now.AddDate(0, 0, -30)

	if ds := c.Query("start_date"); ds != "" {
		if t, err := time.Parse("2006-01-02", ds); err == nil {
			startDate = t
		}
	}
	if de := c.Query("end_date"); de != "" {
		if t, err := time.Parse("2006-01-02", de); err == nil {
			endDate = t
		}
	}

	var dateList []time.Time
	for d := startDate; !d.After(endDate); d = d.AddDate(0, 0, 1) {
		dateList = append(dateList, d)
	}

	type dateCount struct {
		Date  string
		Count int
	}
	type dateAvg struct {
		Date string
		Avg  float64
	}

	var recipeAgg []dateCount
	database.DB.Model(&database.Recipe{}).
		Select("DATE(created_at) as date, COUNT(*) as count").
		Where("created_at >= ? AND created_at <= ?", startDate, endDate.Add(24*time.Hour)).
		Group("DATE(created_at)").
		Order("date ASC").
		Find(&recipeAgg)
	recipeMap := make(map[string]int)
	for _, r := range recipeAgg {
		recipeMap[r.Date] = r.Count
	}

	var ratingAgg []dateAvg
	database.DB.Model(&database.Rating{}).
		Select("DATE(created_at) as date, AVG(score) as avg").
		Where("created_at >= ? AND created_at <= ?", startDate, endDate.Add(24*time.Hour)).
		Group("DATE(created_at)").
		Order("date ASC").
		Find(&ratingAgg)
	ratingMap := make(map[string]float64)
	for _, r := range ratingAgg {
		ratingMap[r.Date] = r.Avg
	}

	var orderAgg []dateCount
	database.DB.Model(&database.Order{}).
		Select("DATE(created_at) as date, COUNT(*) as count").
		Where("created_at >= ? AND created_at <= ?", startDate, endDate.Add(24*time.Hour)).
		Group("DATE(created_at)").
		Order("date ASC").
		Find(&orderAgg)
	orderMap := make(map[string]int)
	for _, o := range orderAgg {
		orderMap[o.Date] = o.Count
	}

	recipeLabels := make([]string, 0, len(dateList))
	ratingLabels := make([]string, 0, len(dateList))
	orderLabels := make([]string, 0, len(dateList))
	recipeCounts := make([]int, 0, len(dateList))
	ratingAvgs := make([]float64, 0, len(dateList))
	orderCounts := make([]int, 0, len(dateList))

	for _, d := range dateList {
		label := d.Format("02/01/2006")
		recipeLabels = append(recipeLabels, label)
		recipeCounts = append(recipeCounts, recipeMap[d.Format("2006-01-02")])

		v, ok := ratingMap[d.Format("2006-01-02")]
		if ok {
			ratingLabels = append(ratingLabels, label)
			ratingAvgs = append(ratingAvgs, v)
		}

		orderLabels = append(orderLabels, label)
		orderCounts = append(orderCounts, orderMap[d.Format("2006-01-02")])
	}

	td = td.With("recipe_count", recipeCount).
		With("user_count", userCount).
		With("tag_count", tagCount).
		With("recent_recipes", recentRecipes).
		With("pending_recipes", pendingRecipes).
		With("recent_orders", recentOrders).
		With("recipe_labels", recipeLabels).
		With("recipe_counts", recipeCounts).
		With("rating_labels", ratingLabels).
		With("rating_avgs", ratingAvgs).
		With("order_labels", orderLabels).
		With("order_counts", orderCounts).
		With("start_date", startDate.Format("2006-01-02")).
		With("end_date", endDate.Format("2006-01-02"))

	if c.GetHeader("HX-Request") != "" {
		c.HTML(http.StatusOK, "admin/partials/dashboard_charts.html", td.ToGinH())
		return
	}

	c.HTML(http.StatusOK, "admin/dashboard.html", td.ToGinH())
}

func AdminRecipeList(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var recipes []database.Recipe
	query := database.DB.Preload("Tags").Preload("UploadedBy")

	sort := c.Query("sort")
	switch sort {
	case "title":
		query = query.Order("title ASC")
	case "title_desc":
		query = query.Order("title DESC")
	case "date_asc":
		query = query.Order("created_at ASC")
	case "price_asc":
		query = query.Order("COALESCE(price, 0) ASC")
	case "price_desc":
		query = query.Order("COALESCE(price, 0) DESC")
	case "approved":
		query = query.Order("is_approved ASC, created_at DESC")
	default:
		query = query.Order("created_at DESC")
	}

	page, perPage, offset := utils.GetPagination(c, 20)
	var total int64
	query.Session(&gorm.Session{}).Count(&total)
	pagination := utils.NewPagination(page, perPage, total)

	query.Limit(perPage).Offset(offset).Find(&recipes)

	c.HTML(http.StatusOK, "admin/recipe_list.html", td.With("recipes", recipes).
		With("pagination", pagination).
		ToGinH())
}

func AdminRecipeAdd(c *gin.Context) {
	td := utils.NewTemplateData(c)

	if c.Request.Method == "POST" {
		recipe := database.Recipe{
			Title:        c.PostForm("title"),
			Description:  c.PostForm("description"),
			Ingredients:  c.PostForm("ingredients"),
			Instructions: c.PostForm("instructions"),
			IsApproved:   c.PostForm("is_approved") != "",
		}

		if s, err := strconv.Atoi(c.PostForm("servings")); err == nil {
			recipe.Servings = s
		}
		if p, err := strconv.ParseFloat(c.PostForm("price"), 64); err == nil {
			recipe.Price = &p
		}
		if hl := c.PostForm("is_highlighted"); hl != "" {
			recipe.IsHighlighted = true
		}
		if pt, err := strconv.Atoi(c.PostForm("prep_time")); err == nil {
			recipe.PrepTime = &pt
		}
		if ct, err := strconv.Atoi(c.PostForm("cook_time")); err == nil {
			recipe.CookTime = &ct
		}
		if cal, err := strconv.Atoi(c.PostForm("calories")); err == nil {
			recipe.Calories = &cal
		}
		if d, err := strconv.Atoi(c.PostForm("max_daily_orders")); err == nil {
			recipe.MaxDailyOrders = &d
		}

		file, err := c.FormFile("image")
		if err == nil {
			imgPath, err := utils.SaveUploadedFile(file, filepath.Join(mediaRoot, "recipes"), "recipes")
			if err == nil {
				recipe.Image = imgPath
			}
		}

		recipe.Slug = database.UniqueSlug(recipe.Title, nil)
		database.DB.Create(&recipe)

		operator := middleware.GetUser(c)
		operatorName := "admin"
		if operator != nil {
			operatorName = operator.Username
		}
		audit.Log(c, "recipe.create", "recipe", strconv.FormatUint(uint64(recipe.ID), 10),
			operatorName+" created recipe "+recipe.Title,
			map[string]any{"recipe_id": recipe.ID, "title": recipe.Title, "approved": recipe.IsApproved})

		tagStr := c.PostForm("tags_string")
		if tagStr != "" {
			for _, name := range strings.Split(tagStr, ",") {
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				var tag database.Tag
				database.DB.Where("name = ?", name).FirstOrCreate(&tag, database.Tag{Name: name})
				database.DB.Exec("INSERT INTO recipe_tags (recipe_id, tag_id) VALUES (?, ?)", recipe.ID, tag.ID)
			}
		}

		utils.AddFlash(c, "success", "Recipe created")
		c.Redirect(http.StatusFound, "/dashboard/recipes")
		return
	}

	c.HTML(http.StatusOK, "admin/recipe_form.html", td.With("title", "Add Recipe").
		With("recipe", nil).
		ToGinH())
}

func AdminRecipeEdit(c *gin.Context) {
	td := utils.NewTemplateData(c)
	user := middleware.GetUser(c)

	id, _ := strconv.Atoi(c.Param("id"))
	var recipe database.Recipe
	if err := database.DB.Preload("Tags").First(&recipe, id).Error; err != nil {
		c.Redirect(http.StatusFound, "/dashboard/recipes")
		return
	}

	if c.Request.Method == "POST" {
		changes := map[string]string{}

		if v := c.PostForm("title"); v != recipe.Title {
			changes["Title"] = recipe.Title
			recipe.Title = v
			recipe.Slug = database.UniqueSlug(v, &recipe.ID)
		}
		if v := c.PostForm("description"); v != recipe.Description {
			changes["Description"] = recipe.Description
			recipe.Description = v
		}
		if v := c.PostForm("ingredients"); v != recipe.Ingredients {
			changes["Ingredients"] = recipe.Ingredients
			recipe.Ingredients = v
		}
		if v := c.PostForm("instructions"); v != recipe.Instructions {
			changes["Instructions"] = recipe.Instructions
			recipe.Instructions = v
		}
		recipe.IsHighlighted = c.PostForm("is_highlighted") != ""
		recipe.IsApproved = c.PostForm("is_approved") != ""

		if s, err := strconv.Atoi(c.PostForm("servings")); err == nil {
			recipe.Servings = s
		}
		if p, err := strconv.ParseFloat(c.PostForm("price"), 64); err == nil {
			recipe.Price = &p
		}
		if pt, err := strconv.Atoi(c.PostForm("prep_time")); err == nil {
			recipe.PrepTime = &pt
		}
		if ct, err := strconv.Atoi(c.PostForm("cook_time")); err == nil {
			recipe.CookTime = &ct
		}
		if cal, err := strconv.Atoi(c.PostForm("calories")); err == nil {
			recipe.Calories = &cal
		}
		if d, err := strconv.Atoi(c.PostForm("max_daily_orders")); err == nil {
			recipe.MaxDailyOrders = &d
		}

		file, err := c.FormFile("image")
		if err == nil {
			imgPath, err := utils.SaveUploadedFile(file, filepath.Join(mediaRoot, "recipes"), "recipes")
			if err == nil {
				recipe.Image = imgPath
			}
		}

		database.DB.Save(&recipe)

		changedFields := make([]string, 0, len(changes)+2)
		for field := range changes {
			changedFields = append(changedFields, field)
		}
		changedFields = append(changedFields, "is_highlighted", "is_approved")
		operator := middleware.GetUser(c)
		operatorName := "admin"
		if operator != nil {
			operatorName = operator.Username
		}
		audit.Log(c, "recipe.update", "recipe", strconv.FormatUint(uint64(recipe.ID), 10),
			operatorName+" updated recipe "+recipe.Title,
			map[string]any{"recipe_id": recipe.ID, "title": recipe.Title, "changed_fields": changedFields})

		for field, oldVal := range changes {
			newVal := ""
			switch field {
			case "Title":
				newVal = recipe.Title
			case "Description":
				newVal = recipe.Description
			case "Ingredients":
				newVal = recipe.Ingredients
			case "Instructions":
				newVal = recipe.Instructions
			}
			database.RecordRecipeHistory(database.DB, recipe.ID, &user.ID, field, oldVal, newVal)
		}

		tagStr := c.PostForm("tags_string")
		if tagStr != "" {
			database.DB.Exec("DELETE FROM recipe_tags WHERE recipe_id = ?", recipe.ID)
			for _, name := range strings.Split(tagStr, ",") {
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				var tag database.Tag
				database.DB.Where("name = ?", name).FirstOrCreate(&tag, database.Tag{Name: name})
				database.DB.Exec("INSERT INTO recipe_tags (recipe_id, tag_id) VALUES (?, ?)", recipe.ID, tag.ID)
			}
		}

		utils.AddFlash(c, "success", "Recipe updated")
		c.Redirect(http.StatusFound, "/dashboard/recipes")
		return
	}

	var tagNames []string
	for _, t := range recipe.Tags {
		tagNames = append(tagNames, t.Name)
	}

	c.HTML(http.StatusOK, "admin/recipe_form.html", td.With("title", "Edit Recipe").
		With("recipe", recipe).
		With("tag_names", strings.Join(tagNames, ", ")).
		ToGinH())
}

func AdminRecipeApprove(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var recipe database.Recipe
	_ = database.DB.First(&recipe, id).Error
	database.DB.Model(&database.Recipe{}).Where("id = ?", id).Update("is_approved", true)
	operator := middleware.GetUser(c)
	operatorName := "admin"
	if operator != nil {
		operatorName = operator.Username
	}
	title := recipe.Title
	if title == "" {
		title = "recipe #" + strconv.Itoa(id)
	}
	audit.Log(c, "recipe.approve", "recipe", strconv.Itoa(id), operatorName+" approved recipe "+title,
		map[string]any{"recipe_id": id, "title": title})
	utils.AddFlash(c, "success", "Recipe approved")
	c.Redirect(http.StatusFound, "/dashboard/approvals")
}

func AdminRecipeRotate(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	var recipe database.Recipe
	if err := database.DB.First(&recipe, id).Error; err != nil {
		utils.AddFlash(c, "error", "Recipe not found")
		c.Redirect(http.StatusFound, "/dashboard/recipes")
		return
	}

	if recipe.Image == "" {
		utils.AddFlash(c, "error", "No image to rotate")
		c.Redirect(http.StatusFound, "/dashboard/recipes/"+c.Param("id")+"/edit")
		return
	}

	direction := c.PostForm("direction")
	if direction == "" {
		direction = c.Query("direction")
	}
	clockwise := direction != "ccw"

	imagePath := strings.TrimPrefix(recipe.Image, "/media/")
	fullPath := filepath.Join(mediaRoot, imagePath)

	directionLabel := "cw"
	if !clockwise {
		directionLabel = "ccw"
	}
	if err := utils.RotateImage(fullPath, clockwise); err != nil {
		audit.LogOutcome(c, "recipe.rotate", "recipe", strconv.Itoa(id),
			"image rotation failed for recipe "+recipe.Title, audit.OutcomeFailure,
			map[string]any{"recipe_id": id, "title": recipe.Title, "direction": directionLabel, "reason": "rotate_failed"})
		utils.AddFlash(c, "error", "Error rotating image: "+err.Error())
	} else {
		audit.Log(c, "recipe.rotate", "recipe", strconv.Itoa(id),
			"rotated image for recipe "+recipe.Title, map[string]any{"recipe_id": id, "title": recipe.Title, "direction": directionLabel})
		utils.AddFlash(c, "success", "Image rotated successfully")
	}

	c.Redirect(http.StatusFound, "/dashboard/recipes/"+c.Param("id")+"/edit")
}

func AdminRecipeDelete(c *gin.Context) {
	td := utils.NewTemplateData(c)
	id, _ := strconv.Atoi(c.Param("id"))
	if c.Request.Method == "POST" {
		var recipe database.Recipe
		_ = database.DB.First(&recipe, id).Error
		database.DB.Delete(&database.Recipe{}, id)
		operator := middleware.GetUser(c)
		operatorName := "admin"
		if operator != nil {
			operatorName = operator.Username
		}
		title := recipe.Title
		if title == "" {
			title = "recipe #" + strconv.Itoa(id)
		}
		audit.Log(c, "recipe.delete", "recipe", strconv.Itoa(id), operatorName+" deleted recipe "+title,
			map[string]any{"recipe_id": id, "title": title})
		utils.AddFlash(c, "success", "Recipe deleted")
		c.Redirect(http.StatusFound, "/dashboard/recipes")
		return
	}

	var recipe database.Recipe
	database.DB.First(&recipe, id)
	c.HTML(http.StatusOK, "admin/confirm_delete.html", td.With("object", recipe).
		With("type", "recipe").
		ToGinH())
}

func AdminUserList(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var users []database.User
	database.DB.Order("date_joined DESC").Find(&users)
	c.HTML(http.StatusOK, "admin/user_list.html", td.With("users", users).ToGinH())
}

func AdminUserEdit(c *gin.Context) {
	td := utils.NewTemplateData(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var user database.User
	if err := database.DB.First(&user, id).Error; err != nil {
		c.Redirect(http.StatusFound, "/dashboard/users")
		return
	}

	if c.Request.Method == "POST" {
		changed := []string{}
		if v := c.PostForm("username"); v != user.Username {
			user.Username = v
			changed = append(changed, "username")
		}
		if v := c.PostForm("email"); v != user.Email {
			user.Email = v
			changed = append(changed, "email")
		}
		if v := c.PostForm("first_name"); v != user.FirstName {
			user.FirstName = v
			changed = append(changed, "first_name")
		}
		if v := c.PostForm("last_name"); v != user.LastName {
			user.LastName = v
			changed = append(changed, "last_name")
		}
		if v := c.PostForm("bio"); v != user.Bio {
			user.Bio = v
			changed = append(changed, "bio")
		}
		if v := c.PostForm("is_staff") != ""; v != user.IsStaff {
			user.IsStaff = v
			changed = append(changed, "is_staff")
		}
		if v := c.PostForm("is_active") != ""; v != user.IsActive {
			user.IsActive = v
			changed = append(changed, "is_active")
		}
		database.DB.Save(&user)
		operator := middleware.GetUser(c)
		operatorName := "admin"
		if operator != nil {
			operatorName = operator.Username
		}
		audit.Log(c, "user.update", "user", strconv.FormatUint(uint64(user.ID), 10),
			operatorName+" updated user "+user.Username,
			map[string]any{"user_id": user.ID, "username": user.Username, "changed_fields": changed, "is_staff": user.IsStaff, "is_active": user.IsActive})
		utils.AddFlash(c, "success", "User updated")
		c.Redirect(http.StatusFound, "/dashboard/users")
		return
	}

	c.HTML(http.StatusOK, "admin/user_form.html", td.With("user_obj", user).ToGinH())
}

func AdminUserDelete(c *gin.Context) {
	td := utils.NewTemplateData(c)
	currentUser := middleware.GetUser(c)
	id, _ := strconv.Atoi(c.Param("id"))
	if c.Request.Method == "POST" {
		var target database.User
		_ = database.DB.First(&target, id).Error
		targetName := target.Username
		if targetName == "" {
			targetName = "user #" + strconv.Itoa(id)
		}
		operatorName := "admin"
		if currentUser != nil {
			operatorName = currentUser.Username
		}
		if currentUser != nil && currentUser.ID == uint(id) {
			audit.LogOutcome(c, "user.delete.failure", "user", strconv.Itoa(id),
				operatorName+" could not delete their own account", audit.OutcomeDenied,
				map[string]any{"reason": "self_delete"})
			utils.AddFlash(c, "error", "You cannot delete yourself.")
			c.Redirect(http.StatusFound, "/dashboard/users")
			return
		}

		// Shared with self-service deletion so both paths detach content and
		// revoke credentials identically. The last-superuser guard still
		// applies, including when an administrator tries to delete themselves
		// through another superuser account.
		switch err := account.New(database.DB).Delete(uint(id)); err {
		case nil:
			audit.Log(c, "user.delete", "user", strconv.Itoa(id),
				operatorName+" deleted user "+targetName, map[string]any{"user_id": id, "username": targetName})
			utils.AddFlash(c, "success", "User deleted")
		case account.ErrLastSuperuser:
			audit.LogOutcome(c, "user.delete.failure", "user", strconv.Itoa(id),
				operatorName+" could not delete the last superuser "+targetName, audit.OutcomeDenied,
				map[string]any{"reason": "last_superuser", "user_id": id, "username": targetName})
			utils.AddFlash(c, "error", "The last superuser cannot be deleted.")
		case account.ErrDemoAccount:
			audit.LogOutcome(c, "user.delete.failure", "user", strconv.Itoa(id),
				operatorName+" could not delete the demo account "+targetName, audit.OutcomeDenied,
				map[string]any{"reason": "demo_account", "user_id": id, "username": targetName})
			utils.AddFlash(c, "error", "The demo account cannot be deleted.")
		default:
			audit.LogOutcome(c, "user.delete.failure", "user", strconv.Itoa(id),
				operatorName+" could not delete user "+targetName, audit.OutcomeFailure,
				map[string]any{"reason": "server_error", "user_id": id, "username": targetName})
			utils.AddFlash(c, "error", "Could not delete user")
		}
		c.Redirect(http.StatusFound, "/dashboard/users")
		return
	}

	var user database.User
	database.DB.First(&user, id)
	c.HTML(http.StatusOK, "admin/confirm_delete.html", td.With("object", user).
		With("type", "user").
		ToGinH())
}

func AdminTagList(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var tags []database.Tag
	database.DB.Order("name ASC").Find(&tags)
	c.HTML(http.StatusOK, "admin/tag_list.html", td.With("tags", tags).ToGinH())
}

func AdminTagAdd(c *gin.Context) {
	td := utils.NewTemplateData(c)
	if c.Request.Method == "POST" {
		tag := database.Tag{Name: c.PostForm("name")}
		database.DB.Create(&tag)
		audit.Log(c, "tag.create", "tag", strconv.FormatUint(uint64(tag.ID), 10), "created tag "+tag.Name,
			map[string]any{"tag_id": tag.ID, "name": tag.Name})
		utils.AddFlash(c, "success", "Tag created")
		c.Redirect(http.StatusFound, "/dashboard/tags")
		return
	}
	c.HTML(http.StatusOK, "admin/tag_form.html", td.With("title", "Add Tag").ToGinH())
}

func AdminTagEdit(c *gin.Context) {
	td := utils.NewTemplateData(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var tag database.Tag
	if err := database.DB.First(&tag, id).Error; err != nil {
		c.Redirect(http.StatusFound, "/dashboard/tags")
		return
	}

	if c.Request.Method == "POST" {
		oldName := tag.Name
		tag.Name = c.PostForm("name")
		database.DB.Save(&tag)
		audit.Log(c, "tag.update", "tag", strconv.FormatUint(uint64(tag.ID), 10),
			"renamed tag "+oldName+" to "+tag.Name,
			map[string]any{"tag_id": tag.ID, "old_name": oldName, "new_name": tag.Name})
		utils.AddFlash(c, "success", "Tag updated")
		c.Redirect(http.StatusFound, "/dashboard/tags")
		return
	}

	c.HTML(http.StatusOK, "admin/tag_form.html", td.With("tag", tag).
		With("title", "Edit Tag").
		ToGinH())
}

func AdminTagDelete(c *gin.Context) {
	td := utils.NewTemplateData(c)
	id, _ := strconv.Atoi(c.Param("id"))
	if c.Request.Method == "POST" {
		var tag database.Tag
		_ = database.DB.First(&tag, id).Error
		database.DB.Delete(&database.Tag{}, id)
		audit.Log(c, "tag.delete", "tag", strconv.Itoa(id), "deleted tag "+tag.Name,
			map[string]any{"tag_id": id, "name": tag.Name})
		utils.AddFlash(c, "success", "Tag deleted")
		c.Redirect(http.StatusFound, "/dashboard/tags")
		return
	}

	var tag database.Tag
	database.DB.First(&tag, id)
	c.HTML(http.StatusOK, "admin/confirm_delete.html", td.With("object", tag).
		With("type", "tag").
		ToGinH())
}

func AdminOrderList(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var orders []database.Order
	query := database.DB.Preload("User").Preload("Items.Recipe")

	sort := c.Query("sort")
	switch sort {
	case "date_asc":
		query = query.Order("created_at ASC")
	case "status":
		query = query.Order("status ASC, created_at DESC")
	case "price_asc":
		query = query.Order("total_price ASC")
	case "price_desc":
		query = query.Order("total_price DESC")
	default:
		query = query.Order("created_at DESC")
	}

	page, perPage, offset := utils.GetPagination(c, 20)
	var total int64
	query.Session(&gorm.Session{}).Count(&total)
	pagination := utils.NewPagination(page, perPage, total)

	query.Limit(perPage).Offset(offset).Find(&orders)

	c.HTML(http.StatusOK, "admin/order_list.html", td.With("orders", orders).
		With("status_choices", OrderStatusChoices).
		With("pagination", pagination).
		ToGinH())
}

func AdminOrderUpdateStatus(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	operator := middleware.GetUser(c)
	operatorName := "admin"
	if operator != nil {
		operatorName = operator.Username
	}
	var order database.Order
	if err := database.DB.First(&order, id).Error; err != nil {
		audit.LogOutcome(c, "order.status.update.failure", "order", strconv.Itoa(id),
			operatorName+" could not update status of order #"+strconv.Itoa(id)+": not found",
			audit.OutcomeFailure, map[string]any{"order_id": id, "reason": "not_found"})
		c.Redirect(http.StatusFound, "/dashboard/orders")
		return
	}

	if order.Status == "COMPLETED" || order.Status == "CANCELLED" {
		audit.LogOutcome(c, "order.status.update.failure", "order", strconv.Itoa(id),
			operatorName+" could not update order #"+strconv.Itoa(id)+": already "+order.Status,
			audit.OutcomeFailure, map[string]any{"order_id": id, "reason": "final_status", "from_status": order.Status})
		c.Redirect(http.StatusFound, "/dashboard/orders")
		return
	}

	newStatus := c.PostForm("status")
	valid := false
	for _, s := range OrderStatusChoices {
		if s.Code == newStatus {
			valid = true
			break
		}
	}
	if !valid {
		audit.LogOutcome(c, "order.status.update.failure", "order", strconv.Itoa(id),
			operatorName+" submitted an invalid status for order #"+strconv.Itoa(id),
			audit.OutcomeFailure, map[string]any{"order_id": id, "reason": "invalid_status", "requested_status": newStatus})
		c.Redirect(http.StatusFound, "/dashboard/orders")
		return
	}

	oldStatus := order.Status
	order.Status = newStatus
	if newStatus == "COMPLETED" {
		order.Completed = true
	}
	database.DB.Save(&order)

	audit.Log(c, "order.status.update", "order", strconv.Itoa(id),
		operatorName+" changed order #"+strconv.Itoa(id)+" status from "+oldStatus+" to "+newStatus,
		map[string]any{"order_id": id, "order_user_id": order.UserID, "from_status": oldStatus, "to_status": newStatus})

	utils.AddFlash(c, "success", fmt.Sprintf("Order #%d status updated: %s → %s", order.ID, oldStatus, newStatus))
	c.Redirect(http.StatusFound, "/dashboard/orders")
}

func AdminSettings(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var setting database.Setting
	database.DB.First(&setting)

	if c.Request.Method == "POST" {
		before := setting
		setting.SiteName = c.PostForm("site_name")
		setting.SiteDescription = c.PostForm("site_description")
		setting.Email = c.PostForm("email")
		setting.LogLevel = c.PostForm("log_level")
		setting.GotifyURL = c.PostForm("gotify_url")
		if token := c.PostForm("gotify_token"); token != "" {
			setting.GotifyToken = token
		}
		setting.OTelEndpoint = c.PostForm("otel_endpoint")
		setting.OTelEnabled = c.PostForm("otel_enabled") == "on"
		setting.SMTPEnabled = c.PostForm("smtp_enabled") == "on"
		setting.SMTPHost = c.PostForm("smtp_host")
		setting.SMTPPort = c.PostForm("smtp_port")
		setting.SMTPUser = c.PostForm("smtp_user")
		if pw := c.PostForm("smtp_password"); pw != "" {
			setting.SMTPPassword = pw
		}
		setting.SMTPFromEmail = c.PostForm("smtp_from_email")
		setting.SMTPTLS = c.PostForm("smtp_tls") == "on"
		setting.NotificationsEnabled = c.PostForm("notifications_enabled") == "on"
		setting.NotifyNewRecipes = c.PostForm("notify_new_recipes") == "on"
		setting.NotifyNewOrders = c.PostForm("notify_new_orders") == "on"
		setting.FCMEnabled = c.PostForm("fcm_enabled") == "on"
		setting.FCMProjectID = c.PostForm("fcm_project_id")
		fcmServiceAccountUpdated := false
		if sa := c.PostForm("fcm_service_account_json"); sa != "" {
			setting.FCMServiceAccountJSON = sa
			fcmServiceAccountUpdated = true
		}
		database.DB.Save(&setting)

		changed := []string{}
		if setting.SiteName != before.SiteName {
			changed = append(changed, "site_name")
		}
		if setting.SiteDescription != before.SiteDescription {
			changed = append(changed, "site_description")
		}
		if setting.Email != before.Email {
			changed = append(changed, "email")
		}
		if setting.LogLevel != before.LogLevel {
			changed = append(changed, "log_level")
		}
		if setting.GotifyURL != before.GotifyURL {
			changed = append(changed, "gotify_url")
		}
		if setting.GotifyToken != before.GotifyToken {
			changed = append(changed, "gotify_token")
		}
		if setting.OTelEndpoint != before.OTelEndpoint || setting.OTelEnabled != before.OTelEnabled {
			changed = append(changed, "otel")
		}
		if setting.SMTPEnabled != before.SMTPEnabled || setting.SMTPHost != before.SMTPHost ||
			setting.SMTPPort != before.SMTPPort || setting.SMTPUser != before.SMTPUser ||
			setting.SMTPFromEmail != before.SMTPFromEmail || setting.SMTPTLS != before.SMTPTLS ||
			setting.SMTPPassword != before.SMTPPassword {
			changed = append(changed, "smtp")
		}
		if setting.NotificationsEnabled != before.NotificationsEnabled ||
			setting.NotifyNewRecipes != before.NotifyNewRecipes || setting.NotifyNewOrders != before.NotifyNewOrders {
			changed = append(changed, "notifications")
		}
		if setting.FCMEnabled != before.FCMEnabled || setting.FCMProjectID != before.FCMProjectID || fcmServiceAccountUpdated {
			changed = append(changed, "fcm")
		}
		audit.Log(c, "settings.update", "settings", "1", "updated instance settings", map[string]any{
			"changed_fields":           changed,
			"notifications_on":         setting.NotificationsEnabled,
			"smtp_enabled":             setting.SMTPEnabled,
			"fcm_enabled":              setting.FCMEnabled,
			"otel_enabled":             setting.OTelEnabled,
			"log_level":                setting.LogLevel,
			"sensitive_fields_updated": setting.GotifyToken != before.GotifyToken || setting.SMTPPassword != before.SMTPPassword || fcmServiceAccountUpdated,
		})
		utils.AddFlash(c, "success", "Settings saved")
		c.Redirect(http.StatusFound, "/dashboard/settings")
		return
	}

	c.HTML(http.StatusOK, "admin/settings.html", td.With("setting", setting).
		With("log_level_choices", logLevelChoices).
		ToGinH())
}

func AdminRatingList(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var ratings []database.Rating
	query := database.DB.Preload("Recipe").Preload("User")

	page, perPage, offset := utils.GetPagination(c, 20)
	var total int64
	query.Session(&gorm.Session{}).Count(&total)
	pagination := utils.NewPagination(page, perPage, total)

	query.Order("updated_at DESC").Limit(perPage).Offset(offset).Find(&ratings)

	c.HTML(http.StatusOK, "admin/rating_list.html", td.With("ratings", ratings).
		With("pagination", pagination).
		ToGinH())
}

func AdminRatingDelete(c *gin.Context) {
	td := utils.NewTemplateData(c)
	id, _ := strconv.Atoi(c.Param("id"))
	if c.Request.Method == "POST" {
		var rating database.Rating
		_ = database.DB.Preload("Recipe").First(&rating, id).Error
		database.DB.Delete(&database.Rating{}, id)
		audit.Log(c, "rating.delete", "rating", strconv.Itoa(id), "deleted rating #"+strconv.Itoa(id),
			map[string]any{"rating_id": id, "recipe_id": rating.RecipeID, "recipe_title": rating.Recipe.Title, "rating_user_id": rating.UserID, "score": rating.Score})
		utils.AddFlash(c, "success", "Rating deleted")
		c.Redirect(http.StatusFound, "/dashboard/ratings")
		return
	}

	var rating database.Rating
	database.DB.Preload("Recipe").Preload("User").First(&rating, id)
	c.HTML(http.StatusOK, "admin/confirm_delete.html", td.With("object", rating).
		With("type", "rating").
		ToGinH())
}

func AdminRecipeApprovalList(c *gin.Context) {
	td := utils.NewTemplateData(c)
	var recipes []database.Recipe
	database.DB.Preload("UploadedBy").
		Joins("JOIN user_groups ON recipes.uploaded_by_id = user_groups.user_id").
		Joins("JOIN groups ON user_groups.group_id = groups.id").
		Where("groups.name = ? AND recipes.is_approved = ?", "community", false).
		Order("recipes.created_at DESC").Find(&recipes)

	c.HTML(http.StatusOK, "admin/recipe_approval_list.html", td.With("recipes", recipes).ToGinH())
}

var mediaRoot string

func SetMediaRoot(root string) {
	mediaRoot = root
}

func AdminTestEmail(c *gin.Context) {
	user := middleware.GetUser(c)
	var setting database.Setting
	database.DB.First(&setting)
	to := setting.Email
	if to == "" && user != nil {
		to = user.Email
	}
	if to == "" {
		audit.LogOutcome(c, "settings.test_email", "settings", "1", "test email not sent: no recipient configured",
			audit.OutcomeFailure, map[string]any{"reason": "no_recipient"})
		utils.AddFlash(c, "error", "No recipient email configured")
		c.Redirect(http.StatusFound, "/dashboard/settings")
		return
	}
	ec := database.GetEmailConfig()
	if !ec.Enabled || ec.Host == "" {
		audit.LogOutcome(c, "settings.test_email", "settings", "1", "test email not sent: SMTP not configured",
			audit.OutcomeFailure, map[string]any{"reason": "smtp_not_configured", "to": to})
		utils.AddFlash(c, "error", "SMTP not configured")
		c.Redirect(http.StatusFound, "/dashboard/settings")
		return
	}
	tasks.SendEmail(to, "Sandwitches test email", "This is a test email from Sandwitches SMTP settings.")
	audit.Log(c, "settings.test_email", "settings", "1", "sent a test email to "+to, map[string]any{"to": to})
	utils.AddFlash(c, "success", "Test email sent to "+to)
	c.Redirect(http.StatusFound, "/dashboard/settings")
}

var logLevelChoices = []string{"DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL"}

func AdminLogs(c *gin.Context) {
	td := utils.NewTemplateData(c)

	if c.Request.Method == "POST" {
		level := c.PostForm("log_level")
		valid := false
		for _, l := range logLevelChoices {
			if l == level {
				valid = true
				break
			}
		}
		if valid {
			var setting database.Setting
			database.DB.First(&setting)
			previous := setting.LogLevel
			setting.LogLevel = level
			database.DB.Save(&setting)
			audit.Log(c, "settings.log_level.update", "settings", "1", "changed logging level to "+level,
				map[string]any{"from": previous, "to": level})
			utils.AddFlash(c, "success", "Logging level updated to "+level)
		} else {
			utils.AddFlash(c, "error", "Invalid logging level")
		}
		c.Redirect(http.StatusFound, "/dashboard/logs")
		return
	}

	if c.Query("download") == "1" {
		logFile := filepath.Join(mediaRoot, "sandwitches.log")
		if _, err := os.Stat(logFile); os.IsNotExist(err) {
			utils.AddFlash(c, "error", "Log file not found")
			c.Redirect(http.StatusFound, "/dashboard/logs")
			return
		}
		c.FileAttachment(logFile, "sandwitches.log")
		return
	}

	var setting database.Setting
	database.DB.First(&setting)

	logFile := filepath.Join(mediaRoot, "sandwitches.log")
	logs := "No logs found yet."
	if _, err := os.Stat(logFile); err == nil {
		data, err := os.ReadFile(logFile)
		if err == nil {
			lines := strings.Split(string(data), "\n")
			if len(lines) > 1000 {
				lines = lines[len(lines)-1000:]
			}
			logs = strings.Join(lines, "\n")
		}
	}

	c.HTML(http.StatusOK, "admin/logs.html", td.With("logs", logs).
		With("current_log_level", setting.LogLevel).
		With("log_level_choices", logLevelChoices).
		ToGinH())
}

func AdminTasks(c *gin.Context) {
	td := utils.NewTemplateData(c)
	cmd := exec.Command("ps", "aux")
	output, err := cmd.Output()
	if err != nil {
		c.HTML(http.StatusOK, "admin/tasks.html", td.With("processes", "Error listing processes").ToGinH())
		return
	}
	c.HTML(http.StatusOK, "admin/tasks.html", td.With("processes", strings.TrimSpace(string(output))).ToGinH())
}

func init() {
	_ = io.Discard
	log.SetFlags(log.LstdFlags | log.Lshortfile)
}
