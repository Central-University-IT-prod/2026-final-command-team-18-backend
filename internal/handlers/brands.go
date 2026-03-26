package handlers

import (
	"context"
	"errors"
	"island/internal/auth"
	"island/internal/config"
	"island/internal/db"
	"island/pkg/schemas"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type BrandsHandler struct {
	cfg config.Config
	db  *gorm.DB
}

func NewBrandsHandler(cfg config.Config, db *gorm.DB) *BrandsHandler {
	return &BrandsHandler{
		cfg: cfg,
		db:  db,
	}
}

// GetBrand godoc
// @Summary Get brand
// @Description Returns a brand available to the current user by ID
// @Tags brands
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Success 200 {object} schemas.Response{result=schemas.BrandResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId} [get]
func (h *BrandsHandler) GetBrand(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	brand, err := db.LoadBrandForUser(h.db, user.ID, brandID, db.WithBrandKeywords)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, toBrand(brand))
}

// ListBrands godoc
// @Summary List brands
// @Description Returns all brands available to the current user
// @Tags brands
// @Produce json
// @Security BearerAuth
// @Success 200 {object} schemas.Response{result=schemas.ListBrandsResponse}
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands [get]
func (h *BrandsHandler) ListBrands(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	var brands []db.Brand
	err := h.db.
		Where("user_id = ?", user.ID).
		Order("id ASC").
		Preload("Keywords", func(tx *gorm.DB) *gorm.DB {
			return tx.Order("id ASC")
		}).
		Find(&brands).Error
	if err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to list brands")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.ListBrandsResponse{
		Brands: toBrands(brands),
	})
}

// CreateBrand godoc
// @Summary Create brand
// @Description Creates a new brand
// @Tags brands
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param payload body schemas.CreateBrandRequest true "Create brand payload"
// @Success 201 {object} schemas.Response{result=schemas.BrandMutationResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands [post]
func (h *BrandsHandler) CreateBrand(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	var req schemas.CreateBrandRequest
	if !auth.BindJSON(c, &req) {
		return
	}

	keywords := getKeywords(req.Keywords)
	alertThreshold := int64(0)
	alertsEnabled := false
	if req.Alerts != nil {
		alertThreshold = req.Alerts.Threshold
		alertsEnabled = req.Alerts.Enabled
	}
	brand := db.Brand{
		UserID:         user.ID,
		Name:           strings.TrimSpace(req.Name),
		LogoURL:        normalizeOptionalString(req.LogoURL),
		SourceKeys:     h.defaultSourceKeys(),
		AlertThreshold: alertThreshold,
		AlertsEnabled:  alertsEnabled,
	}

	err := h.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&brand).Error; err != nil {
			return err
		}

		if len(keywords) == 0 {
			return nil
		}

		items := make([]db.Keyword, 0, len(keywords))
		for _, keyword := range keywords {
			items = append(items, db.Keyword{
				BrandID: brand.ID,
				Text:    keyword,
			})
		}

		return tx.Create(&items).Error
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			auth.RespondWithError(c, http.StatusBadRequest, "Duplicate keywords are not allowed")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to create brand")
		return
	}

	created, err := db.LoadBrandForUser(h.db, user.ID, brand.ID, db.WithBrandKeywords)
	if err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}

	auth.RespondWithJSON(c, http.StatusCreated, schemas.BrandMutationResponse{
		Brand: toBrand(created),
	})

	go h.syncBrandAsync(created.ID)
}

// UpdateBrand godoc
// @Summary Update brand
// @Description Updates an existing brand
// @Tags brands
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Param payload body schemas.UpdateBrandRequest true "Update brand payload"
// @Success 200 {object} schemas.Response{result=schemas.BrandMutationResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId} [put]
func (h *BrandsHandler) UpdateBrand(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	var req schemas.UpdateBrandRequest
	if !auth.BindJSON(c, &req) {
		return
	}

	brand, err := db.LoadBrandForUser(h.db, user.ID, brandID, db.WithBrandKeywords)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}

	keywords := getKeywords(req.Keywords)
	err = h.db.Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{
			"name":     strings.TrimSpace(req.Name),
			"logo_url": normalizeOptionalString(req.LogoURL),
		}
		if req.Alerts != nil {
			if req.Alerts.Threshold != nil {
				updates["alert_threshold"] = *req.Alerts.Threshold
			}
			if req.Alerts.Enabled != nil {
				updates["alerts_enabled"] = *req.Alerts.Enabled
			}
		}
		if err := tx.Model(&brand).Updates(updates).Error; err != nil {
			return err
		}

		if err := tx.Where("brand_id = ?", brand.ID).Delete(&db.Keyword{}).Error; err != nil {
			return err
		}

		if len(keywords) == 0 {
			return nil
		}

		items := make([]db.Keyword, 0, len(keywords))
		for _, keyword := range keywords {
			items = append(items, db.Keyword{
				BrandID: brand.ID,
				Text:    keyword,
			})
		}

		return tx.Create(&items).Error
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			auth.RespondWithError(c, http.StatusBadRequest, "Duplicate keywords are not allowed")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to update brand")
		return
	}

	updated, err := db.LoadBrandForUser(h.db, user.ID, brand.ID, db.WithBrandKeywords)
	if err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}
	if err := db.SyncBrand(c.Request.Context(), h.db, updated.ID); err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to refresh brand messages")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.BrandMutationResponse{
		Brand: toBrand(updated),
	})
}

// DeleteBrand godoc
// @Summary Delete brand
// @Description Deletes a brand by ID
// @Tags brands
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Success 200 {object} schemas.Response{result=schemas.DeleteBrandResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId} [delete]
func (h *BrandsHandler) DeleteBrand(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	brand, err := db.LoadBrandForUser(h.db, user.ID, brandID, db.WithBrandKeywords)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}

	if err := h.db.Delete(&brand).Error; err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to delete brand")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.DeleteBrandResponse{
		ID:      brand.ID,
		Success: true,
	})
}

func parseUintParam(c *gin.Context, name string) (uint, bool) {
	raw := c.Param(name)
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value == 0 {
		auth.RespondWithError(c, http.StatusBadRequest, "Invalid "+name)
		return 0, false
	}

	return uint(value), true
}

func getKeywords(values []string) []string {
	if len(values) == 0 {
		return nil
	}

	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		normalized := strings.TrimSpace(value)
		if normalized == "" {
			continue
		}
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}

	return result
}

func normalizeOptionalString(value string) *string {
	normalized := strings.TrimSpace(value)
	if normalized == "" {
		return nil
	}

	return &normalized
}

func (h *BrandsHandler) defaultSourceKeys() []string {
	keys := make([]string, 0, len(h.cfg.SourceCatalog.Sources))
	for _, source := range h.cfg.SourceCatalog.Sources {
		keys = append(keys, source.Key)
	}
	return db.NormalizeSourceKeys(keys)
}

func (h *BrandsHandler) syncBrandAsync(brandID uint) {
	if err := db.SyncBrand(context.Background(), h.db, brandID); err != nil {
		slog.Error("async sync brand", "brand_id", brandID, "error", err)
	}
}

func toBrands(brands []db.Brand) []schemas.BrandResponse {
	result := make([]schemas.BrandResponse, 0, len(brands))
	for _, brand := range brands {
		result = append(result, toBrand(brand))
	}

	return result
}

func toBrand(brand db.Brand) schemas.BrandResponse {
	keywords := make([]schemas.KeywordResponse, 0, len(brand.Keywords))
	for _, keyword := range brand.Keywords {
		keywords = append(keywords, schemas.KeywordResponse{
			ID:   keyword.ID,
			Text: keyword.Text,
		})
	}

	return schemas.BrandResponse{
		ID:      brand.ID,
		Name:    brand.Name,
		LogoURL: brand.LogoURL,
		Alerts: schemas.BrandAlertsResponse{
			Threshold:               brand.AlertThreshold,
			Enabled:                 brand.AlertsEnabled,
			LastNotifiedPeriodStart: brand.LastAlertNotifiedPeriodStart,
		},
		Keywords: keywords,
	}
}
