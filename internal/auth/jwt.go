package auth

import (
	"errors"
	"island/internal/db"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type CustomClaims struct {
	UserEmail string      `json:"email,omitempty"`
	UserRole  db.UserRole `json:"role"`
	jwt.RegisteredClaims
}

const (
	DefaultAudience = "defaultAudience"
	DefaultIssuer   = "prod"
)

func CreateJWT(secret []byte, userEmail string, ttl time.Duration, role db.UserRole) (string, error) {
	now := time.Now()

	claims := CustomClaims{
		UserEmail: userEmail,
		UserRole:  role,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    DefaultIssuer,
			Subject:   userEmail,
			Audience:  jwt.ClaimStrings{DefaultAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(secret)
}

var (
	ErrInvalidToken = errors.New("invalid token")
	ErrExpiredToken = errors.New("token is expired")
	ErrUnauthorized = errors.New("unauthorized")
)

func VerifyJWT(secret []byte, tokenString string) (*CustomClaims, error) {
	claims := &CustomClaims{}

	token, err := jwt.ParseWithClaims(
		tokenString,
		claims,
		func(t *jwt.Token) (any, error) {
			if t.Method != jwt.SigningMethodHS256 {
				return nil, ErrInvalidToken
			}
			return secret, nil
		},

		jwt.WithIssuer(DefaultIssuer),
		jwt.WithAudience(DefaultAudience),
		// jwt.WithLeeway(30*time.Second),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, ErrExpiredToken
		}
		return nil, ErrInvalidToken
	}

	if !token.Valid {
		return nil, ErrInvalidToken
	}

	return claims, nil
}
