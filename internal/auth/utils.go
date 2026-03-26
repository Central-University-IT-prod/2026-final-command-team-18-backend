package auth

import (
	"errors"
	"island/internal/db"
	"island/pkg/schemas"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
)

func CurrentUser(c *gin.Context) (db.User, bool) {
	user, exists := c.Get("user")
	if !exists {
		RespondWithError(c, http.StatusUnauthorized, "Unauthorized")
		return db.User{}, false
	}

	validUser, ok := user.(db.User)
	if !ok {
		RespondWithError(c, http.StatusInternalServerError, "Invalid user type")
		return db.User{}, false
	}

	return validUser, true
}

var setupValidationOnce sync.Once

func emptyResult() gin.H {
	return gin.H{}
}

func RespondWithError(c *gin.Context, code int, message string) {
	c.AbortWithStatusJSON(code, gin.H{
		"error":  message,
		"result": emptyResult(),
	})
}

func RespondWithJSON(c *gin.Context, code int, payload interface{}) {
	c.JSON(code, schemas.Response{
		Error:  "",
		Result: payload,
	})
}

func BindJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		var verrs validator.ValidationErrors
		if errors.As(err, &verrs) {
			details := make([]gin.H, 0, len(verrs))
			for _, fe := range verrs {
				details = append(details, gin.H{
					"field": fe.Field(),
					"rule":  fe.Tag(),
					"param": fe.Param(),
				})
			}

			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error":   "Invalid request payload",
				"details": details,
				"result":  emptyResult(),
			})
			return false
		}

		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
			"error":  "Invalid request payload",
			"result": emptyResult(),
		})
		return false
	}

	return true
}

func SetupValidation() {
	setupValidationOnce.Do(func() {
		engine, ok := binding.Validator.Engine().(*validator.Validate)
		if !ok {
			return
		}

		engine.RegisterTagNameFunc(func(field reflect.StructField) string {
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name == "" || name == "-" {
				return field.Name
			}
			return name
		})
	})
}
