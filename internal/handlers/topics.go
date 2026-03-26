package handlers

import (
	"context"
	"errors"
	"fmt"
	"island/internal/auth"
	"island/internal/config"
	"island/internal/db"
	"island/internal/metrics"
	"island/pkg/schemas"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TopicsHandler struct {
	db           *gorm.DB
	mlBaseURL    string
	mlHTTPClient *http.Client

	mu            sync.Mutex
	activeCancels map[uint]context.CancelFunc
}

func NewTopicsHandler(cfg config.Config, dbConn *gorm.DB) *TopicsHandler {
	handler := &TopicsHandler{
		db:            dbConn,
		mlBaseURL:     normalizeMLBaseURL(cfg.MlServerAddress),
		mlHTTPClient:  &http.Client{Timeout: 90 * time.Second},
		activeCancels: map[uint]context.CancelFunc{},
	}

	if err := db.SyncMLQueueDepth(context.Background(), dbConn); err != nil {
		slog.Error("error syncing ml queue depth metric", "error", err)
	}

	go handler.runMLWorker(context.Background())

	return handler
}

// ListBrandTopics godoc
// @Summary List brand topics
// @Description Returns persisted topics for a brand and triggers an asynchronous refresh when the brand topic data is marked dirty
// @Tags topics
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Param q query string false "Search topic-linked messages by title or body"
// @Param from query string false "Interval start"
// @Param to query string false "Interval end"
// @Success 200 {object} schemas.Response{result=schemas.ListBrandTopicsResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId}/topics [get]
func (h *TopicsHandler) ListBrandTopics(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	searchQuery := strings.TrimSpace(c.Query("q"))
	from, to, ok := parseIntervalQuery(c)
	if !ok {
		return
	}
	requestedWindow := db.ResolveTopicsWindow(time.Now().UTC(), from, to)

	brand, err := db.LoadBrandForUser(h.db, user.ID, brandID, db.WithBrandKeywords)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}

		slog.Error("error finding brand", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	refreshing, err := h.ensureBrandTopicsRefresh(c.Request.Context(), brand, requestedWindow)
	if err != nil {
		slog.Error("error scheduling brand topics refresh", "brand_id", brand.ID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	mlStatus, err := h.loadBrandMLStatus(c.Request.Context(), brand.ID)
	if err != nil {
		slog.Error("error loading ml status", "brand_id", brand.ID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	refreshing = mlStatus.State == string(db.MLJobStatusInProgress)

	topics, err := h.listPersistedBrandTopics(c.Request.Context(), brand.ID, searchQuery, requestedWindow.From, requestedWindow.To)
	if err != nil {
		slog.Error("error loading persisted topics", "brand_id", brand.ID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	notifications, err := h.listTriggeredAlertNotifications(c.Request.Context(), brand.ID, time.Now().UTC())
	if err != nil {
		slog.Error("error loading alert notifications", "brand_id", brand.ID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.ListBrandTopicsResponse{
		BrandID:       brand.ID,
		Topics:        topics,
		Notifications: notifications,
		Refreshing:    refreshing,
		MLStatus:      mlStatus,
	})
}

// RestartBrandTopics godoc
// @Summary Restart brand topics refresh
// @Description Cancels active queued/running ML jobs for a brand and enqueues a new one
// @Tags topics
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Success 200 {object} schemas.Response{result=schemas.MLStatusResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId}/topics/restart [post]
func (h *TopicsHandler) RestartBrandTopics(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	if _, err := db.LoadBrandForUser(h.db, user.ID, brandID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}

		slog.Error("error finding brand", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	h.cancelActiveBrandJob(brandID)
	if err := db.RequestCancelBrandActiveMLJobs(c.Request.Context(), h.db, brandID); err != nil {
		slog.Error("error canceling active ml jobs", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	if err := db.MarkBrandTopicsDirty(c.Request.Context(), h.db, brandID); err != nil {
		slog.Error("error marking brand topics dirty", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	window := db.ResolveTopicsWindow(time.Now().UTC(), time.Time{}, time.Time{})
	if _, err := h.startBrandRefreshPipeline(c.Request.Context(), brandID, "manual_restart", window); err != nil {
		slog.Error("error starting brand refresh pipeline", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	status, err := h.loadBrandMLStatus(c.Request.Context(), brandID)
	if err != nil {
		slog.Error("error loading ml status", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, status)
}

func (h *TopicsHandler) ensureBrandTopicsRefresh(ctx context.Context, brand db.Brand, requestedWindow db.TimeWindow) (bool, error) {
	if brand.TopicsRefreshing {
		return true, nil
	}

	if !shouldRefreshBrandTopics(brand, requestedWindow) {
		return false, nil
	}

	refreshWindow := buildBrandTopicsRefreshWindow(brand, requestedWindow)
	refreshing, err := h.startBrandRefreshPipeline(ctx, brand.ID, "dirty", refreshWindow)
	if err != nil {
		return false, err
	}

	return refreshing, nil
}

func shouldRefreshBrandTopics(brand db.Brand, requestedWindow db.TimeWindow) bool {
	if brand.TopicsCoverageFrom == nil || brand.TopicsCoverageTo == nil || brand.TopicsCoverageFrom.IsZero() || brand.TopicsCoverageTo.IsZero() {
		return brand.TopicsDirty
	}

	coverageFrom := brand.TopicsCoverageFrom.UTC()
	coverageTo := brand.TopicsCoverageTo.UTC()
	if requestedWindow.From.Before(coverageFrom) || requestedWindow.To.After(coverageTo) {
		return true
	}

	if !brand.TopicsDirty {
		return false
	}
	if brand.TopicsDirtyFrom == nil || brand.TopicsDirtyTo == nil || brand.TopicsDirtyFrom.IsZero() || brand.TopicsDirtyTo.IsZero() {
		return true
	}

	refreshWindow := buildBrandTopicsRefreshWindow(brand, requestedWindow)
	return db.WindowsOverlap(brand.TopicsDirtyFrom.UTC(), brand.TopicsDirtyTo.UTC(), refreshWindow.From, refreshWindow.To)
}

func buildBrandTopicsRefreshWindow(brand db.Brand, requestedWindow db.TimeWindow) db.TimeWindow {
	return db.ExpandTopicsWindow(requestedWindow, brand.TopicsCoverageFrom, brand.TopicsCoverageTo)
}

func (h *TopicsHandler) loadBrandMLStatus(ctx context.Context, brandID uint) (schemas.MLStatusResponse, error) {
	job, err := db.GetLatestBrandMLJob(ctx, h.db, brandID)
	if err != nil {
		return schemas.MLStatusResponse{}, err
	}
	if job.ID == 0 {
		var brand db.Brand
		if err := h.db.WithContext(ctx).
			Select("topics_refreshing").
			Where("id = ?", brandID).
			First(&brand).Error; err != nil {
			return schemas.MLStatusResponse{}, err
		}

		if brand.TopicsRefreshing {
			return schemas.MLStatusResponse{State: string(db.MLJobStatusInProgress), Reason: "syncing_messages"}, nil
		}

		return schemas.MLStatusResponse{State: "idle"}, nil
	}

	status := schemas.MLStatusResponse{
		JobID:      job.ID,
		State:      string(job.Status),
		Reason:     job.Reason,
		StartedAt:  job.StartedAt,
		FinishedAt: job.FinishedAt,
	}

	if job.Status == db.MLJobStatusQueued {
		status.State = string(db.MLJobStatusInProgress)
	}
	if job.Status == db.MLJobStatusCanceled {
		status.State = string(db.MLJobStatusFailed)
	}

	return status, nil
}

func (h *TopicsHandler) runMLWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		job, found, err := db.TakeNextQueuedMLJob(ctx, h.db)
		if err != nil {
			slog.Error("error taking ml job", "error", err)
			time.Sleep(1 * time.Second)
			continue
		}
		if !found {
			time.Sleep(300 * time.Millisecond)
			continue
		}

		h.runMLJob(ctx, job)
	}
}

func (h *TopicsHandler) runMLJob(rootCtx context.Context, job db.MLJob) {
	runStartedAt := time.Now()
	result := "success"
	reasonClass := "none"
	defer func() {
		metrics.ObserveMLJobRunDuration(time.Since(runStartedAt), result, reasonClass)
		if result != "success" {
			_ = db.MarkBrandTopicsRefreshing(context.Background(), h.db, job.BrandID, false)
		}
	}()

	jobCtx, cancel := context.WithTimeout(rootCtx, 2*time.Minute)
	h.registerActiveCancel(job.BrandID, cancel)
	defer func() {
		h.unregisterActiveCancel(job.BrandID)
		cancel()
	}()

	cancelRequested, err := db.IsMLJobCancelRequested(jobCtx, h.db, job.ID)
	if err != nil {
		slog.Error("error reading ml job cancel state", "job_id", job.ID, "error", err)
		_ = db.MarkMLJobFailure(context.Background(), h.db, job.ID, "failed to read cancel state")
		return
	}
	if cancelRequested {
		result = "canceled"
		reasonClass = "canceled"
		_ = db.MarkMLJobFailure(context.Background(), h.db, job.ID, "canceled")
		return
	}
	if job.StartedAt != nil {
		wait := job.StartedAt.Sub(job.CreatedAt)
		if wait >= 0 {
			metrics.ObserveMLJobQueueWait(wait)
		}
	}

	brand, err := h.loadBrandForML(jobCtx, job.BrandID)
	if err != nil {
		result = "failed"
		reasonClass = "load_brand"
		slog.Error("error loading brand for ml job", "job_id", job.ID, "brand_id", job.BrandID, "error", err)
		_ = db.MarkMLJobFailure(context.Background(), h.db, job.ID, "failed to load brand")
		return
	}

	window := db.ResolveTopicsWindow(time.Now().UTC(), time.Time{}, time.Time{})
	if job.WindowFrom != nil || job.WindowTo != nil {
		window = db.TimeWindow{}
		if job.WindowFrom != nil {
			window.From = job.WindowFrom.UTC()
		}
		if job.WindowTo != nil {
			window.To = job.WindowTo.UTC()
		}
	}

	brandMessages, err := h.loadBrandMessages(jobCtx, brand.ID, window)
	if err != nil {
		result = "failed"
		reasonClass = "load_brand_messages"
		slog.Error("error loading brand messages for ml job", "job_id", job.ID, "brand_id", brand.ID, "error", err)
		_ = db.MarkMLJobFailure(context.Background(), h.db, job.ID, "failed to load brand messages")
		return
	}

	inferResult, err := h.inferBrandTopics(jobCtx, brand, brandMessages)
	if err != nil {
		result = "failed"
		reason := err.Error()
		if errors.Is(err, context.Canceled) {
			result = "canceled"
			reasonClass = "canceled"
			reason = "canceled"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			reasonClass = "ml_timeout"
			reason = "ml request timeout"
		}
		if reasonClass == "none" {
			reasonClass = "ml_infer"
		}
		slog.Error("error inferring brand topics", "job_id", job.ID, "brand_id", brand.ID, "error", err)
		_ = db.MarkMLJobFailure(context.Background(), h.db, job.ID, reason)
		_ = db.MarkBrandTopicsRefreshing(context.Background(), h.db, brand.ID, false)
		return
	}

	cancelRequested, err = db.IsMLJobCancelRequested(jobCtx, h.db, job.ID)
	if err != nil {
		result = "failed"
		reasonClass = "cancel_check"
		slog.Error("error reading ml job cancel state after infer", "job_id", job.ID, "error", err)
		_ = db.MarkMLJobFailure(context.Background(), h.db, job.ID, "failed to read cancel state")
		return
	}
	if cancelRequested {
		result = "canceled"
		reasonClass = "canceled"
		_ = db.MarkMLJobFailure(context.Background(), h.db, job.ID, "canceled")
		return
	}

	if _, err := h.replaceBrandTopics(jobCtx, brand.ID, brandMessages, inferResult.Topics, inferResult.Mentions, time.Now().UTC(), window); err != nil {
		result = "failed"
		reasonClass = "persist_topics"
		slog.Error("error persisting refreshed topics", "job_id", job.ID, "brand_id", brand.ID, "error", err)
		_ = db.MarkMLJobFailure(context.Background(), h.db, job.ID, "failed to persist topics")
		_ = db.MarkBrandTopicsRefreshing(context.Background(), h.db, brand.ID, false)
		return
	}

	if err := db.MarkMLJobSuccess(context.Background(), h.db, job.ID); err != nil {
		slog.Error("error marking ml job success", "job_id", job.ID, "error", err)
	}
}

func (h *TopicsHandler) registerActiveCancel(brandID uint, cancel context.CancelFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.activeCancels[brandID] = cancel
}

func (h *TopicsHandler) unregisterActiveCancel(brandID uint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.activeCancels, brandID)
}

func (h *TopicsHandler) cancelActiveBrandJob(brandID uint) {
	h.mu.Lock()
	cancel, ok := h.activeCancels[brandID]
	h.mu.Unlock()
	if ok {
		cancel()
	}
}

func (h *TopicsHandler) loadBrandForML(ctx context.Context, brandID uint) (db.Brand, error) {
	var brand db.Brand
	err := h.db.WithContext(ctx).
		Where("id = ?", brandID).
		Preload("Keywords", func(tx *gorm.DB) *gorm.DB {
			return tx.Order("id ASC")
		}).
		First(&brand).Error

	return brand, err
}

func (h *TopicsHandler) loadBrandMessages(ctx context.Context, brandID uint, window db.TimeWindow) ([]db.BrandMessage, error) {
	var brandMessages []db.BrandMessage
	query := h.db.WithContext(ctx).
		Model(&db.BrandMessage{}).
		Joins("JOIN messages ON messages.id = brand_messages.message_id").
		Where("brand_messages.brand_id = ?", brandID)
	if !window.From.IsZero() {
		query = query.Where("messages.published_at >= ?", window.From)
	}
	if !window.To.IsZero() {
		query = query.Where("messages.published_at <= ?", window.To)
	}
	err := query.Preload("Message").Find(&brandMessages).Error

	return brandMessages, err
}

func (h *TopicsHandler) hasBrandMessages(ctx context.Context, brandID uint) (bool, error) {
	var count int64
	err := h.db.WithContext(ctx).
		Model(&db.BrandMessage{}).
		Where("brand_id = ?", brandID).
		Count(&count).Error
	if err != nil {
		return false, err
	}

	return count > 0, nil
}

func (h *TopicsHandler) startBrandRefreshPipeline(ctx context.Context, brandID uint, enqueueReason string, window db.TimeWindow) (bool, error) {
	started, err := db.TryMarkBrandTopicsRefreshing(ctx, h.db, brandID)
	if err != nil {
		return false, err
	}
	if !started {
		var current db.Brand
		if err := h.db.WithContext(ctx).
			Select("topics_dirty", "topics_refreshing").
			Where("id = ?", brandID).
			First(&current).Error; err != nil {
			return false, err
		}

		return current.TopicsRefreshing, nil
	}

	go h.runBrandRefreshPipeline(brandID, enqueueReason, window)
	return true, nil
}

func (h *TopicsHandler) runBrandRefreshPipeline(brandID uint, enqueueReason string, window db.TimeWindow) {
	ctx := context.Background()

	if err := db.SyncBrandForWindow(ctx, h.db, brandID, window); err != nil {
		slog.Error("error syncing brand messages before ml enqueue", "brand_id", brandID, "error", err)
		_ = db.MarkBrandTopicsRefreshing(ctx, h.db, brandID, false)
		return
	}

	hasMessages, err := h.hasBrandMessages(ctx, brandID)
	if err != nil {
		slog.Error("error checking brand messages after sync", "brand_id", brandID, "error", err)
		_ = db.MarkBrandTopicsRefreshing(ctx, h.db, brandID, false)
		return
	}

	if !hasMessages {
		refreshedAt := time.Now().UTC()
		if err := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return db.MarkBrandTopicsClean(tx, brandID, refreshedAt, window)
		}); err != nil {
			slog.Error("error marking empty brand topics clean", "brand_id", brandID, "error", err)
			_ = db.MarkBrandTopicsRefreshing(ctx, h.db, brandID, false)
		}
		return
	}

	_, created, err := db.EnqueueBrandMLJobForWindow(ctx, h.db, brandID, window)
	if err != nil {
		slog.Error("error enqueueing ml job after sync", "brand_id", brandID, "error", err)
		_ = db.MarkBrandTopicsRefreshing(ctx, h.db, brandID, false)
		return
	}
	if created {
		metrics.IncMLJobsEnqueued(enqueueReason)
	}
}

func (h *TopicsHandler) listPersistedBrandTopics(ctx context.Context, brandID uint, searchQuery string, from, to time.Time) ([]schemas.TopicResponse, error) {
	type topicWithMessageCount struct {
		ID            uint       `gorm:"column:id"`
		BrandID       uint       `gorm:"column:brand_id"`
		Name          string     `gorm:"column:name"`
		Score         int64      `gorm:"column:score"`
		MessageCount  int64      `gorm:"column:message_count"`
		LastMessageAt *time.Time `gorm:"column:last_message_at"`
	}

	query := h.db.WithContext(ctx).
		Model(&db.Topic{}).
		Where("topics.brand_id = ?", brandID)

	if !from.IsZero() || !to.IsZero() || searchQuery != "" {
		query = query.
			Select("topics.id, topics.brand_id, topics.name, topics.score, COUNT(DISTINCT topic_messages.message_id) AS message_count, MAX(messages.published_at) AS last_message_at").
			Joins("JOIN topic_messages ON topic_messages.topic_id = topics.id").
			Joins("JOIN brand_messages ON brand_messages.message_id = topic_messages.message_id AND brand_messages.brand_id = topics.brand_id").
			Joins("JOIN messages ON messages.id = topic_messages.message_id")

		if !from.IsZero() {
			query = query.Where("messages.published_at >= ?", from)
		}
		if !to.IsZero() {
			query = query.Where("messages.published_at <= ?", to)
		}
		if searchQuery != "" {
			query = applyMessageSearchFilter(query, searchQuery)
		}
	} else {
		query = query.
			Select("topics.id, topics.brand_id, topics.name, topics.score, COUNT(DISTINCT topic_messages.message_id) AS message_count, MAX(messages.published_at) AS last_message_at").
			Joins("LEFT JOIN topic_messages ON topic_messages.topic_id = topics.id").
			Joins("LEFT JOIN messages ON messages.id = topic_messages.message_id")
	}

	var topics []topicWithMessageCount
	if err := query.
		Group("topics.id, topics.brand_id, topics.name, topics.score").
		Order("topics.id ASC").
		Scan(&topics).Error; err != nil {
		return nil, err
	}

	result := make([]schemas.TopicResponse, 0, len(topics))
	for _, topic := range topics {
		result = append(result, schemas.TopicResponse{
			ID:            topic.ID,
			BrandID:       topic.BrandID,
			Name:          topic.Name,
			Score:         topic.Score,
			Confidence:    topicMLConfidence(topic.Score),
			MessageCount:  topic.MessageCount,
			LastMessageAt: topic.LastMessageAt,
		})
	}

	return result, nil
}

func (h *TopicsHandler) listTriggeredAlertNotifications(ctx context.Context, brandID uint, now time.Time) ([]schemas.AlertNotificationResponse, error) {
	periodStart, periodEnd := alertNotificationPeriod(now)

	var messageCount int64
	if err := h.db.WithContext(ctx).
		Model(&db.BrandMessage{}).
		Joins("JOIN messages ON messages.id = brand_messages.message_id").
		Where("brand_messages.brand_id = ? AND messages.published_at >= ? AND messages.published_at < ?", brandID, periodStart, periodEnd).
		Count(&messageCount).Error; err != nil {
		return nil, err
	}

	var notifications []schemas.AlertNotificationResponse
	err := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var brand db.Brand
		if err := tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "alert_threshold", "alerts_enabled", "last_alert_notified_period_start").
			Where("id = ?", brandID).
			First(&brand).Error; err != nil {
			return err
		}

		if !brand.AlertsEnabled || messageCount <= brand.AlertThreshold || sameAlertNotificationPeriod(brand.LastAlertNotifiedPeriodStart, periodStart) {
			notifications = []schemas.AlertNotificationResponse{}
			return nil
		}

		notifications = []schemas.AlertNotificationResponse{{
			Threshold:    brand.AlertThreshold,
			MessageCount: messageCount,
		}}

		return tx.Model(&db.Brand{}).Where("id = ?", brand.ID).Update("last_alert_notified_period_start", periodStart).Error
	})
	if err != nil {
		return nil, err
	}

	return notifications, nil
}

func alertNotificationPeriod(now time.Time) (time.Time, time.Time) {
	periodStart := now.UTC().Truncate(time.Hour)
	return periodStart, periodStart.Add(time.Hour)
}

func sameAlertNotificationPeriod(lastTriggered *time.Time, periodStart time.Time) bool {
	if lastTriggered == nil || lastTriggered.IsZero() {
		return false
	}

	return lastTriggered.UTC().Equal(periodStart)
}

func (h *TopicsHandler) replaceBrandTopics(ctx context.Context, brandID uint, brandMessages []db.BrandMessage, inferredTopics []mlTopic, inferredMentions []mlMention, refreshedAt time.Time, window db.TimeWindow) ([]schemas.TopicResponse, error) {
	messageIDs := make(map[string]uint, len(brandMessages))
	for _, link := range brandMessages {
		messageIDs[strconv.FormatUint(uint64(link.MessageID), 10)] = link.MessageID
	}

	refreshedTopics := buildRefreshedTopics(inferredTopics, messageIDs)
	mentionRiskScores := buildMentionRiskScores(inferredMentions, messageIDs)
	topics := make([]schemas.TopicResponse, 0, len(refreshedTopics))
	err := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := replaceBrandMessageRiskScores(tx, brandID, mentionRiskScores); err != nil {
			return err
		}

		existingTopics, err := loadPersistedTopics(tx, brandID)
		if err != nil {
			return err
		}

		matches := matchTopicsByOverlap(existingTopics, refreshedTopics)
		matchedTopicIDs := make(map[uint]struct{}, len(matches))
		for _, topicID := range matches {
			matchedTopicIDs[topicID] = struct{}{}
		}

		for _, topic := range existingTopics {
			if _, ok := matchedTopicIDs[topic.ID]; ok {
				continue
			}
			if err := deleteTopic(tx, topic.ID); err != nil {
				return err
			}
		}

		if err := reserveMatchedTopicNames(tx, matches); err != nil {
			return err
		}

		for i, refreshedTopic := range refreshedTopics {
			topicID, matched := matches[i]
			if matched {
				if err := tx.Model(&db.Topic{}).
					Where("id = ?", topicID).
					Updates(map[string]any{
						"name":  refreshedTopic.Name,
						"score": refreshedTopic.Score,
					}).Error; err != nil {
					return err
				}
			} else {
				topic := db.Topic{
					BrandID: brandID,
					Name:    refreshedTopic.Name,
					Score:   refreshedTopic.Score,
				}
				if err := tx.Create(&topic).Error; err != nil {
					return err
				}
				topicID = topic.ID
			}

			if err := replaceTopicMessages(tx, topicID, refreshedTopic.MessageIDs); err != nil {
				return err
			}

			topics = append(topics, schemas.TopicResponse{
				ID:           topicID,
				BrandID:      brandID,
				Name:         refreshedTopic.Name,
				Score:        refreshedTopic.Score,
				Confidence:   topicMLConfidence(refreshedTopic.Score),
				MessageCount: int64(len(refreshedTopic.MessageIDs)),
			})
		}

		return db.MarkBrandTopicsClean(tx, brandID, refreshedAt, window)
	})

	return topics, err
}

func buildMentionRiskScores(inferredMentions []mlMention, messageIDs map[string]uint) map[uint]float64 {
	scores := make(map[uint]float64, len(inferredMentions))
	for _, mention := range inferredMentions {
		messageID, ok := messageIDs[mention.MessageID]
		if !ok {
			continue
		}
		scores[messageID] = mention.Score
	}

	return scores
}

func replaceBrandMessageRiskScores(tx *gorm.DB, brandID uint, scores map[uint]float64) error {
	if err := tx.Model(&db.BrandMessage{}).
		Where("brand_id = ?", brandID).
		Update("score", 0).Error; err != nil {
		return err
	}

	if len(scores) == 0 {
		return nil
	}

	messageIDs := make([]uint, 0, len(scores))
	for messageID := range scores {
		messageIDs = append(messageIDs, messageID)
	}
	sort.Slice(messageIDs, func(i, j int) bool {
		return messageIDs[i] < messageIDs[j]
	})

	for _, messageID := range messageIDs {
		if err := tx.Model(&db.BrandMessage{}).
			Where("brand_id = ? AND message_id = ?", brandID, messageID).
			Update("score", scores[messageID]).Error; err != nil {
			return err
		}
	}

	return nil
}

func uniqueTopicName(used map[string]int, base string) string {
	base = truncateTopicText(base, maxTopicNameRunes)
	if base == "" {
		base = "Topic"
	}

	used[base]++
	if used[base] == 1 {
		return base
	}

	suffix := fmt.Sprintf(" (%d)", used[base])
	suffixRunes := len([]rune(suffix))
	if len([]rune(base))+suffixRunes > maxTopicNameRunes {
		base = truncateTopicText(base, maxTopicNameRunes-suffixRunes)
	}
	return base + suffix
}

type persistedTopic struct {
	ID         uint
	MessageIDs []uint
}

type refreshedTopic struct {
	Name       string
	Score      int64
	MessageIDs []uint
}

type topicOverlapMatch struct {
	RefreshedIndex int
	TopicID        uint
	Overlap        int
}

func buildRefreshedTopics(inferredTopics []mlTopic, messageIDs map[string]uint) []refreshedTopic {
	usedNames := make(map[string]int, len(inferredTopics))
	refreshedTopics := make([]refreshedTopic, 0, len(inferredTopics))
	for i, inferredTopic := range inferredTopics {
		name := uniqueTopicName(usedNames, topicName(inferredTopic, fmt.Sprintf("Topic %d", i+1)))
		ids := make([]uint, 0, len(inferredTopic.MentionIDs))
		seen := make(map[uint]struct{}, len(inferredTopic.MentionIDs))
		for _, mentionID := range inferredTopic.MentionIDs {
			messageID, ok := messageIDs[mentionID]
			if !ok {
				continue
			}
			if _, ok := seen[messageID]; ok {
				continue
			}
			seen[messageID] = struct{}{}
			ids = append(ids, messageID)
		}

		refreshedTopics = append(refreshedTopics, refreshedTopic{
			Name:       name,
			Score:      topicScore(inferredTopic),
			MessageIDs: ids,
		})
	}

	return refreshedTopics
}

func loadPersistedTopics(tx *gorm.DB, brandID uint) ([]persistedTopic, error) {
	var topics []db.Topic
	if err := tx.Where("brand_id = ?", brandID).Order("id ASC").Find(&topics).Error; err != nil {
		return nil, err
	}
	if len(topics) == 0 {
		return nil, nil
	}

	topicIDs := make([]uint, 0, len(topics))
	for _, topic := range topics {
		topicIDs = append(topicIDs, topic.ID)
	}

	var links []db.TopicMessage
	if err := tx.Where("topic_id IN ?", topicIDs).Order("topic_id ASC, message_id ASC").Find(&links).Error; err != nil {
		return nil, err
	}

	messageIDsByTopic := make(map[uint][]uint, len(topics))
	for _, link := range links {
		messageIDsByTopic[link.TopicID] = append(messageIDsByTopic[link.TopicID], link.MessageID)
	}

	result := make([]persistedTopic, 0, len(topics))
	for _, topic := range topics {
		result = append(result, persistedTopic{
			ID:         topic.ID,
			MessageIDs: messageIDsByTopic[topic.ID],
		})
	}

	return result, nil
}

func matchTopicsByOverlap(existingTopics []persistedTopic, refreshedTopics []refreshedTopic) map[int]uint {
	candidates := make([]topicOverlapMatch, 0, len(existingTopics)*len(refreshedTopics))
	for refreshedIndex, refreshedTopic := range refreshedTopics {
		for _, existingTopic := range existingTopics {
			overlap := countTopicOverlap(existingTopic.MessageIDs, refreshedTopic.MessageIDs)
			if overlap == 0 {
				continue
			}
			candidates = append(candidates, topicOverlapMatch{
				RefreshedIndex: refreshedIndex,
				TopicID:        existingTopic.ID,
				Overlap:        overlap,
			})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Overlap != candidates[j].Overlap {
			return candidates[i].Overlap > candidates[j].Overlap
		}
		if candidates[i].RefreshedIndex != candidates[j].RefreshedIndex {
			return candidates[i].RefreshedIndex < candidates[j].RefreshedIndex
		}
		return candidates[i].TopicID < candidates[j].TopicID
	})

	matches := make(map[int]uint, len(refreshedTopics))
	usedTopicIDs := make(map[uint]struct{}, len(existingTopics))
	for _, candidate := range candidates {
		if _, ok := matches[candidate.RefreshedIndex]; ok {
			continue
		}
		if _, ok := usedTopicIDs[candidate.TopicID]; ok {
			continue
		}
		matches[candidate.RefreshedIndex] = candidate.TopicID
		usedTopicIDs[candidate.TopicID] = struct{}{}
	}

	return matches
}

func countTopicOverlap(existingIDs, refreshedIDs []uint) int {
	if len(existingIDs) == 0 || len(refreshedIDs) == 0 {
		return 0
	}

	seen := make(map[uint]struct{}, len(existingIDs))
	for _, messageID := range existingIDs {
		seen[messageID] = struct{}{}
	}

	overlap := 0
	for _, messageID := range refreshedIDs {
		if _, ok := seen[messageID]; ok {
			overlap++
		}
	}

	return overlap
}

func reserveMatchedTopicNames(tx *gorm.DB, matches map[int]uint) error {
	for refreshedIndex, topicID := range matches {
		tempName := fmt.Sprintf("__topic_%d_%d", topicID, refreshedIndex)
		if err := tx.Model(&db.Topic{}).Where("id = ?", topicID).Update("name", tempName).Error; err != nil {
			return err
		}
	}

	return nil
}

func replaceTopicMessages(tx *gorm.DB, topicID uint, messageIDs []uint) error {
	if err := tx.Where("topic_id = ?", topicID).Delete(&db.TopicMessage{}).Error; err != nil {
		return err
	}
	if len(messageIDs) == 0 {
		return nil
	}

	links := make([]db.TopicMessage, 0, len(messageIDs))
	for _, messageID := range messageIDs {
		links = append(links, db.TopicMessage{
			TopicID:   topicID,
			MessageID: messageID,
		})
	}

	return tx.Create(&links).Error
}

func deleteTopic(tx *gorm.DB, topicID uint) error {
	if err := tx.Where("topic_id = ?", topicID).Delete(&db.TopicMessage{}).Error; err != nil {
		return err
	}

	return tx.Where("id = ?", topicID).Delete(&db.Topic{}).Error
}

// GetBrandGraph godoc
// @Summary Get brand graph
// @Description Returns hourly graph data for a brand based on published messages
// @Tags topics
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Param q query string false "Search graph messages by title or body"
// @Param from query string false "Interval start (RFC3339)"
// @Param to query string false "Interval end (RFC3339)"
// @Success 200 {object} schemas.Response{result=schemas.GetBrandGraphResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId}/graph [get]
func (h *TopicsHandler) GetBrandGraph(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	if _, err := db.LoadBrandForUser(h.db, user.ID, brandID); err != nil {
		if err == gorm.ErrRecordNotFound {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		slog.Error("error finding brand for graph", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	searchQuery := strings.TrimSpace(c.Query("q"))
	from, to, ok := parseIntervalQuery(c)
	if !ok {
		return
	}
	graphData, err := h.collectBrandTopicsGraph(c.Request.Context(), brandID, searchQuery, from, to)
	if err != nil {
		slog.Error("error collecting topics graph data", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.GetBrandGraphResponse{
		BrandID:   brandID,
		GraphData: graphData,
	})
}

type hourlyMessageAggregate struct {
	Bucket       time.Time `gorm:"column:bucket"`
	MessageCount int64     `gorm:"column:message_count"`
}

func (h *TopicsHandler) collectBrandTopicsGraph(ctx context.Context, brandID uint, searchQuery string, from, to time.Time) ([]schemas.ListBrandTopicsGraphDataPoint, error) {
	query := h.db.WithContext(ctx).
		Table("brand_messages").
		Select("date_trunc('hour', messages.published_at) AS bucket, COUNT(DISTINCT brand_messages.message_id) AS message_count").
		Joins("JOIN messages ON messages.id = brand_messages.message_id").
		Where("brand_messages.brand_id = ?", brandID)

	if searchQuery != "" {
		query = applyMessageSearchFilter(query, searchQuery)
	}

	if !from.IsZero() {
		query = query.Where("messages.published_at >= ?", from)
	}

	if !to.IsZero() {
		query = query.Where("messages.published_at <= ?", to)
	}

	var aggregates []hourlyMessageAggregate
	if err := query.Group("bucket").Order("bucket ASC").Scan(&aggregates).Error; err != nil {
		return nil, err
	}

	return buildHourlyGraphDataPoints(aggregates, from, to), nil
}

func applyMessageSearchFilter(query *gorm.DB, searchQuery string) *gorm.DB {
	pattern := buildMessageSearchPattern(searchQuery)
	return query.Where("messages.title ~* ? OR messages.body ~* ?", pattern, pattern)
}

func buildMessageSearchPattern(searchQuery string) string {
	if !strings.ContainsAny(searchQuery, `\.+*?()|[]{}^$`) {
		return `\m` + regexp.QuoteMeta(searchQuery) + `\M`
	}

	if _, err := regexp.Compile(searchQuery); err == nil {
		if hasExplicitRegexpBoundary(searchQuery) {
			return searchQuery
		}

		return `\m(?:` + searchQuery + `)\M`
	}

	return `\m` + regexp.QuoteMeta(searchQuery) + `\M`
}

func hasExplicitRegexpBoundary(value string) bool {
	if strings.Contains(value, `\b`) || strings.Contains(value, `\m`) || strings.Contains(value, `\M`) {
		return true
	}

	if strings.HasPrefix(value, "^") || strings.HasSuffix(value, "$") {
		return true
	}

	return false
}

func buildHourlyGraphDataPoints(aggregates []hourlyMessageAggregate, from, to time.Time) []schemas.ListBrandTopicsGraphDataPoint {
	if len(aggregates) == 0 {
		if from.IsZero() || to.IsZero() {
			return []schemas.ListBrandTopicsGraphDataPoint{}
		}

		return fillHourlyGraphDataPoints(map[int64]int64{}, from.UTC().Truncate(time.Hour), to.UTC().Truncate(time.Hour))
	}

	if from.IsZero() && to.IsZero() {
		points := make([]schemas.ListBrandTopicsGraphDataPoint, 0, len(aggregates))
		for _, aggregate := range aggregates {
			points = append(points, schemas.ListBrandTopicsGraphDataPoint{
				Timestamp:    aggregate.Bucket.UTC().Unix(),
				MessageCount: aggregate.MessageCount,
			})
		}

		return points
	}

	start := aggregates[0].Bucket.UTC().Truncate(time.Hour)
	end := aggregates[len(aggregates)-1].Bucket.UTC().Truncate(time.Hour)
	if !from.IsZero() {
		start = from.UTC().Truncate(time.Hour)
	}
	if !to.IsZero() {
		end = to.UTC().Truncate(time.Hour)
	}

	messageCountByHour := make(map[int64]int64, len(aggregates))
	for _, aggregate := range aggregates {
		messageCountByHour[aggregate.Bucket.UTC().Truncate(time.Hour).Unix()] = aggregate.MessageCount
	}

	return fillHourlyGraphDataPoints(messageCountByHour, start, end)
}

func fillHourlyGraphDataPoints(messageCountByHour map[int64]int64, start, end time.Time) []schemas.ListBrandTopicsGraphDataPoint {
	if end.Before(start) {
		return []schemas.ListBrandTopicsGraphDataPoint{}
	}

	points := make([]schemas.ListBrandTopicsGraphDataPoint, 0, int(end.Sub(start)/time.Hour)+1)
	for current := start; !current.After(end); current = current.Add(time.Hour) {
		points = append(points, schemas.ListBrandTopicsGraphDataPoint{
			Timestamp:    current.Unix(),
			MessageCount: messageCountByHour[current.Unix()],
		})
	}

	return points
}

func parseIntervalQuery(c *gin.Context) (time.Time, time.Time, bool) {
	from, ok := parseRFC3339Query(c, "from")
	if !ok {
		return time.Time{}, time.Time{}, false
	}

	to, ok := parseRFC3339Query(c, "to")
	if !ok {
		return time.Time{}, time.Time{}, false
	}

	if !from.IsZero() && !to.IsZero() && from.After(to) {
		auth.RespondWithError(c, http.StatusBadRequest, "from must be before or equal to to")
		return time.Time{}, time.Time{}, false
	}

	return from, to, true
}

func parseRFC3339Query(c *gin.Context, name string) (time.Time, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return time.Time{}, true
	}

	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		auth.RespondWithError(c, http.StatusBadRequest, "Invalid "+name+" format, expected RFC3339")
		return time.Time{}, false
	}

	return value.UTC(), true
}

// GetTopicMessages godoc
// @Summary Get topic messages
// @Description Returns persisted messages linked to a brand topic
// @Tags topics
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Param topicId path int true "Topic ID"
// @Param q query string false "Search topic messages by title or body"
// @Success 200 {object} schemas.Response{result=schemas.TopicMessagesResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId}/topics/{topicId} [get]
func (h *TopicsHandler) GetTopicMessages(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	topicID, ok := parseUintParam(c, "topicId")
	if !ok {
		return
	}

	searchQuery := strings.TrimSpace(c.Query("q"))

	if _, err := db.LoadBrandForUser(h.db, user.ID, brandID); err != nil {
		if err == gorm.ErrRecordNotFound {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		slog.Error("error finding brand", "brand_id", brandID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	topic, err := db.LoadTopicForBrand(h.db, brandID, topicID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			auth.RespondWithError(c, http.StatusNotFound, "Topic not found")
			return
		}

		slog.Error("error finding topic", "brand_id", brandID, "topic_id", topicID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	type topicMessageRow struct {
		ID          uint       `gorm:"column:id"`
		URL         string     `gorm:"column:url"`
		SourceKey   string     `gorm:"column:source_key"`
		Body        string     `gorm:"column:body"`
		Title       string     `gorm:"column:title"`
		PublishedAt *time.Time `gorm:"column:published_at"`
		Score       float64    `gorm:"column:score"`
	}

	var messages []topicMessageRow
	query := h.db.Table("messages").
		Select("messages.id, messages.url, messages.source_key, messages.body, messages.title, messages.published_at, brand_messages.score").
		Joins("JOIN topic_messages tm ON tm.message_id = messages.id").
		Joins("JOIN brand_messages ON brand_messages.message_id = messages.id AND brand_messages.brand_id = ?", brandID).
		Where("tm.topic_id = ?", topic.ID)
	if searchQuery != "" {
		query = applyMessageSearchFilter(query, searchQuery)
	}
	err = query.Order("messages.id ASC").Scan(&messages).Error
	if err != nil {
		slog.Error("error finding topic messages", "brand_id", brandID, "topic_id", topicID, "error", err)
		auth.RespondWithError(c, http.StatusInternalServerError, "Internal server error")
		return
	}

	respMessages := make([]schemas.MessageResponse, 0, len(messages))
	for _, msg := range messages {
		respMessages = append(respMessages, schemas.MessageResponse{
			ID:          msg.ID,
			URL:         msg.URL,
			SourceKey:   msg.SourceKey,
			Body:        msg.Body,
			Title:       msg.Title,
			PublishedAt: msg.PublishedAt,
			Score:       msg.Score,
		})
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.TopicMessagesResponse{
		BrandID: brandID,
		Topic: schemas.TopicResponse{
			ID:           topic.ID,
			BrandID:      topic.BrandID,
			Name:         topic.Name,
			Score:        topic.Score,
			Confidence:   topicMLConfidence(topic.Score),
			MessageCount: int64(len(respMessages)),
		},
		Messages: respMessages,
	})
}

func topicMLConfidence(score int64) float64 {
	if score <= 0 {
		return 1
	}
	if score >= 100 {
		return 0
	}

	return float64(100-score) / 100
}
