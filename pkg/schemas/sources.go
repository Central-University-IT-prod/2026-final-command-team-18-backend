package schemas

type SourceResponse struct {
	ID       uint   `json:"id" example:"5"`
	Key      string `json:"key" example:"brandradar-rss"`
	URL      string `json:"url" format:"uri" example:"https://example.com/feed"`
	Type     string `json:"type" example:"news"`
	Name     string `json:"name" example:"Example Feed"`
	Interval string `json:"interval" example:"1m0s"`
}

type ListBrandSourcesResponse struct {
	BrandID          uint             `json:"brand_id" example:"1"`
	Sources          []SourceResponse `json:"sources"`
	AvailableSources []SourceResponse `json:"available_sources"`
}

type CreateBrandSourceRequest struct {
	Key string `json:"key" binding:"required,max=100" example:"brandradar-rss" maxLength:"100"`
}

type UpdateBrandSourceRequest struct {
	Key string `json:"key" binding:"required,max=100" example:"brandradar-rss" maxLength:"100"`
}

type BrandSourceMutationResponse struct {
	BrandID uint           `json:"brand_id" example:"1"`
	Source  SourceResponse `json:"source"`
}

type DeleteBrandSourceResponse struct {
	BrandID  uint `json:"brand_id" example:"1"`
	SourceID uint `json:"source_id" example:"5"`
	Success  bool `json:"success" example:"true"`
}
