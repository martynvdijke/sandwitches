package database

import (
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/martynvdijke/sandwitches-go/internal/config"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/plugin/opentelemetry/tracing"
)

var DB *gorm.DB

type customLogger struct{}

func (l customLogger) Printf(format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	if strings.Contains(msg, "record not found") {
		return
	}
	if strings.Contains(msg, "UNIQUE constraint failed") {
		return
	}
	log.Printf(format, args...)
}

func Init(cfg *config.Config) {
	var err error

	logLevel := logger.Info
	if !cfg.Debug {
		logLevel = logger.Warn
	}

	logCfg := logger.Config{
		SlowThreshold:             200 * time.Millisecond,
		LogLevel:                  logLevel,
		IgnoreRecordNotFoundError: false,
		Colorful:                  true,
	}

	DB, err = gorm.Open(sqlite.Open(cfg.DatabaseFile), &gorm.Config{
		Logger: logger.New(customLogger{}, logCfg),
	})
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}

	// Emits a span per query once telemetry is configured; a no-op otherwise.
	if err := DB.Use(tracing.NewPlugin(tracing.WithDBSystem("sqlite"))); err != nil {
		log.Printf("Warning: could not enable database telemetry: %v", err)
	}

	if err := DB.Exec("PRAGMA journal_mode=WAL").Error; err != nil {
		log.Printf("Warning: could not set WAL mode: %v", err)
	}
	if err := DB.Exec("PRAGMA foreign_keys=ON").Error; err != nil {
		log.Printf("Warning: could not enable foreign keys: %v", err)
	}

	models := []interface{}{
		&Setting{},
		&User{},
		&Group{},
		&PasswordResetToken{},
		&MobileAuthCode{},
		&DeviceAuthorization{},
		&Tag{},
		&Recipe{},
		&Rating{},
		&Order{},
		&OrderItem{},
		&CartItem{},
		&RecipeHistory{},
		&DeviceToken{},
		&APIToken{},
		&AuditLog{},
	}
	for _, m := range models {
		if err := DB.AutoMigrate(m); err != nil {
			log.Fatalf("Failed to migrate %T: %v", m, err)
		}
	}

	var count int64
	DB.Model(&Setting{}).Count(&count)
	if count == 0 {
		// New databases get the notification defaults explicitly: SQLite applies
		// column defaults on ADD COLUMN, but the very first INSERT should not
		// depend on them.
		DB.Create(&Setting{
			SiteName:             "Sandwitches",
			LogLevel:             "INFO",
			NotificationsEnabled: true,
			NotifyNewRecipes:     true,
			NotifyNewOrders:      true,
		})
	}
	DB.Model(&Group{}).Where("name = ?", "admin").FirstOrCreate(&Group{Name: "admin"})
	DB.Model(&Group{}).Where("name = ?", "community").FirstOrCreate(&Group{Name: "community"})

	fmt.Println("Database initialized")
}

func Slugify(s string) string {
	s = strings.ToLower(s)
	re := regexp.MustCompile(`[^a-z0-9]+`)
	s = re.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")

	runes := []rune(s)
	if len(runes) > 60 {
		s = string(runes[:60])
	}
	return strings.TrimFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func UniqueSlug(base string, existingID *uint) string {
	slug := Slugify(base)
	if slug == "" {
		slug = "untitled"
	}
	if existingID != nil && *existingID > 0 {
		var count int64
		DB.Model(&Recipe{}).Where("slug = ? AND id != ?", slug, *existingID).Count(&count)
		if count == 0 {
			return slug
		}
	} else {
		var count int64
		DB.Model(&Recipe{}).Where("slug = ?", slug).Count(&count)
		if count == 0 {
			return slug
		}
	}
	for i := 1; i <= 100; i++ {
		candidate := fmt.Sprintf("%s-%d", slug, i)
		var count int64
		query := DB.Model(&Recipe{}).Where("slug = ?", candidate)
		if existingID != nil && *existingID > 0 {
			query = query.Where("id != ?", *existingID)
		}
		query.Count(&count)
		if count == 0 {
			return candidate
		}
	}
	return slug + fmt.Sprintf("-%d", time.Now().Unix())
}

type EmailConfig struct {
	Enabled   bool
	Host      string
	Port      string
	User      string
	Password  string
	FromEmail string
	UseTLS    bool
}

func GetEmailConfig() EmailConfig {
	// DB precedence
	var s Setting
	if DB != nil {
		DB.First(&s)
		if s.SMTPEnabled && s.SMTPHost != "" {
			return EmailConfig{
				Enabled:   true,
				Host:      s.SMTPHost,
				Port:      s.SMTPPort,
				User:      s.SMTPUser,
				Password:  s.SMTPPassword,
				FromEmail: s.SMTPFromEmail,
				UseTLS:    s.SMTPTLS,
			}
		}
	}
	// env fallback
	return EmailConfig{
		Enabled:  os.Getenv("SEND_EMAIL") == "true",
		Host:     os.Getenv("SMTP_HOST"),
		Port:     os.Getenv("SMTP_PORT"),
		User:     os.Getenv("SMTP_USER"),
		Password: os.Getenv("SMTP_PASSWORD"),
		FromEmail: func() string {
			if v := os.Getenv("SMTP_FROM_EMAIL"); v != "" {
				return v
			}
			return "noreply@sandwitches.local"
		}(),
		UseTLS: false,
	}
}

func RecordRecipeHistory(tx *gorm.DB, recipeID uint, changedByID *uint, fieldName, oldValue, newValue string) {
	tx.Create(&RecipeHistory{
		RecipeID:    recipeID,
		ChangedByID: changedByID,
		FieldName:   fieldName,
		OldValue:    oldValue,
		NewValue:    newValue,
		ChangedAt:   time.Now(),
	})
}
