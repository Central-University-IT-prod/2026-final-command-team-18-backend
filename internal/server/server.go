package server

import (
	_ "island/docs"
	"island/internal/auth"
	"island/internal/config"
	"island/internal/logger"
	"net/http"
	"time"

	"island/internal/handlers"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"gorm.io/gorm"
)

type Deps struct {
	Config config.Config
	DB     *gorm.DB
}

func NewServer(cfg config.Config, db *gorm.DB) *http.Server {
	engine := newRouter(Deps{
		Config: cfg,
		DB:     db,
	})

	return &http.Server{
		Addr:              cfg.Addr,
		Handler:           engine,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func newRouter(d Deps) *gin.Engine {
	if d.Config.ProductionEnv {
		gin.SetMode(gin.ReleaseMode)
	}

	auth.SetupValidation()

	r := gin.New()

	r.Use(auth.CORSMiddleware(d.Config.AllowedOrigins))
	r.Use(logger.HTTPMiddleware())
	r.Use(gin.Recovery())

	r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	r.GET("/metrics", gin.WrapH(promhttp.Handler()))

	v1 := r.Group("/v1")

	v1.GET("/healthz", handlers.Health)

	{
		main := v1.Group("")
		users := handlers.NewUsersHandler(d.Config, d.DB)

		mainNoAuth := main.Group("/auth")
		{
			mainNoAuth.Use(auth.IPRateLimitMiddleware(10, time.Minute))
			mainNoAuth.POST("/signup", users.SignUp)
			mainNoAuth.POST("/login", users.Login)
			mainNoAuth.POST("/logout", users.Logout)
		}

		{
			main.Use(auth.JWTAuthMiddleware([]byte(d.Config.Jwt.SecretKey), d.DB))
			main.GET("/me", users.GetProfile)

			brands := handlers.NewBrandsHandler(d.Config, d.DB)
			topics := handlers.NewTopicsHandler(d.Config, d.DB)
			sources := handlers.NewSourcesHandler(d.Config, d.DB)

			main.GET("/brands/:brandId", brands.GetBrand)
			main.GET("/brands", brands.ListBrands)
			main.POST("/brands", brands.CreateBrand)
			main.PUT("/brands/:brandId", brands.UpdateBrand)
			main.DELETE("/brands/:brandId", brands.DeleteBrand)

			main.GET("/brands/:brandId/topics", topics.ListBrandTopics)
			main.POST("/brands/:brandId/topics/restart", topics.RestartBrandTopics)
			main.GET("/brands/:brandId/graph", topics.GetBrandGraph)
			main.GET("/brands/:brandId/topics/:topicId", topics.GetTopicMessages)

			main.GET("/brands/:brandId/sources", sources.ListBrandSources)
			main.POST("/brands/:brandId/sources", sources.CreateBrandSource)
			main.PUT("/brands/:brandId/sources/:sourceId", sources.UpdateBrandSource)
			main.DELETE("/brands/:brandId/sources/:sourceId", sources.DeleteBrandSource)
		}
	}

	r.NoRoute(func(c *gin.Context) { auth.RespondWithError(c, http.StatusNotFound, "not found") })

	return r
}
