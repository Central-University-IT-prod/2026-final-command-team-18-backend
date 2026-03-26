package db

import (
	"time"

	"gorm.io/gorm"
)

type UserRole string

type MLJobStatus string

const (
	UserRoleAdmin   UserRole = "admin"
	UserRoleRegular UserRole = "regular"

	MLJobStatusQueued     MLJobStatus = "queued"
	MLJobStatusInProgress MLJobStatus = "in_progress"
	MLJobStatusSuccess    MLJobStatus = "success"
	MLJobStatusFailed     MLJobStatus = "failed"
	MLJobStatusCanceled   MLJobStatus = "canceled"
)

type User struct {
	ID        uint           `gorm:"primaryKey;autoIncrement;type:bigint" json:"id"`
	Name      string         `gorm:"not null;size:100" json:"name"`
	Role      UserRole       `gorm:"type:user_role;not null;default:'regular'" json:"role"`
	Email     string         `gorm:"not null;size:255;uniqueIndex:idx_users_email_active,where:deleted_at IS NULL" json:"email"`
	Password  string         `gorm:"not null" json:"-"`
	Brands    []Brand        `gorm:"foreignKey:UserID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

type Brand struct {
	ID                           uint       `gorm:"primaryKey;autoIncrement;type:bigint" json:"id"`
	UserID                       uint       `gorm:"not null;type:bigint;index" json:"user_id"`
	User                         User       `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Name                         string     `gorm:"not null;size:255;index" json:"name"`
	LogoURL                      *string    `gorm:"type:text" json:"logo_url,omitempty"`
	SourceKeys                   []string   `gorm:"type:jsonb;serializer:json;not null;default:'[]'" json:"source_keys"`
	AlertThreshold               int64      `gorm:"not null;default:0" json:"alert_threshold"`
	AlertsEnabled                bool       `gorm:"not null;default:false" json:"alerts_enabled"`
	LastAlertNotifiedPeriodStart *time.Time `gorm:"index" json:"last_alert_notified_period_start,omitempty"`
	TopicsDirty                  bool       `gorm:"not null;default:true" json:"-"`
	TopicsRefreshing             bool       `gorm:"not null;default:false" json:"-"`
	TopicsRefreshedAt            *time.Time `json:"-"`
	TopicsCoverageFrom           *time.Time `gorm:"index" json:"-"`
	TopicsCoverageTo             *time.Time `gorm:"index" json:"-"`
	TopicsDirtyFrom              *time.Time `gorm:"index" json:"-"`
	TopicsDirtyTo                *time.Time `gorm:"index" json:"-"`
	Keywords                     []Keyword  `gorm:"foreignKey:BrandID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Topics                       []Topic    `gorm:"foreignKey:BrandID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Messages                     []Message  `gorm:"many2many:brand_messages;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
}

type Keyword struct {
	ID      uint   `gorm:"primaryKey;autoIncrement;type:bigint" json:"id"`
	BrandID uint   `gorm:"not null;type:bigint;index;uniqueIndex:idx_keywords_brand_text" json:"brand_id"`
	Brand   Brand  `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Text    string `gorm:"not null;size:255;uniqueIndex:idx_keywords_brand_text" json:"text"`
}

type Message struct {
	ID          uint       `gorm:"primaryKey;autoIncrement;type:bigint" json:"id"`
	URL         string     `gorm:"not null;type:text;uniqueIndex:idx_messages_source_key_url" json:"url"`
	SourceKey   string     `gorm:"not null;default:'';size:100;index;uniqueIndex:idx_messages_source_key_url" json:"source_key"`
	Body        string     `gorm:"not null;type:text" json:"body"`
	Title       string     `gorm:"not null;type:text;index" json:"title"`
	PublishedAt *time.Time `gorm:"index" json:"published_at"`
	Topics      []Topic    `gorm:"many2many:topic_messages;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Brands      []Brand    `gorm:"many2many:brand_messages;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
}

type Topic struct {
	ID       uint      `gorm:"primaryKey;autoIncrement;type:bigint" json:"id"`
	BrandID  uint      `gorm:"not null;type:bigint;index;uniqueIndex:idx_topics_brand_name" json:"brand_id"`
	Brand    Brand     `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Name     string    `gorm:"not null;size:255;uniqueIndex:idx_topics_brand_name" json:"name"`
	Score    int64     `gorm:"not null;default:0;index" json:"score"`
	Messages []Message `gorm:"many2many:topic_messages;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
}

type BrandMessage struct {
	BrandID   uint      `gorm:"primaryKey;type:bigint;index" json:"brand_id"`
	MessageID uint      `gorm:"primaryKey;type:bigint;index" json:"message_id"`
	Score     float64   `gorm:"not null;default:0" json:"score"`
	Brand     Brand     `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Message   Message   `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

type TopicMessage struct {
	TopicID   uint      `gorm:"primaryKey;type:bigint;index" json:"topic_id"`
	MessageID uint      `gorm:"primaryKey;type:bigint;index" json:"message_id"`
	Topic     Topic     `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Message   Message   `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

type MLJob struct {
	ID              uint        `gorm:"primaryKey;autoIncrement;type:bigint" json:"id"`
	BrandID         uint        `gorm:"not null;type:bigint;index" json:"brand_id"`
	Brand           Brand       `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"-"`
	Status          MLJobStatus `gorm:"not null;size:20;index" json:"status"`
	Reason          string      `gorm:"type:text;not null;default:''" json:"reason"`
	CancelRequested bool        `gorm:"not null;default:false;index" json:"-"`
	WindowFrom      *time.Time  `gorm:"index" json:"window_from,omitempty"`
	WindowTo        *time.Time  `gorm:"index" json:"window_to,omitempty"`
	CreatedAt       time.Time   `json:"created_at"`
	StartedAt       *time.Time  `json:"started_at"`
	FinishedAt      *time.Time  `json:"finished_at"`
}
