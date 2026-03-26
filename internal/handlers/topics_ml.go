package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"island/internal/db"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type inferTopicsRequest struct {
	RequestID                 string         `json:"request_id"`
	Brand                     inferBrand     `json:"brand"`
	Messages                  []inferMessage `json:"messages"`
	ReturnMentions            bool           `json:"return_mentions"`
	MaxRepresentativeMessages int            `json:"max_representative_messages"`
}

type inferBrand struct {
	BrandID       string   `json:"brand_id"`
	CanonicalName string   `json:"canonical_name"`
	Aliases       []string `json:"aliases"`
}

type inferMessage struct {
	MessageID   string    `json:"message_id"`
	Title       string    `json:"title,omitempty"`
	Text        string    `json:"text,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
	SourceType  string    `json:"source_type,omitempty"`
	MessageType string    `json:"message_type,omitempty"`
	URL         string    `json:"url,omitempty"`
}

type inferTopicsResponse struct {
	Status string            `json:"status"`
	Result inferTopicsResult `json:"result"`
	Error  string            `json:"error"`
}

type inferTopicsResult struct {
	Topics   []mlTopic   `json:"events"`
	Mentions []mlMention `json:"mentions"`
}

type mlTopic struct {
	Score                  float64                 `json:"risk_score"`
	RepresentativeMessages []representativeMessage `json:"representative_messages"`
	MentionIDs             []string                `json:"mention_ids"`
}

type mlMention struct {
	MessageID string  `json:"message_id"`
	Score     float64 `json:"risk_score"`
}

type representativeMessage struct {
	Text string `json:"text,omitempty"`
}

func (h *TopicsHandler) inferBrandTopics(ctx context.Context, brand db.Brand, brandMessages []db.BrandMessage) (inferTopicsResult, error) {
	if len(brandMessages) == 0 {
		return inferTopicsResult{}, nil
	}
	if h.mlBaseURL == "" {
		return inferTopicsResult{}, errors.New("ml server address is empty")
	}

	payload := inferTopicsRequest{
		RequestID:                 fmt.Sprintf("brand-topics-%d-%d", brand.ID, time.Now().UnixNano()),
		Brand:                     buildInferBrand(brand),
		Messages:                  make([]inferMessage, 0, len(brandMessages)),
		ReturnMentions:            true,
		MaxRepresentativeMessages: 3,
	}

	for _, link := range brandMessages {
		var timestamp time.Time
		if link.Message.PublishedAt != nil {
			timestamp = link.Message.PublishedAt.UTC()
		}
		if timestamp.IsZero() {
			timestamp = link.CreatedAt.UTC()
		}
		if timestamp.IsZero() {
			timestamp = time.Now().UTC()
		}

		payload.Messages = append(payload.Messages, inferMessage{
			MessageID:   strconv.FormatUint(uint64(link.Message.ID), 10),
			Title:       strings.TrimSpace(link.Message.Title),
			Text:        strings.TrimSpace(link.Message.Body),
			Timestamp:   timestamp,
			SourceType:  link.Message.SourceKey,
			MessageType: "post",
			URL:         link.Message.URL,
		})
	}

	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(payload); err != nil {
		return inferTopicsResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.mlBaseURL+"/events:infer", &body)
	if err != nil {
		return inferTopicsResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := h.mlHTTPClient.Do(req)
	if err != nil {
		return inferTopicsResult{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return inferTopicsResult{}, fmt.Errorf("ml server returned %s", resp.Status)
	}

	// read, err := io.ReadAll(resp.Body)
	// if err != nil {
	// 	return inferTopicsResult{}, err
	// }
	// fmt.Println(string(read))

	var mlResp inferTopicsResponse
	if err := json.NewDecoder(resp.Body).Decode(&mlResp); err != nil {
		return inferTopicsResult{}, err
	}

	if mlResp.Status != "ok" {
		if message := strings.TrimSpace(mlResp.Error); message != "" {
			return inferTopicsResult{}, errors.New(message)
		}
		return inferTopicsResult{}, fmt.Errorf("ml server returned status %q", mlResp.Status)
	}

	return mlResp.Result, nil
}

func buildInferBrand(brand db.Brand) inferBrand {
	aliases := make([]string, 0, len(brand.Keywords)+1)
	seen := map[string]struct{}{}

	addAlias := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		key := strings.ToLower(value)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		aliases = append(aliases, value)
	}

	addAlias(brand.Name)
	for _, keyword := range brand.Keywords {
		addAlias(keyword.Text)
	}

	return inferBrand{
		BrandID:       strconv.FormatUint(uint64(brand.ID), 10),
		CanonicalName: brand.Name,
		Aliases:       aliases,
	}
}

func topicScore(topic mlTopic) int64 {
	return 100 - clampScore(topic.Score*100)
}

func topicName(topic mlTopic, fallback string) string {
	for _, message := range topic.RepresentativeMessages {
		line := cleanTopicText(message.Text)
		if line == "" {
			continue
		}
		if newline := strings.Index(line, "\n"); newline >= 0 {
			line = cleanTopicText(line[:newline])
		}
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) > maxTopicPreviewRunes {
			line = truncateTopicText(line, maxTopicPreviewRunes) + "..."
		}
		return line
	}

	return fallback
}

func normalizeMLBaseURL(baseURL string) string {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return ""
	}
	if !strings.Contains(baseURL, "://") {
		baseURL = "http://" + baseURL
	}
	return strings.TrimRight(baseURL, "/")
}

func clampScore(value float64) int64 {
	switch {
	case value <= 0:
		return 0
	case value >= 100:
		return 100
	default:
		return int64(value + 0.5)
	}
}
