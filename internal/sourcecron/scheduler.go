package sourcecron

import (
	"context"
	"errors"
	"island/internal/config"
	"island/internal/db"
	"island/internal/metrics"
	"island/pkg/sourceparser"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Scheduler struct {
	db      *gorm.DB
	catalog sourceparser.Catalog
	client  *http.Client
	wg      sync.WaitGroup
}

func New(dbConn *gorm.DB, catalog sourceparser.Catalog, cfg config.Config) *Scheduler {
	client := &http.Client{
		Timeout: 20 * time.Second,
	}

	return &Scheduler{
		db:      dbConn,
		catalog: catalog,
		client:  client,
	}
}

func (s *Scheduler) Start(ctx context.Context) {
	slog.Info("starting scheduler with catalog soruces", "catalog sources", s.catalog.Sources)
	for _, source := range s.catalog.Sources {
		s.wg.Add(1)
		go s.runSourceLoop(ctx, source)
	}
}

func (s *Scheduler) Wait() {
	s.wg.Wait()
}

func (s *Scheduler) runSourceLoop(ctx context.Context, source sourceparser.CatalogSource) {
	defer s.wg.Done()

	var currentCancel context.CancelFunc
	startRun := func() {
		if currentCancel != nil {
			currentCancel()
		}
		runCtx, cancel := context.WithCancel(ctx)
		currentCancel = cancel
		go s.runOnce(runCtx, source)
	}

	startRun()

	ticker := time.NewTicker(source.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			if currentCancel != nil {
				currentCancel()
			}
			return
		case <-ticker.C:
			slog.Info("starting parse iteration", "source_key", source.Key, "url", source.URL)
			startRun()
		}
	}
}

func (s *Scheduler) runOnce(ctx context.Context, source sourceparser.CatalogSource) {
	startedAt := time.Now()
	result := "success"
	defer func() {
		metrics.ObserveSourceParseRun(source.Key, result, time.Since(startedAt))
	}()

	messages, err := sourceparser.Parse(ctx, s.client, source)
	if err != nil {
		if isExpectedCancel(err) {
			result = "canceled"
			return
		}
		result = "parse_error"
		slog.Error("parse source", "source_key", source.Key, "url", source.URL, "error", err)
		return
	}

	selectedBrands, err := s.loadSubscribedBrands(ctx, source.Key)
	if err != nil {
		if isExpectedCancel(err) {
			result = "canceled"
			return
		}
		result = "load_brands_error"
		slog.Error("load selected brands", "source_key", source.Key, "error", err)
		return
	}

	if err := s.writeMessagesToDB(ctx, s.db, source, selectedBrands, messages); err != nil {
		if isExpectedCancel(err) {
			result = "canceled"
			return
		}
		result = "persist_error"
		slog.Error("persist parsed messages", "source_key", source.Key, "error", err)
		return
	}

	slog.Info(
		"source parsed",
		"source_key", source.Key,
		"url", source.URL,
		"selected_brands", len(selectedBrands),
		"messages", len(messages),
	)
}

func (s *Scheduler) loadSubscribedBrands(ctx context.Context, sourceKey string) ([]db.Brand, error) {
	var brands []db.Brand
	err := s.db.WithContext(ctx).
		Order("id ASC").
		Preload("Keywords", func(tx *gorm.DB) *gorm.DB {
			return tx.Order("id ASC")
		}).
		Find(&brands).Error
	if err != nil {
		return nil, err
	}

	result := make([]db.Brand, 0, len(brands))
	for _, brand := range brands {
		if db.BrandUsesSource(brand.SourceKeys, sourceKey) {
			result = append(result, brand)
		}
	}

	return result, nil
}

func (s *Scheduler) writeMessagesToDB(ctx context.Context, dbConn *gorm.DB, source sourceparser.CatalogSource, selectedBrands []db.Brand, messages []sourceparser.Message) error {
	if len(messages) == 0 {
		return nil
	}

	tx := dbConn.WithContext(ctx)
	brandMatchers := db.CompileBrandMatchers(selectedBrands)
	dirtyBrandIDs := map[uint]struct{}{}
	var dirtyFrom time.Time
	var dirtyTo time.Time
	hasDirtyPublishedAt := false
	hasDirtyWithoutPublishedAt := false
	for _, msg := range messages {
		if err := ctx.Err(); err != nil {
			return err
		}

		matchedBrands := db.MatchingBrandsWithCompiled(brandMatchers, msg.Title, msg.Body)
		entry, updateColumns := buildMessageEntry(source, msg, tx.NowFunc().UTC())

		err := tx.
			Clauses(clause.OnConflict{
				Columns: []clause.Column{
					{Name: "source_key"},
					{Name: "url"},
				},
				DoUpdates: clause.AssignmentColumns(updateColumns),
			}).
			Create(&entry).Error
		if err != nil {
			if isExpectedCancel(err) {
				return err
			}
			slog.Error(
				"save message to database",
				"source_key", source.Key,
				"url", msg.URL,
				"error", err,
			)
			continue
		}

		if err := tx.Where("source_key = ? AND url = ?", source.Key, msg.URL).First(&entry).Error; err != nil {
			if isExpectedCancel(err) {
				return err
			}
			slog.Error(
				"load persisted message",
				"source_key", source.Key,
				"url", msg.URL,
				"error", err,
			)
			continue
		}

		selectedBrandIDs := make([]uint, 0, len(selectedBrands))
		matchedBrandIDs := make([]uint, 0, len(matchedBrands))
		for _, brand := range selectedBrands {
			selectedBrandIDs = append(selectedBrandIDs, brand.ID)
		}
		for _, brand := range matchedBrands {
			matchedBrandIDs = append(matchedBrandIDs, brand.ID)
		}

		currentBrandIDs := make([]uint, 0, len(selectedBrandIDs))
		if len(selectedBrandIDs) > 0 {
			if err := tx.Model(&db.BrandMessage{}).
				Where("message_id = ? AND brand_id IN ?", entry.ID, selectedBrandIDs).
				Pluck("brand_id", &currentBrandIDs).Error; err != nil {
				if isExpectedCancel(err) {
					return err
				}
				slog.Error(
					"load brand/message links",
					"message_id", entry.ID,
					"url", msg.URL,
					"error", err,
				)
				continue
			}
		}

		if len(selectedBrandIDs) > 0 {
			staleLinks := tx.Where("message_id = ? AND brand_id IN ?", entry.ID, selectedBrandIDs)
			if len(matchedBrandIDs) > 0 {
				staleLinks = staleLinks.Where("brand_id NOT IN ?", matchedBrandIDs)
			}
			if err := staleLinks.Delete(&db.BrandMessage{}).Error; err != nil {
				if isExpectedCancel(err) {
					return err
				}
				slog.Error(
					"delete stale brand/message links",
					"message_id", entry.ID,
					"url", msg.URL,
					"error", err,
				)
			}
		}

		for _, brand := range matchedBrands {
			link := db.BrandMessage{
				BrandID:   brand.ID,
				MessageID: entry.ID,
			}
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&link)
			if result.Error != nil {
				if isExpectedCancel(result.Error) {
					return result.Error
				}
				slog.Error(
					"save brand/message link",
					"brand_id", brand.ID,
					"message_id", entry.ID,
					"url", msg.URL,
					"error", result.Error,
				)
				continue
			}
			if result.RowsAffected > 0 {
				dirtyBrandIDs[brand.ID] = struct{}{}
				dirtyFrom, dirtyTo, hasDirtyPublishedAt, hasDirtyWithoutPublishedAt = extendDirtyWindow(dirtyFrom, dirtyTo, hasDirtyPublishedAt, hasDirtyWithoutPublishedAt, entry.PublishedAt)
			}
		}

		for _, brandID := range diffBrandIDs(currentBrandIDs, matchedBrandIDs) {
			dirtyBrandIDs[brandID] = struct{}{}
			dirtyFrom, dirtyTo, hasDirtyPublishedAt, hasDirtyWithoutPublishedAt = extendDirtyWindow(dirtyFrom, dirtyTo, hasDirtyPublishedAt, hasDirtyWithoutPublishedAt, entry.PublishedAt)
		}
	}

	if len(dirtyBrandIDs) == 0 {
		return nil
	}

	brandIDs := make([]uint, 0, len(dirtyBrandIDs))
	for brandID := range dirtyBrandIDs {
		brandIDs = append(brandIDs, brandID)
	}

	if hasDirtyWithoutPublishedAt || !hasDirtyPublishedAt {
		return db.MarkBrandsTopicsDirty(ctx, dbConn, brandIDs)
	}

	return db.MarkBrandsTopicsDirtyWindow(ctx, dbConn, brandIDs, dirtyFrom, dirtyTo)
}

func extendDirtyWindow(currentFrom, currentTo time.Time, hasPublishedAt, hasUnknown bool, publishedAt *time.Time) (time.Time, time.Time, bool, bool) {
	if publishedAt == nil || publishedAt.IsZero() {
		return currentFrom, currentTo, hasPublishedAt, true
	}

	value := publishedAt.UTC()
	if !hasPublishedAt || value.Before(currentFrom) {
		currentFrom = value
	}
	if !hasPublishedAt || value.After(currentTo) {
		currentTo = value
	}

	return currentFrom, currentTo, true, hasUnknown
}

func buildMessageEntry(source sourceparser.CatalogSource, msg sourceparser.Message, _ time.Time) (db.Message, []string) {
	entry := db.Message{
		URL:       msg.URL,
		Title:     msg.Title,
		Body:      msg.Body,
		SourceKey: source.Key,
	}
	updateColumns := []string{"title", "body"}
	if msg.PublishedAt != nil && !msg.PublishedAt.IsZero() {
		publishedAt := msg.PublishedAt.UTC()
		entry.PublishedAt = &publishedAt
		updateColumns = append(updateColumns, "published_at")
	}

	return entry, updateColumns
}

func isExpectedCancel(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func diffBrandIDs(current, next []uint) []uint {
	if len(current) == 0 && len(next) == 0 {
		return nil
	}

	seen := make(map[uint]int, len(current)+len(next))
	for _, brandID := range current {
		seen[brandID]++
	}
	for _, brandID := range next {
		seen[brandID]--
	}

	result := make([]uint, 0, len(seen))
	for brandID, delta := range seen {
		if delta != 0 {
			result = append(result, brandID)
		}
	}

	return result
}
