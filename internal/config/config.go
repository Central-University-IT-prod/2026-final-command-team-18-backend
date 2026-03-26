package config

import (
	_ "embed"
	"fmt"
	"island/pkg/sourceparser"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

//go:embed source_catalog.json
var sourceCatalogContent []byte

type dbConfig struct {
	dbHost     string
	dbPort     string
	dbUser     string
	dbPassword string
	dbName     string
	DSN        string
}

type JWT struct {
	SecretKey    string
	Expiration   time.Duration
	CookieSecure bool
}

type Config struct {
	DB               dbConfig
	Addr             string
	ProductionEnv    bool
	Jwt              JWT
	AllowedOrigins   []string
	MlServerAddress  string
	SourceCatalog    sourceparser.Catalog
	SourceConfigPath string
}

func LoadConfig() Config {
	godotenv.Load()

	dbHost := os.Getenv("DB_HOST")
	if dbHost == "" {
		dbHost = "localhost"
	}

	dbPort := os.Getenv("DB_PORT")
	if dbPort == "" {
		dbPort = "5432"
	}

	dbUser := os.Getenv("DB_USER")
	if dbUser == "" {
		dbUser = "postgres"
	}

	env := os.Getenv("ENVIRONMENT")
	productionEnv := true
	if env == "dev" || env == "development" {
		productionEnv = false
		slog.Warn("Using DEV environment")
	}

	dbPassword := os.Getenv("DB_PASSWORD")
	if dbPassword == "" {
		if productionEnv {
			slog.Error("DB_PASSWORD is not set")
			os.Exit(1)
		}
		slog.Info("DB_PASSWORD is not set, using empty password in development")
	}

	dbName := os.Getenv("DB_NAME")
	if dbName == "" {
		dbName = "prod"
	}

	addr := os.Getenv("SERVER_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	secretKey := os.Getenv("JWT_SECRET_KEY")
	if secretKey == "" {
		slog.Error("JWT_SECRET_KEY is not set")
		os.Exit(1)
	}

	expirationStr := os.Getenv("JWT_EXPIRATION")
	if expirationStr == "" {
		expirationStr = "86400"
	}

	expiration, err := strconv.Atoi(expirationStr)
	if err != nil {
		slog.Error("JWT_EXPIRATION is not a valid integer")
		os.Exit(1)
	}

	cookieSecure := productionEnv
	if cookieSecureStr := os.Getenv("JWT_COOKIE_SECURE"); cookieSecureStr != "" {
		parsedCookieSecure, err := strconv.ParseBool(cookieSecureStr)
		if err != nil {
			slog.Error("JWT_COOKIE_SECURE is not a valid boolean")
			os.Exit(1)
		}
		cookieSecure = parsedCookieSecure
	}

	allowedOrigins := os.Getenv("ALLOWED_ORIGINS")
	if allowedOrigins == "" {
		if productionEnv {
			slog.Error("ALLOWED_ORIGINS is not set for production")
			os.Exit(1)
		}

		allowedOrigins = "*"
		slog.Warn("ALLOWED_ORIGINS is empty, using default accept all origins policy")
	}

	mlServerAddress := os.Getenv("ML_SERVER_ADDRESS")
	if mlServerAddress == "" && !productionEnv {
		mlServerAddress = "localhost:8081"
		slog.Warn("ML_SERVER_ADDRESS is not set, using default development address")
	} else if mlServerAddress == "" {
		slog.Error("ML_SERVER_ADDRESS is not set for production")
		os.Exit(1)
	}

	sourceConfigPath := os.Getenv("SOURCES_CONFIG_PATH")
	if sourceConfigPath == "" {
		sourceConfigPath = "configs/source_catalog.json"
	}

	sourceCatalog, err := sourceparser.LoadCatalog(sourceCatalogContent)
	if err != nil {
		slog.Error("failed to load sources config", "path", sourceConfigPath, "error", fmt.Errorf("%w", err))
		os.Exit(1)
	}

	slog.Info("config loaded")

	return Config{
		DB: dbConfig{
			dbHost:     dbHost,
			dbPort:     dbPort,
			dbUser:     dbUser,
			dbPassword: dbPassword,
			dbName:     dbName,
			DSN:        "postgresql://" + dbUser + ":" + dbPassword + "@" + dbHost + ":" + dbPort + "/" + dbName,
		},
		Addr:          addr,
		ProductionEnv: productionEnv,
		Jwt: JWT{
			SecretKey:    secretKey,
			Expiration:   time.Duration(expiration) * time.Second,
			CookieSecure: cookieSecure,
		},
		AllowedOrigins:   strings.Split(allowedOrigins, ","),
		MlServerAddress:  mlServerAddress,
		SourceCatalog:    sourceCatalog,
		SourceConfigPath: sourceConfigPath,
	}
}
