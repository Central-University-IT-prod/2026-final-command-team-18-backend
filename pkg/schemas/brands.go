package schemas

import "time"

type BrandRef struct {
	ID   uint   `json:"id" example:"1"`
	Name string `json:"name" example:"Acme"`
}

type KeywordResponse struct {
	ID   uint   `json:"id" example:"1"`
	Text string `json:"text" example:"acme"`
}

type BrandAlertsResponse struct {
	Threshold               int64      `json:"threshold" example:"5"`
	Enabled                 bool       `json:"enabled" example:"false"`
	LastNotifiedPeriodStart *time.Time `json:"last_notified_period_start,omitempty" format:"date-time" example:"2026-03-15T09:00:00Z"`
}

type BrandAlertsRequest struct {
	Threshold int64 `json:"threshold" binding:"gte=0" example:"5"`
	Enabled   bool  `json:"enabled" example:"false"`
}

type BrandAlertsUpdateRequest struct {
	Threshold *int64 `json:"threshold,omitempty" binding:"omitempty,gte=0" example:"5"`
	Enabled   *bool  `json:"enabled,omitempty" example:"false"`
}

type BrandResponse struct {
	ID       uint                `json:"id" example:"1"`
	Name     string              `json:"name" example:"Acme"`
	LogoURL  *string             `json:"logo_url,omitempty" format:"uri" example:"https://cdn.example.com/acme.png"`
	Alerts   BrandAlertsResponse `json:"alerts"`
	Keywords []KeywordResponse   `json:"keywords,omitempty"`
}

type ListBrandsResponse struct {
	Brands []BrandResponse `json:"brands"`
}

type CreateBrandRequest struct {
	Name     string              `json:"name" binding:"required,max=255" maxLength:"255"`
	LogoURL  string              `json:"logo_url,omitempty" binding:"omitempty,url,max=2048" format:"uri" maxLength:"2048"`
	Keywords []string            `json:"keywords,omitempty" binding:"omitempty,dive,max=255"`
	Alerts   *BrandAlertsRequest `json:"alerts,omitempty"`
}

type UpdateBrandRequest struct {
	Name     string                    `json:"name" binding:"required,max=255" maxLength:"255"`
	LogoURL  string                    `json:"logo_url,omitempty" binding:"omitempty,url,max=2048" format:"uri" maxLength:"2048"`
	Keywords []string                  `json:"keywords,omitempty" binding:"omitempty,dive,max=255"`
	Alerts   *BrandAlertsUpdateRequest `json:"alerts,omitempty"`
}

type BrandMutationResponse struct {
	Brand BrandResponse `json:"brand"`
}

type DeleteBrandResponse struct {
	ID      uint `json:"id" example:"1"`
	Success bool `json:"success" example:"true"`
}
