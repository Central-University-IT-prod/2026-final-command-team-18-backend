package schemas

type ErrorDetail struct {
	Field string `json:"field" example:"email"`
	Rule  string `json:"rule" example:"email"`
	Param string `json:"param,omitempty" example:"8"`
}

type ErrorResponse struct {
	Error   string        `json:"error" example:"Invalid request payload"`
	Details []ErrorDetail `json:"details,omitempty"`
	Result  interface{}   `json:"result" swaggertype:"object"`
}

type Response struct {
	Error  string      `json:"error" example:""`
	Result interface{} `json:"result" swaggertype:"object"`
}

type HealthResponse struct {
	Status string `json:"status" example:"ok"`
}
