package handlers

import (
	"log/slog"
	"net/http"

	"island/pkg/schemas"

	"github.com/gin-gonic/gin"
)

// Health godoc
// @Summary Health check
// @Description Returns the current API health status
// @Tags system
// @Produce json
// @Success 200 {object} schemas.HealthResponse
// @Router /healthz [get]
func Health(c *gin.Context) {
	slog.Info("health check")
	c.JSON(http.StatusOK, schemas.HealthResponse{Status: "ok"})
}
