package db

import (
	"gorm.io/gorm"
)

type brandQueryOption func(*gorm.DB) *gorm.DB

func WithBrandKeywords(tx *gorm.DB) *gorm.DB {
	return tx.Preload("Keywords", func(tx *gorm.DB) *gorm.DB {
		return tx.Order("id ASC")
	})
}

func LoadBrandForUser(gormDB *gorm.DB, userID, brandID uint, options ...brandQueryOption) (Brand, error) {
	query := gormDB.Where("user_id = ? AND id = ?", userID, brandID)
	for _, option := range options {
		query = option(query)
	}

	var brand Brand
	err := query.First(&brand).Error
	return brand, err
}

func LoadTopicForBrand(gormDB *gorm.DB, brandID, topicID uint) (Topic, error) {
	var topic Topic
	err := gormDB.Where("id = ? AND brand_id = ?", topicID, brandID).First(&topic).Error
	return topic, err
}
