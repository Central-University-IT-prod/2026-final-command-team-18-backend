package schemas

import "time"

type MLStatusResponse struct {
	JobID      uint       `json:"job_id" example:"12"`
	State      string     `json:"state" example:"in_progress"`
	Reason     string     `json:"reason,omitempty" example:"ml timeout"`
	StartedAt  *time.Time `json:"started_at,omitempty" format:"date-time"`
	FinishedAt *time.Time `json:"finished_at,omitempty" format:"date-time"`
}

type TopicResponse struct {
	ID            uint       `json:"id" example:"10"`
	BrandID       uint       `json:"brand_id" example:"1"`
	Name          string     `json:"name" example:"Customer support"`
	Score         int64      `json:"score" example:"78"`
	Confidence    float64    `json:"confidence" example:"0.22"`
	MessageCount  int64      `json:"message_count" example:"12"`
	LastMessageAt *time.Time `json:"last_message_at,omitempty" format:"date-time" example:"2026-03-15T09:00:00Z"`
}

type AlertNotificationResponse struct {
	Threshold    int64 `json:"threshold" example:"5"`
	MessageCount int64 `json:"message_count" example:"9"`
}

type ListBrandTopicsGraphDataPoint struct {
	Timestamp    int64 `json:"timestamp" example:"1700000000"`
	MessageCount int64 `json:"message_count" example:"12"`
}

type GetBrandGraphResponse struct {
	BrandID   uint                            `json:"brand_id" example:"1"`
	GraphData []ListBrandTopicsGraphDataPoint `json:"graph_data"`
}

type ListBrandTopicsResponse struct {
	BrandID       uint                        `json:"brand_id" example:"1"`
	Topics        []TopicResponse             `json:"topics"`
	Notifications []AlertNotificationResponse `json:"notifications"`
	Refreshing    bool                        `json:"refreshing" example:"false"`
	MLStatus      MLStatusResponse            `json:"ml_status"`
}

type MessageResponse struct {
	ID          uint       `json:"id" example:"101"`
	URL         string     `json:"url" format:"uri" example:"https://example.com/posts/101"`
	SourceKey   string     `json:"source_key" example:"brandradar-telegram"`
	Body        string     `json:"body" example:"I have been waiting three days for a response from support and still do not have a resolution."`
	Title       string     `json:"title" example:"Support replies are too slow"`
	PublishedAt *time.Time `json:"published_at,omitempty" format:"date-time" example:"2026-03-15T09:00:00Z"`
	Score       float64    `json:"score" example:"0.91"`
}

type TopicMessagesResponse struct {
	BrandID  uint              `json:"brand_id" example:"1"`
	Topic    TopicResponse     `json:"topic"`
	Messages []MessageResponse `json:"messages"`
}

type TopicScoreResponse struct {
	BrandID uint  `json:"brand_id" example:"1"`
	TopicID uint  `json:"topic_id" example:"10"`
	Score   int64 `json:"score" example:"87"`
}
