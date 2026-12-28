package database

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Setting is a singleton model (only one row).
type Setting struct {
	ID                uint   `gorm:"primaryKey"`
	SiteName          string `gorm:"size:255;default:Sandwitches"`
	SiteDescription   string
	Email             string
	AIConnectionPoint string
	AIModel           string
	AIAPIKey          string
	LogLevel          string `gorm:"size:10;default:INFO"`
	GotifyURL         string
	GotifyToken       string
	OTelEndpoint      string `gorm:"size:255"`
	OTelEnabled       bool   `gorm:"default:false"`
	SMTPEnabled       bool   `gorm:"default:false"`
	SMTPHost          string `gorm:"size:255"`
	SMTPPort          string `gorm:"size:10"`
	SMTPUser          string `gorm:"size:255"`
	SMTPPassword      string `gorm:"size:255"`
	SMTPFromEmail     string `gorm:"size:255"`
	SMTPTLS           bool   `gorm:"default:false"`
	// Notification delivery switches. NotificationsEnabled is the master switch;
	// the two category flags decide which events are delivered.
	NotificationsEnabled  bool   `gorm:"not null;default:true"`
	NotifyNewRecipes      bool   `gorm:"not null;default:true"`
	NotifyNewOrders       bool   `gorm:"not null;default:true"`
	FCMEnabled            bool   `gorm:"not null;default:false"`
	FCMProjectID          string `gorm:"size:255"`
	FCMServiceAccountJSON string `gorm:"type:text"`
}

func (Setting) TableName() string { return "settings" }

type User struct {
	ID          uint   `gorm:"primaryKey"`
	Username    string `gorm:"size:150;uniqueIndex;not null"`
	Email       string `gorm:"size:254"`
	Password    string `gorm:"size:128;not null"`
	FirstName   string `gorm:"size:150"`
	LastName    string `gorm:"size:150"`
	Avatar      string
	Bio         string
	Language    string `gorm:"size:10;default:en"`
	Theme       string `gorm:"size:10;default:light"`
	IsStaff     bool   `gorm:"default:false"`
	IsActive    bool   `gorm:"default:true"`
	IsSuperuser bool   `gorm:"default:false"`
	// IsDemo marks the shared public demo account. It can never be deleted and
	// is never given admin rights.
	IsDemo bool `gorm:"default:false"`
	// AcceptedTermsAt records when the user accepted the terms and privacy
	// policy. Nil means the account predates the consent requirement.
	AcceptedTermsAt *time.Time
	// AnalyticsOptOut suppresses the optional Umami page-view script for this
	// user. Analytics is cookieless and self-hosted, but objection is still a
	// GDPR right.
	AnalyticsOptOut bool   `gorm:"default:false"`
	OIDCSub         string `gorm:"column:oidc_sub;size:255;uniqueIndex:idx_users_oidc_sub,where:oidc_sub <> ''"`
	// SessionVersion is copied into the signed session cookie at sign-in and
	// compared on every authenticated request. Because the browser holds all
	// session state, bumping it is the only way to invalidate cookies already
	// issued for this account (password change, account deletion).
	SessionVersion int `gorm:"default:1"`
	// Per-user notification preferences. New recipes are on by default; order
	// notifications are opt-in because they are only meaningful to buyers.
	NotifyNewRecipes bool `gorm:"not null;default:true"`
	NotifyNewOrders  bool `gorm:"not null;default:false"`
	NotifyWeb        bool `gorm:"not null;default:true"`
	NotifyPush       bool `gorm:"not null;default:true"`
	DateJoined       time.Time
	LastLogin        *time.Time
	Favorites        []Recipe   `gorm:"many2many:user_favorites;"`
	Recipes          []Recipe   `gorm:"foreignKey:UploadedByID"`
	Orders           []Order    `gorm:"foreignKey:UserID"`
	Ratings          []Rating   `gorm:"foreignKey:UserID"`
	CartItems        []CartItem `gorm:"foreignKey:UserID"`
}

// APIToken is a personal bearer token for the MCP endpoint. Only the SHA-256
// hash of the token is stored; the raw value is returned once at creation.
// Scopes are comma-separated: read, write and staff. A staff scope only grants
// staff capabilities while the owning user is still an active staff member.
type APIToken struct {
	ID         uint   `gorm:"primaryKey"`
	UserID     uint   `gorm:"index;not null"`
	Name       string `gorm:"size:150;not null;default:''"`
	TokenHash  string `gorm:"size:64;uniqueIndex;not null"`
	Scopes     string `gorm:"size:100;not null;default:read"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

func (APIToken) TableName() string { return "api_tokens" }

// DeviceToken is an FCM registration token belonging to a user. A token is
// globally unique: the same physical install can only map to one account, so
// re-registering reassigns the row instead of creating a duplicate.
type DeviceToken struct {
	ID         uint   `gorm:"primaryKey"`
	UserID     uint   `gorm:"index;not null"`
	Token      string `gorm:"uniqueIndex;not null"`
	Platform   string `gorm:"size:20;not null;default:android"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
	LastSeenAt time.Time
}

type Group struct {
	ID    uint   `gorm:"primaryKey"`
	Name  string `gorm:"size:150;uniqueIndex"`
	Users []User `gorm:"many2many:user_groups;"`
}

// PasswordResetToken is a single-use token for resetting a password. Only the
// SHA-256 hash of the token is stored; the raw token is emailed to the user in
// the reset link.
type PasswordResetToken struct {
	ID        uint `gorm:"primaryKey"`
	UserID    uint `gorm:"index"`
	User      User
	TokenHash string `gorm:"size:64;uniqueIndex"`
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
}

// MobileAuthCode is a short-lived, single-use code that hands a completed OIDC
// login in the system browser back to the mobile app. Only the SHA-256 hash of
// the code is stored. The app exchanges it for a normal session cookie.
type MobileAuthCode struct {
	ID        uint   `gorm:"primaryKey"`
	UserID    uint   `gorm:"index;not null"`
	CodeHash  string `gorm:"size:64;uniqueIndex;not null"`
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
}

// DeviceAuthorization is a pending 6-character device pairing request. Only
// the SHA-256 hashes of the wire device code and the normalized user code are
// stored; the raw values are never persisted or logged.
type DeviceAuthorization struct {
	DeviceCodeHash string `gorm:"primaryKey;size:64"`
	UserCodeHash   string `gorm:"size:64;uniqueIndex;not null"`
	DeviceName     string `gorm:"size:200;not null;default:''"`
	IP             string `gorm:"size:100;not null;default:''"`
	CreatedAt      int64  `gorm:"not null"`
	ExpiresAt      int64  `gorm:"not null;index"`
	LastPolledAt   *int64
	UserID         *uint
	ApprovedAt     *int64
	DeniedAt       *int64
	ConsumedAt     *int64
}

func (DeviceAuthorization) TableName() string { return "device_authorizations" }

type Tag struct {
	ID   uint   `gorm:"primaryKey"`
	Name string `gorm:"size:50;uniqueIndex;not null"`
	Slug string `gorm:"size:60;uniqueIndex"`
}

func (t *Tag) BeforeSave(tx *gorm.DB) error {
	if t.Slug == "" {
		t.Slug = Slugify(t.Name)
	}
	return nil
}

type Recipe struct {
	ID               uint   `gorm:"primaryKey"`
	Title            string `gorm:"size:255;uniqueIndex;not null"`
	Slug             string `gorm:"size:255;uniqueIndex"`
	Description      string
	Ingredients      string
	Instructions     string
	Servings         int      `gorm:"default:1"`
	Price            *float64 `gorm:"type:decimal(6,2)"`
	UploadedByID     *uint
	UploadedBy       *User `gorm:"foreignKey:UploadedByID"`
	Image            string
	ImageThumbnail   string
	ImageSmall       string
	ImageMedium      string
	ImageLarge       string
	IsHighlighted    bool `gorm:"default:false"`
	IsApproved       bool `gorm:"default:false"`
	MaxDailyOrders   *int
	DailyOrdersCount int `gorm:"default:0"`
	PrepTime         *int
	CookTime         *int
	Calories         *int
	Tags             []Tag    `gorm:"many2many:recipe_tags;"`
	FavoritedBy      []User   `gorm:"many2many:user_favorites;"`
	Ratings          []Rating `gorm:"foreignKey:RecipeID"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (r *Recipe) BeforeSave(tx *gorm.DB) error {
	if r.Slug == "" {
		slug := Slugify(r.Title)
		if slug == "" {
			slug = "untitled"
		}
		var count int64
		tx.Model(&Recipe{}).Where("slug = ?", slug).Count(&count)
		if count > 0 {
			for i := 1; i <= 100; i++ {
				candidate := slug + "-" + strings.ReplaceAll(strings.SplitN(time.Now().String(), " ", 2)[0], ":", "") + fmt.Sprintf("-%d", i)
				tx.Model(&Recipe{}).Where("slug = ?", candidate).Count(&count)
				if count == 0 {
					slug = candidate
					break
				}
			}
		}
		r.Slug = slug
	}
	return nil
}

type Rating struct {
	ID        uint `gorm:"primaryKey"`
	RecipeID  uint `gorm:"uniqueIndex:idx_recipe_user"`
	Recipe    Recipe
	UserID    uint `gorm:"uniqueIndex:idx_recipe_user"`
	User      User
	Score     float64 `gorm:"type:real"`
	Comment   string
	Image     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Order struct {
	ID            uint `gorm:"primaryKey"`
	UserID        uint
	User          User
	Status        string      `gorm:"size:20;default:PENDING"`
	Completed     bool        `gorm:"default:false"`
	TotalPrice    float64     `gorm:"type:decimal(6,2);default:0"`
	TrackingToken string      `gorm:"type:uuid;uniqueIndex;not null"`
	Items         []OrderItem `gorm:"foreignKey:OrderID"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (o *Order) BeforeCreate(tx *gorm.DB) error {
	if o.TrackingToken == "" {
		o.TrackingToken = uuid.New().String()
	}
	return nil
}

type OrderItem struct {
	ID       uint `gorm:"primaryKey"`
	OrderID  uint
	Order    Order
	RecipeID uint
	Recipe   Recipe
	Quantity int     `gorm:"default:1"`
	Price    float64 `gorm:"type:decimal(6,2)"`
}

type CartItem struct {
	ID        uint `gorm:"primaryKey"`
	UserID    uint `gorm:"uniqueIndex:idx_cart_user_recipe"`
	User      User
	RecipeID  uint `gorm:"uniqueIndex:idx_cart_user_recipe"`
	Recipe    Recipe
	Quantity  int `gorm:"default:1"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (ci CartItem) TotalPrice() float64 {
	if ci.Recipe.Price != nil {
		return *ci.Recipe.Price * float64(ci.Quantity)
	}
	return 0
}

type RecipeHistory struct {
	ID          uint `gorm:"primaryKey"`
	RecipeID    uint
	ChangedByID *uint
	FieldName   string
	OldValue    string
	NewValue    string
	ChangedAt   time.Time
}

// AuditLog is one append-only entry in the account and operation audit trail.
// Actor fields are snapshots so entries stay meaningful after an account is
// renamed or deleted. Metadata is a JSON object of allow-listed safe fields;
// secrets are never stored.
type AuditLog struct {
	ID            uint      `gorm:"primaryKey"`
	CreatedAt     time.Time `gorm:"index;not null"`
	ActorType     string    `gorm:"size:30;not null;default:''"`
	ActorID       uint      `gorm:"index"`
	ActorUsername string    `gorm:"size:150;index"`
	ActorRole     string    `gorm:"size:30"`
	AuthMethod    string    `gorm:"size:30"`
	IP            string    `gorm:"size:100;index"`
	UserAgent     string    `gorm:"size:512"`
	Action        string    `gorm:"size:120;not null;index"`
	EntityType    string    `gorm:"size:60;index:idx_audit_entity,priority:1"`
	EntityID      string    `gorm:"size:64;index:idx_audit_entity,priority:2"`
	Summary       string    `gorm:"type:text"`
	Metadata      string    `gorm:"type:text"`
	Outcome       string    `gorm:"size:20;not null;default:success;index"`
	HTTPStatus    int
}

func (AuditLog) TableName() string { return "audit_logs" }

func HashedFilename(original string) (string, error) {
	ext := filepath.Ext(original)
	hash := sha256.Sum256([]byte(original + time.Now().String()))
	return "recipes/" + hex.EncodeToString(hash[:16]) + ext, nil
}

func init() {
	_ = io.Discard
}
