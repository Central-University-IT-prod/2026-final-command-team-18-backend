package db

import (
	"context"
	"errors"
	"island/internal/metrics"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func EnqueueBrandMLJob(ctx context.Context, dbConn *gorm.DB, brandID uint) (MLJob, bool, error) {
	window := ResolveTopicsWindow(time.Now().UTC(), time.Time{}, time.Time{})
	return EnqueueBrandMLJobForWindow(ctx, dbConn, brandID, window)
}

func EnqueueBrandMLJobForWindow(ctx context.Context, dbConn *gorm.DB, brandID uint, window TimeWindow) (MLJob, bool, error) {
	var queued MLJob
	created := false

	err := dbConn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var brand Brand
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").
			First(&brand, brandID).Error; err != nil {
			return err
		}

		err := tx.
			Where("brand_id = ? AND status IN ?", brandID, []MLJobStatus{MLJobStatusQueued, MLJobStatusInProgress}).
			Order("id DESC").
			First(&queued).Error
		if err == nil {
			updates := widenMLJobWindow(queued, window)
			if len(updates) > 0 {
				if err := tx.Model(&MLJob{}).Where("id = ?", queued.ID).Updates(updates).Error; err != nil {
					return err
				}
				if nextFrom, ok := updates["window_from"].(time.Time); ok {
					queued.WindowFrom = &nextFrom
				}
				if nextTo, ok := updates["window_to"].(time.Time); ok {
					queued.WindowTo = &nextTo
				}
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		queued = MLJob{
			BrandID: brandID,
			Status:  MLJobStatusQueued,
		}
		if !window.From.IsZero() {
			from := window.From.UTC()
			queued.WindowFrom = &from
		}
		if !window.To.IsZero() {
			to := window.To.UTC()
			queued.WindowTo = &to
		}
		if err := tx.Create(&queued).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		return MLJob{}, false, err
	}
	if created {
		metrics.AddMLJobsQueueDepth(1)
	}

	return queued, created, nil
}

func widenMLJobWindow(job MLJob, window TimeWindow) map[string]any {
	updates := map[string]any{}

	if !window.From.IsZero() {
		nextFrom := window.From.UTC()
		if job.WindowFrom == nil || job.WindowFrom.IsZero() || nextFrom.Before(job.WindowFrom.UTC()) {
			updates["window_from"] = nextFrom
		}
	}

	if !window.To.IsZero() {
		nextTo := window.To.UTC()
		if job.WindowTo == nil || job.WindowTo.IsZero() || nextTo.After(job.WindowTo.UTC()) {
			updates["window_to"] = nextTo
		}
	}

	return updates
}

func SyncMLQueueDepth(ctx context.Context, dbConn *gorm.DB) error {
	var count int64
	if err := dbConn.WithContext(ctx).
		Model(&MLJob{}).
		Where("status = ?", MLJobStatusQueued).
		Count(&count).Error; err != nil {
		return err
	}

	metrics.SetMLJobsQueueDepth(float64(count))
	return nil
}

func GetLatestBrandMLJob(ctx context.Context, dbConn *gorm.DB, brandID uint) (MLJob, error) {
	var job MLJob
	err := dbConn.WithContext(ctx).
		Where("brand_id = ?", brandID).
		Order("id DESC").
		First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return MLJob{}, nil
	}
	return job, err
}

func TakeNextQueuedMLJob(ctx context.Context, dbConn *gorm.DB) (MLJob, bool, error) {
	var job MLJob
	found := false
	err := dbConn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Where("status = ?", MLJobStatusQueued).
			Order("id ASC").
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Limit(1).
			Find(&job)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		found = true

		now := time.Now().UTC()
		return tx.Model(&MLJob{}).
			Where("id = ?", job.ID).
			Updates(map[string]any{
				"status":     MLJobStatusInProgress,
				"started_at": now,
				"reason":     "",
			}).Error
	})
	if !found {
		return MLJob{}, false, nil
	}
	if err != nil {
		return MLJob{}, false, err
	}
	metrics.AddMLJobsQueueDepth(-1)

	job.Status = MLJobStatusInProgress
	now := time.Now().UTC()
	job.StartedAt = &now
	job.Reason = ""
	return job, true, nil
}

func IsMLJobCancelRequested(ctx context.Context, dbConn *gorm.DB, jobID uint) (bool, error) {
	var job MLJob
	if err := dbConn.WithContext(ctx).Select("cancel_requested").First(&job, jobID).Error; err != nil {
		return false, err
	}
	return job.CancelRequested, nil
}

func MarkMLJobSuccess(ctx context.Context, dbConn *gorm.DB, jobID uint) error {
	now := time.Now().UTC()
	return dbConn.WithContext(ctx).
		Model(&MLJob{}).
		Where("id = ? AND status = ?", jobID, MLJobStatusInProgress).
		Updates(map[string]any{
			"status":      MLJobStatusSuccess,
			"finished_at": now,
			"reason":      "",
		}).Error
}

func MarkMLJobFailure(ctx context.Context, dbConn *gorm.DB, jobID uint, reason string) error {
	now := time.Now().UTC()
	status := MLJobStatusFailed
	if strings.TrimSpace(reason) == "canceled" {
		status = MLJobStatusCanceled
	}

	return dbConn.WithContext(ctx).
		Model(&MLJob{}).
		Where("id = ? AND status = ?", jobID, MLJobStatusInProgress).
		Updates(map[string]any{
			"status":      status,
			"finished_at": now,
			"reason":      strings.TrimSpace(reason),
		}).Error
}

func RequestCancelBrandActiveMLJobs(ctx context.Context, dbConn *gorm.DB, brandID uint) error {
	now := time.Now().UTC()

	return dbConn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		queuedResult := tx.Model(&MLJob{}).
			Where("brand_id = ? AND status = ?", brandID, MLJobStatusQueued).
			Updates(map[string]any{
				"cancel_requested": true,
				"status":           MLJobStatusCanceled,
				"finished_at":      now,
				"reason":           "canceled",
			})
		if queuedResult.Error != nil {
			return queuedResult.Error
		}
		if queuedResult.RowsAffected > 0 {
			metrics.AddMLJobsQueueDepth(-float64(queuedResult.RowsAffected))
		}

		return tx.Model(&MLJob{}).
			Where("brand_id = ? AND status = ?", brandID, MLJobStatusInProgress).
			Updates(map[string]any{
				"cancel_requested": true,
				"status":           MLJobStatusCanceled,
				"finished_at":      now,
				"reason":           "canceled",
			}).Error
	})
}
