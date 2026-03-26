package db

import (
	"fmt"
	"log/slog"
	"time"

	"island/internal/config"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const (
	maxOpenConns    = 25
	maxIdleConns    = 10
	connMaxLifetime = 30 * time.Minute
	connMaxIdleTime = 5 * time.Minute
)

func Connect(cfg config.Config) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.Open(cfg.DB.DSN), &gorm.Config{
		NowFunc: func() time.Time {
			return time.Now().UTC()
		},
		PrepareStmt:    true,
		TranslateError: true,
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get underlying sql.DB: %w", err)
	}

	sqlDB.SetMaxOpenConns(maxOpenConns)
	sqlDB.SetMaxIdleConns(maxIdleConns)
	sqlDB.SetConnMaxLifetime(connMaxLifetime)
	sqlDB.SetConnMaxIdleTime(connMaxIdleTime)

	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}

	if err := migrate(db); err != nil {
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	slog.Info("database connected and migrated")
	return db, nil
}

func ensureEnumsExist(db *gorm.DB) error {
	return db.Exec(`
		DO $$
			BEGIN
				IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'user_role') THEN
					CREATE TYPE user_role AS ENUM (
						'regular',
						'admin'
					);
				END IF;
			END
		$$;
	`).Error
}

func migrate(db *gorm.DB) error {
	if err := ensureEnumsExist(db); err != nil {
		return err
	}

	if err := db.SetupJoinTable(&Brand{}, "Messages", &BrandMessage{}); err != nil {
		return fmt.Errorf("setup brand/messages join table: %w", err)
	}

	if err := db.SetupJoinTable(&Message{}, "Brands", &BrandMessage{}); err != nil {
		return fmt.Errorf("setup message/brands join table: %w", err)
	}

	if err := db.SetupJoinTable(&Topic{}, "Messages", &TopicMessage{}); err != nil {
		return fmt.Errorf("setup topic/messages join table: %w", err)
	}

	if err := db.SetupJoinTable(&Message{}, "Topics", &TopicMessage{}); err != nil {
		return fmt.Errorf("setup message/topics join table: %w", err)
	}

	err := db.AutoMigrate(
		&User{},
		&Brand{},
		&Keyword{},
		&Message{},
		&Topic{},
		&BrandMessage{},
		&TopicMessage{},
		&MLJob{},
	)
	if err != nil {
		return err
	}

	return ensureTopicIndexes(db)
}

func ensureTopicIndexes(db *gorm.DB) error {
	migrator := db.Migrator()

	if !migrator.HasIndex(&Topic{}, "idx_topics_brand_name") {
		if err := migrator.CreateIndex(&Topic{}, "idx_topics_brand_name"); err != nil {
			return fmt.Errorf("create topics name index: %w", err)
		}
	}

	return nil
}
