package handlers

import (
	"errors"

	"island/internal/auth"
	"island/internal/config"
	"island/internal/db"
	"island/pkg/schemas"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type UserHandler struct {
	cfg config.Config
	db  *gorm.DB
}

func NewUsersHandler(cfg config.Config, db *gorm.DB) *UserHandler {
	return &UserHandler{
		cfg: cfg,
		db:  db,
	}
}

// SignUp godoc
// @Summary Create an account
// @Description Registers a new user and sets a JWT auth cookie
// @Tags auth
// @Accept json
// @Produce json
// @Param payload body schemas.SignUpRequest true "Sign up payload"
// @Success 201 {object} schemas.Response{result=schemas.SignUpResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 409 {object} schemas.ErrorResponse
// @Failure 429 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /auth/signup [post]
func (h *UserHandler) SignUp(c *gin.Context) {
	var req schemas.SignUpRequest
	if !auth.BindJSON(c, &req) {
		return
	}

	passwordHash, err := auth.HashPassword(req.Password)
	if err != nil {
		if errors.Is(err, auth.ErrPasswordTooLong) {
			auth.RespondWithError(c, 400, "Password must not exceed 72 bytes")
			return
		}
		auth.RespondWithError(c, 500, "Failed to hash password")
		return
	}

	user := db.User{
		Name:     req.Name,
		Email:    req.Email,
		Password: passwordHash,
	}

	err = h.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
			return err
		}

		var numUsers int64
		if err := tx.Model(&db.User{}).Count(&numUsers).Error; err != nil {
			return err
		}

		role := db.UserRoleRegular
		if numUsers == 0 {
			role = db.UserRoleAdmin
		}

		user.Role = role
		return tx.Create(&user).Error
	})
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			auth.RespondWithError(c, 409, "Email already in use")
			return
		}
		auth.RespondWithError(c, 500, "Failed to create user")
		return
	}

	token, err := auth.CreateJWT([]byte(h.cfg.Jwt.SecretKey), user.Email, h.cfg.Jwt.Expiration, user.Role)
	if err != nil {
		auth.RespondWithError(c, 500, "Failed to create JWT token")
		return
	}

	auth.SetAuthCookie(c, token, h.cfg.Jwt.Expiration, h.cfg.Jwt.CookieSecure)

	auth.RespondWithJSON(c, 201, schemas.SignUpResponse{
		ID:      user.ID,
		Success: true,
		Token:   token,
	})
}

// Login godoc
// @Summary Log in
// @Description Authenticates a user and sets a JWT auth cookie
// @Tags auth
// @Accept json
// @Produce json
// @Param payload body schemas.LoginRequest true "Login payload"
// @Success 200 {object} schemas.Response{result=schemas.LoginResponse}
// @Failure 400 {object} schemas.ErrorResponse
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 429 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /auth/login [post]
func (h *UserHandler) Login(c *gin.Context) {
	var req schemas.LoginRequest
	if !auth.BindJSON(c, &req) {
		return
	}

	var user db.User
	result := h.db.Where("email = ?", req.Email).First(&user)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			auth.RespondWithError(c, 401, "Invalid email or password")
			return
		}
		auth.RespondWithError(c, 500, "Failed to query user")
		return
	}

	match, err := auth.ComparePasswordHash(req.Password, user.Password)
	if err != nil {
		if errors.Is(err, auth.ErrPasswordTooLong) {
			auth.RespondWithError(c, 401, "Invalid email or password")
			return
		}
		auth.RespondWithError(c, 500, "Failed to compare password")
		return
	}
	if !match {
		auth.RespondWithError(c, 401, "Invalid email or password")
		return
	}

	token, err := auth.CreateJWT([]byte(h.cfg.Jwt.SecretKey), user.Email, h.cfg.Jwt.Expiration, user.Role)
	if err != nil {
		auth.RespondWithError(c, 500, "Failed to create JWT token")
		return
	}

	auth.SetAuthCookie(c, token, h.cfg.Jwt.Expiration, h.cfg.Jwt.CookieSecure)

	auth.RespondWithJSON(c, 200, schemas.LoginResponse{
		Success: true,
		Token:   token,
	})
}

// Logout godoc
// @Summary Log out
// @Description Clears the JWT auth cookie on the client. This endpoint does not revoke bearer tokens.
// @Tags auth
// @Produce json
// @Success 200 {object} schemas.Response{result=schemas.LogoutResponse}
// @Failure 429 {object} schemas.ErrorResponse
// @Router /auth/logout [post]
func (h *UserHandler) Logout(c *gin.Context) {
	auth.ClearAuthCookie(c, h.cfg.Jwt.CookieSecure)

	auth.RespondWithJSON(c, 200, schemas.LogoutResponse{
		Success: true,
	})
}

// GetProfile godoc
// @Summary Get the current user
// @Description Returns the authenticated user profile
// @Tags users
// @Produce json
// @Security BearerAuth
// @Success 200 {object} schemas.Response{result=schemas.GetProfileResponse}
// @Failure 401 {object} schemas.ErrorResponse
// @Failure 500 {object} schemas.ErrorResponse
// @Router /me [get]
func (h *UserHandler) GetProfile(c *gin.Context) {
	user, exists := c.Get("user")
	if !exists {
		auth.RespondWithError(c, 401, "Unauthorized")
		return
	}

	validUser, ok := user.(db.User)
	if !ok {
		auth.RespondWithError(c, 500, "Invalid user type")
		return
	}

	auth.RespondWithJSON(c, 200, schemas.GetProfileResponse{
		ID:        validUser.ID,
		Name:      validUser.Name,
		Email:     validUser.Email,
		CreatedAt: validUser.CreatedAt,
	})
}
