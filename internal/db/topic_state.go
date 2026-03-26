package db

import (
	"context"
	"time"

	"gorm.io/gorm"
)

const DefaultTopicsWindow = 24 * time.Hour

type TimeWindow struct {
	From time.Time
	To   time.Time
}

func ResolveTopicsWindow(now time.Time, from, to time.Time) TimeWindow {
	now = now.UTC()
	if from.IsZero() && to.IsZero() {
		return TimeWindow{
			From: now.Add(-DefaultTopicsWindow),
			To:   now,
		}
	}

	if to.IsZero() {
		to = now
	}

	return TimeWindow{
		From: from.UTC(),
		To:   to.UTC(),
	}
}

func ExpandTopicsWindow(base TimeWindow, coverageFrom, coverageTo *time.Time) TimeWindow {
	if coverageFrom != nil && !coverageFrom.IsZero() && (base.From.IsZero() || coverageFrom.UTC().Before(base.From)) {
		base.From = coverageFrom.UTC()
	}
	if coverageTo != nil && !coverageTo.IsZero() && (base.To.IsZero() || coverageTo.UTC().After(base.To)) {
		base.To = coverageTo.UTC()
	}

	return base
}

func WindowsOverlap(leftFrom, leftTo, rightFrom, rightTo time.Time) bool {
	if leftFrom.IsZero() || leftTo.IsZero() || rightFrom.IsZero() || rightTo.IsZero() {
		return true
	}

	return !leftTo.Before(rightFrom) && !rightTo.Before(leftFrom)
}

func MarkBrandTopicsDirty(ctx context.Context, dbConn *gorm.DB, brandID uint) error {
	return MarkBrandsTopicsDirty(ctx, dbConn, []uint{brandID})
}

func MarkBrandsTopicsDirty(ctx context.Context, dbConn *gorm.DB, brandIDs []uint) error {
	if len(brandIDs) == 0 {
		return nil
	}

	return dbConn.WithContext(ctx).
		Model(&Brand{}).
		Where("id IN ?", brandIDs).
		Updates(map[string]any{
			"topics_dirty":      true,
			"topics_refreshing": false,
			"topics_dirty_from": nil,
			"topics_dirty_to":   nil,
		}).Error
}

func MarkBrandsTopicsDirtyWindow(ctx context.Context, dbConn *gorm.DB, brandIDs []uint, dirtyFrom, dirtyTo time.Time) error {
	if len(brandIDs) == 0 {
		return nil
	}
	if dirtyFrom.IsZero() || dirtyTo.IsZero() {
		return MarkBrandsTopicsDirty(ctx, dbConn, brandIDs)
	}

	dirtyFrom = dirtyFrom.UTC()
	dirtyTo = dirtyTo.UTC()

	return dbConn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var brands []Brand
		if err := tx.
			Select("id", "topics_dirty_from", "topics_dirty_to").
			Where("id IN ?", brandIDs).
			Find(&brands).Error; err != nil {
			return err
		}

		for _, brand := range brands {
			updates := map[string]any{
				"topics_dirty":      true,
				"topics_refreshing": false,
			}

			nextFrom := dirtyFrom
			if brand.TopicsDirtyFrom != nil && !brand.TopicsDirtyFrom.IsZero() && brand.TopicsDirtyFrom.UTC().Before(nextFrom) {
				nextFrom = brand.TopicsDirtyFrom.UTC()
			}

			nextTo := dirtyTo
			if brand.TopicsDirtyTo != nil && !brand.TopicsDirtyTo.IsZero() && brand.TopicsDirtyTo.UTC().After(nextTo) {
				nextTo = brand.TopicsDirtyTo.UTC()
			}

			updates["topics_dirty_from"] = nextFrom
			updates["topics_dirty_to"] = nextTo

			if err := tx.Model(&Brand{}).Where("id = ?", brand.ID).Updates(updates).Error; err != nil {
				return err
			}
		}

		return nil
	})
}

func MarkBrandTopicsRefreshing(ctx context.Context, dbConn *gorm.DB, brandID uint, refreshing bool) error {
	return dbConn.WithContext(ctx).
		Model(&Brand{}).
		Where("id = ?", brandID).
		Update("topics_refreshing", refreshing).Error
}

func TryMarkBrandTopicsRefreshing(ctx context.Context, dbConn *gorm.DB, brandID uint) (bool, error) {
	result := dbConn.WithContext(ctx).
		Model(&Brand{}).
		Where("id = ? AND topics_refreshing = ?", brandID, false).
		Updates(map[string]any{
			"topics_refreshing": true,
		})
	if result.Error != nil {
		return false, result.Error
	}

	return result.RowsAffected == 1, nil
}

func MarkBrandTopicsClean(tx *gorm.DB, brandID uint, refreshedAt time.Time, window TimeWindow) error {
	refreshedAt = refreshedAt.UTC()
	updates := map[string]any{
		"topics_dirty":        false,
		"topics_refreshing":   false,
		"topics_refreshed_at": refreshedAt,
		"topics_dirty_from":   nil,
		"topics_dirty_to":     nil,
	}

	if !window.From.IsZero() {
		updates["topics_coverage_from"] = window.From.UTC()
	}
	if !window.To.IsZero() {
		updates["topics_coverage_to"] = window.To.UTC()
	}

	return tx.Model(&Brand{}).
		Where("id = ?", brandID).
		Updates(updates).Error
}
