package auth

import (
	"errors"
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"island/internal/db"
)

func JWTAuthMiddleware(secretKey []byte, gormDB *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := TokenFromRequest(c)
		if token == "" {
			RespondWithError(c, 401, "Authentication cookie is required")
			return
		}

		claims, err := VerifyJWT(secretKey, token)
		if err != nil {
			RespondWithError(c, 401, err.Error())
			return
		}

		identity := strings.TrimSpace(claims.UserEmail)
		if identity == "" {
			identity = strings.TrimSpace(claims.Subject)
		}
		if identity == "" || !strings.Contains(identity, "@") {
			RespondWithError(c, 401, ErrInvalidToken.Error())
			return
		}

		var user db.User
		result := gormDB.Where("email = ?", identity).First(&user)
		if result.Error != nil {
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				RespondWithError(c, 401, ErrUnauthorized.Error())
				return
			}

			RespondWithError(c, 500, "Failed to load user")
			return
		}

		c.Set("userID", fmt.Sprintf("%d", user.ID))
		c.Set("userEmail", user.Email)
		c.Set("user", user)
		c.Set("userRole", user.Role)

		c.Next()
	}
}

func AdminAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		user, exists := c.Get("user")
		if !exists {
			RespondWithError(c, 401, "Unauthorized")
			return
		}

		validUser, ok := user.(db.User)
		if !ok {
			RespondWithError(c, 500, "Invalid user type")
			return
		}

		if validUser.Role != db.UserRoleAdmin {
			RespondWithError(c, 403, "Forbidden")
			return
		}

		c.Next()
	}
}
