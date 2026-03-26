package handlers

import (
	"errors"
	"island/internal/auth"
	"island/internal/config"
	"island/internal/db"
	"island/pkg/schemas"
	"island/pkg/sourceparser"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type SourcesHandler struct {
	cfg config.Config
	db  *gorm.DB
}

func NewSourcesHandler(cfg config.Config, db *gorm.DB) *SourcesHandler {
	return &SourcesHandler{
		cfg: cfg,
		db:  db,
	}
}

// ListBrandSources godoc
// @Summary List brand sources
// @Description Returns the selected sources for a brand together with the full hardcoded source catalog
// @Tags sources
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Success 200 {object} schemas.Response{result=schemas.ListBrandSourcesResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId}/sources [get]
func (h *SourcesHandler) ListBrandSources(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	brand, err := db.LoadBrandForUser(h.db, user.ID, brandID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.ListBrandSourcesResponse{
		BrandID:          brandID,
		Sources:          h.toSelectedSourceResponses(brand.SourceKeys),
		AvailableSources: h.toAvailableSourceResponses(),
	})
}

// CreateBrandSource godoc
// @Summary Create brand source
// @Description Selects a source from the hardcoded catalog for a brand
// @Tags sources
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Param payload body schemas.CreateBrandSourceRequest true "Create source payload"
// @Success 201 {object} schemas.Response{result=schemas.BrandSourceMutationResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId}/sources [post]
func (h *SourcesHandler) CreateBrandSource(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	var req schemas.CreateBrandSourceRequest
	if !auth.BindJSON(c, &req) {
		return
	}
	req.Key = strings.TrimSpace(req.Key)

	brand, err := db.LoadBrandForUser(h.db, user.ID, brandID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}

	catalogSource, ok := h.cfg.SourceCatalog.FindSource(req.Key)
	if !ok {
		auth.RespondWithError(c, http.StatusBadRequest, "Unknown source key")
		return
	}

	if db.BrandUsesSource(brand.SourceKeys, catalogSource.Key) {
		auth.RespondWithError(c, http.StatusBadRequest, "Source already selected for this brand")
		return
	}

	updatedKeys := append(db.NormalizeSourceKeys(brand.SourceKeys), catalogSource.Key)
	if err := db.UpdateBrandSourceKeys(c.Request.Context(), h.db, brand.ID, updatedKeys); err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to create brand source")
		return
	}
	if err := db.SyncBrand(c.Request.Context(), h.db, brand.ID); err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to refresh brand messages")
		return
	}

	auth.RespondWithJSON(c, http.StatusCreated, schemas.BrandSourceMutationResponse{
		BrandID: brandID,
		Source:  h.toSourceResponse(catalogSource),
	})
}

// UpdateBrandSource godoc
// @Summary Update brand source
// @Description Replaces a selected brand source with another source from the hardcoded catalog
// @Tags sources
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Param sourceId path int true "Source ID"
// @Param payload body schemas.UpdateBrandSourceRequest true "Update source payload"
// @Success 200 {object} schemas.Response{result=schemas.BrandSourceMutationResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId}/sources/{sourceId} [put]
func (h *SourcesHandler) UpdateBrandSource(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	sourceID, ok := parseUintParam(c, "sourceId")
	if !ok {
		return
	}

	var req schemas.UpdateBrandSourceRequest
	if !auth.BindJSON(c, &req) {
		return
	}
	req.Key = strings.TrimSpace(req.Key)

	brand, err := db.LoadBrandForUser(h.db, user.ID, brandID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}

	currentSource, ok := h.catalogSourceByID(sourceID)
	if !ok || !db.BrandUsesSource(brand.SourceKeys, currentSource.Key) {
		auth.RespondWithError(c, http.StatusNotFound, "Source not found")
		return
	}

	catalogSource, ok := h.cfg.SourceCatalog.FindSource(req.Key)
	if !ok {
		auth.RespondWithError(c, http.StatusBadRequest, "Unknown source key")
		return
	}

	if currentSource.Key != catalogSource.Key && db.BrandUsesSource(brand.SourceKeys, catalogSource.Key) {
		auth.RespondWithError(c, http.StatusBadRequest, "Source already selected for this brand")
		return
	}

	updatedKeys := db.NormalizeSourceKeys(brand.SourceKeys)
	replaced := false
	for i, key := range updatedKeys {
		if key == currentSource.Key {
			updatedKeys[i] = catalogSource.Key
			replaced = true
			break
		}
	}
	if !replaced {
		auth.RespondWithError(c, http.StatusNotFound, "Source not found")
		return
	}

	if err := db.UpdateBrandSourceKeys(c.Request.Context(), h.db, brand.ID, updatedKeys); err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to update brand source")
		return
	}
	if err := db.SyncBrand(c.Request.Context(), h.db, brand.ID); err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to refresh brand messages")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.BrandSourceMutationResponse{
		BrandID: brandID,
		Source:  h.toSourceResponse(catalogSource),
	})
}

// DeleteBrandSource godoc
// @Summary Delete brand source
// @Description Deletes a selected source from a brand
// @Tags sources
// @Produce json
// @Security BearerAuth
// @Param brandId path int true "Brand ID"
// @Param sourceId path int true "Source ID"
// @Success 200 {object} schemas.Response{result=schemas.DeleteBrandSourceResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 404 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /brands/{brandId}/sources/{sourceId} [delete]
func (h *SourcesHandler) DeleteBrandSource(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		return
	}

	brandID, ok := parseUintParam(c, "brandId")
	if !ok {
		return
	}

	sourceID, ok := parseUintParam(c, "sourceId")
	if !ok {
		return
	}

	brand, err := db.LoadBrandForUser(h.db, user.ID, brandID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, http.StatusNotFound, "Brand not found")
			return
		}
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to load brand")
		return
	}

	source, ok := h.catalogSourceByID(sourceID)
	if !ok || !db.BrandUsesSource(brand.SourceKeys, source.Key) {
		auth.RespondWithError(c, http.StatusNotFound, "Source not found")
		return
	}

	updatedKeys := make([]string, 0, len(brand.SourceKeys))
	for _, key := range db.NormalizeSourceKeys(brand.SourceKeys) {
		if key == source.Key {
			continue
		}
		updatedKeys = append(updatedKeys, key)
	}

	if err := db.UpdateBrandSourceKeys(c.Request.Context(), h.db, brand.ID, updatedKeys); err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to delete brand source")
		return
	}
	if err := db.SyncBrand(c.Request.Context(), h.db, brand.ID); err != nil {
		auth.RespondWithError(c, http.StatusInternalServerError, "Failed to refresh brand messages")
		return
	}

	auth.RespondWithJSON(c, http.StatusOK, schemas.DeleteBrandSourceResponse{
		BrandID:  brandID,
		SourceID: sourceID,
		Success:  true,
	})
}

func (h *SourcesHandler) toSelectedSourceResponses(sourceKeys []string) []schemas.SourceResponse {
	result := make([]schemas.SourceResponse, 0, len(sourceKeys))
	for _, key := range db.NormalizeSourceKeys(sourceKeys) {
		source, ok := h.cfg.SourceCatalog.FindSource(key)
		if !ok {
			continue
		}
		result = append(result, h.toSourceResponse(source))
	}

	return result
}

func (h *SourcesHandler) toAvailableSourceResponses() []schemas.SourceResponse {
	result := make([]schemas.SourceResponse, 0, len(h.cfg.SourceCatalog.Sources))
	for _, source := range h.cfg.SourceCatalog.Sources {
		result = append(result, h.toSourceResponse(source))
	}

	return result
}

func (h *SourcesHandler) toSourceResponse(source sourceparser.CatalogSource) schemas.SourceResponse {
	id, _ := h.sourceIDForKey(source.Key)
	return schemas.SourceResponse{
		ID:       id,
		Key:      source.Key,
		URL:      source.URL,
		Type:     source.Type,
		Name:     source.Name,
		Interval: source.Interval.String(),
	}
}

func (h *SourcesHandler) sourceIDForKey(key string) (uint, bool) {
	for i, source := range h.cfg.SourceCatalog.Sources {
		if source.Key == key {
			return uint(i + 1), true
		}
	}

	return 0, false
}

func (h *SourcesHandler) catalogSourceByID(id uint) (sourceparser.CatalogSource, bool) {
	index := int(id) - 1
	if index < 0 || index >= len(h.cfg.SourceCatalog.Sources) {
		return sourceparser.CatalogSource{}, false
	}

	return h.cfg.SourceCatalog.Sources[index], true
}
