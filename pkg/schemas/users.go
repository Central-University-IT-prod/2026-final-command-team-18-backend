package schemas

import (
	"island/internal/db"
	"time"
)

type SignUpRequest struct {
	Name     string `json:"name" binding:"required,max=100" maxLength:"100"`
	Email    string `json:"email" binding:"required,email,max=255" format:"email" maxLength:"255"`
	Password string `json:"password" binding:"required,min=8,max=72" minLength:"8" maxLength:"72"`
}

type SignUpResponse struct {
	ID      uint   `json:"id"`
	Token   string `json:"token"`
	Success bool   `json:"success"`
}

type LoginRequest struct {
	Email    string `json:"email" binding:"required,email,max=255" format:"email" maxLength:"255"`
	Password string `json:"password" binding:"required,max=72" maxLength:"72"`
}

type LoginResponse struct {
	Success bool   `json:"success"`
	Token   string `json:"token,omitempty"`
}

type GetProfileResponse struct {
	ID        uint      `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at" format:"date-time"`
}

type GetAdminResponse struct {
	ID   uint        `json:"id"`
	Role db.UserRole `json:"role"`
}

type LogoutResponse struct {
	Success bool `json:"success"`
}
