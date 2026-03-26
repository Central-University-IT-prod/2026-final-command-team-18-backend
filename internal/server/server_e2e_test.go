package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"island/internal/config"
	"island/internal/db"

	"gorm.io/gorm"
)

type e2eEnv struct {
	server *httptest.Server
	db     *gorm.DB
}

type apiEnvelope struct {
	Error   string           `json:"error"`
	Result  json.RawMessage  `json:"result"`
	Details []apiErrorDetail `json:"details,omitempty"`
}

type apiErrorDetail struct {
	Field string `json:"field"`
	Rule  string `json:"rule"`
	Param string `json:"param"`
}

func TestE2EHealthz(t *testing.T) {
	env := newE2EEnv(t)

	resp := env.do(t, env.newClient(t), http.MethodGet, "/v1/healthz", nil)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	var payload struct {
		Status string `json:"status"`
	}
	decodeJSON(t, resp.Body, &payload)

	if payload.Status != "ok" {
		t.Fatalf("status = %q, want %q", payload.Status, "ok")
	}
}

func TestE2EAuthLifecycle(t *testing.T) {
	env := newE2EEnv(t)
	client := env.newClient(t)

	signUpResp := env.do(t, client, http.MethodPost, "/v1/auth/signup", map[string]any{
		"name":     "Auth User",
		"email":    "admin@example.com",
		"password": "password123",
	})
	defer signUpResp.Body.Close()

	if signUpResp.StatusCode != http.StatusCreated {
		t.Fatalf("signup status = %d, want %d", signUpResp.StatusCode, http.StatusCreated)
	}

	var signUpPayload struct {
		ID      uint   `json:"id"`
		Token   string `json:"token"`
		Success bool   `json:"success"`
	}
	decodeResult(t, signUpResp.Body, &signUpPayload)

	if signUpPayload.ID == 0 {
		t.Fatal("signup returned zero user id")
	}
	if !signUpPayload.Success {
		t.Fatal("signup success = false, want true")
	}
	if signUpPayload.Token == "" {
		t.Fatal("signup returned empty token")
	}

	meResp := env.do(t, client, http.MethodGet, "/v1/me", nil)
	defer meResp.Body.Close()

	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("/me status = %d, want %d", meResp.StatusCode, http.StatusOK)
	}

	var mePayload struct {
		ID    uint   `json:"id"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	decodeResult(t, meResp.Body, &mePayload)

	if mePayload.Name != "Auth User" || mePayload.Email != "admin@example.com" {
		t.Fatalf("/me payload = %+v, want signed up user", mePayload)
	}

	logoutResp := env.do(t, client, http.MethodPost, "/v1/auth/logout", nil)
	defer logoutResp.Body.Close()

	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d, want %d", logoutResp.StatusCode, http.StatusOK)
	}

	unauthorizedResp := env.do(t, client, http.MethodGet, "/v1/me", nil)
	defer unauthorizedResp.Body.Close()

	if unauthorizedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("post-logout /me status = %d, want %d", unauthorizedResp.StatusCode, http.StatusUnauthorized)
	}
}

func TestE2EAuthValidationAndInvalidCredentials(t *testing.T) {
	env := newE2EEnv(t)
	client := env.newClient(t)

	invalidSignupResp := env.do(t, client, http.MethodPost, "/v1/auth/signup", map[string]any{
		"name":     "",
		"email":    "not-an-email",
		"password": "short",
	})
	defer invalidSignupResp.Body.Close()

	if invalidSignupResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid signup status = %d, want %d", invalidSignupResp.StatusCode, http.StatusBadRequest)
	}

	envelope := decodeEnvelope(t, invalidSignupResp.Body)
	if envelope.Error != "Invalid request payload" {
		t.Fatalf("invalid signup error = %q, want %q", envelope.Error, "Invalid request payload")
	}
	assertHasValidationError(t, envelope.Details, "name", "required")
	assertHasValidationError(t, envelope.Details, "email", "email")
	assertHasValidationError(t, envelope.Details, "password", "min")

	signUpResp := env.do(t, client, http.MethodPost, "/v1/auth/signup", map[string]any{
		"name":     "Login User",
		"email":    "login@example.com",
		"password": "password123",
	})
	defer signUpResp.Body.Close()

	if signUpResp.StatusCode != http.StatusCreated {
		t.Fatalf("signup status = %d, want %d", signUpResp.StatusCode, http.StatusCreated)
	}

	badLoginClient := env.newClient(t)
	badLoginResp := env.do(t, badLoginClient, http.MethodPost, "/v1/auth/login", map[string]any{
		"email":    "login@example.com",
		"password": "wrong-password",
	})
	defer badLoginResp.Body.Close()

	if badLoginResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad login status = %d, want %d", badLoginResp.StatusCode, http.StatusUnauthorized)
	}

	brandsResp := env.do(t, env.newClient(t), http.MethodGet, "/v1/brands", nil)
	defer brandsResp.Body.Close()

	if brandsResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized /brands status = %d, want %d", brandsResp.StatusCode, http.StatusUnauthorized)
	}
}

func TestE2EBrandsCRUDIncludesAlertSettings(t *testing.T) {
	env := newE2EEnv(t)
	ownerClient := env.newClient(t)
	otherClient := env.newClient(t)

	signUpAndDiscardResult(t, env, ownerClient, "owner@example.com")
	signUpAndDiscardResult(t, env, otherClient, "other@example.com")

	invalidBrandResp := env.do(t, ownerClient, http.MethodPost, "/v1/brands", map[string]any{
		"name": "Bad Brand",
		"alerts": map[string]any{
			"threshold": -1,
		},
	})
	defer invalidBrandResp.Body.Close()

	if invalidBrandResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid brand status = %d, want %d", invalidBrandResp.StatusCode, http.StatusBadRequest)
	}

	invalidBrandEnvelope := decodeEnvelope(t, invalidBrandResp.Body)
	assertHasValidationError(t, invalidBrandEnvelope.Details, "threshold", "gte")

	createBrandResp := env.do(t, ownerClient, http.MethodPost, "/v1/brands", map[string]any{
		"name":     "  Acme  ",
		"logo_url": "https://example.com/logo.png",
		"keywords": []string{"acme", " acme ", "rocket"},
		"alerts": map[string]any{
			"threshold": 5,
			"enabled":   true,
		},
	})
	defer createBrandResp.Body.Close()

	if createBrandResp.StatusCode != http.StatusCreated {
		t.Fatalf("create brand status = %d, want %d", createBrandResp.StatusCode, http.StatusCreated)
	}

	var createBrandPayload struct {
		Brand struct {
			ID     uint `json:"id"`
			Alerts struct {
				Threshold int64 `json:"threshold"`
				Enabled   bool  `json:"enabled"`
			} `json:"alerts"`
			Keywords []struct {
				Text string `json:"text"`
			} `json:"keywords"`
		} `json:"brand"`
	}
	decodeResult(t, createBrandResp.Body, &createBrandPayload)

	if createBrandPayload.Brand.ID == 0 {
		t.Fatal("create brand returned zero id")
	}
	if got := len(createBrandPayload.Brand.Keywords); got != 2 {
		t.Fatalf("keyword count = %d, want %d", got, 2)
	}
	if createBrandPayload.Brand.Alerts.Threshold != 5 {
		t.Fatalf("created brand alerts.threshold = %d, want %d", createBrandPayload.Brand.Alerts.Threshold, 5)
	}
	if !createBrandPayload.Brand.Alerts.Enabled {
		t.Fatal("created brand alerts.enabled = false, want true")
	}

	listBrandsResp := env.do(t, ownerClient, http.MethodGet, "/v1/brands", nil)
	defer listBrandsResp.Body.Close()

	if listBrandsResp.StatusCode != http.StatusOK {
		t.Fatalf("list brands status = %d, want %d", listBrandsResp.StatusCode, http.StatusOK)
	}

	var listBrandsPayload struct {
		Brands []struct {
			ID     uint `json:"id"`
			Alerts struct {
				Threshold int64 `json:"threshold"`
				Enabled   bool  `json:"enabled"`
			} `json:"alerts"`
		} `json:"brands"`
	}
	decodeResult(t, listBrandsResp.Body, &listBrandsPayload)

	if got := len(listBrandsPayload.Brands); got != 1 {
		t.Fatalf("brand count = %d, want %d", got, 1)
	}
	if listBrandsPayload.Brands[0].Alerts.Threshold != 5 {
		t.Fatalf("listed brand alerts.threshold = %d, want %d", listBrandsPayload.Brands[0].Alerts.Threshold, 5)
	}
	if !listBrandsPayload.Brands[0].Alerts.Enabled {
		t.Fatal("listed brand alerts.enabled = false, want true")
	}

	updateThreshold := int64(10)
	updateAlertsEnabled := false
	updateBrandResp := env.do(t, ownerClient, http.MethodPut, fmt.Sprintf("/v1/brands/%d", createBrandPayload.Brand.ID), map[string]any{
		"name":     "Acme Updated",
		"logo_url": "https://example.com/logo-updated.png",
		"keywords": []string{"acme", "support"},
		"alerts": map[string]any{
			"threshold": updateThreshold,
			"enabled":   updateAlertsEnabled,
		},
	})
	defer updateBrandResp.Body.Close()

	if updateBrandResp.StatusCode != http.StatusOK {
		t.Fatalf("update brand status = %d, want %d", updateBrandResp.StatusCode, http.StatusOK)
	}

	var updateBrandPayload struct {
		Brand struct {
			Name   string `json:"name"`
			Alerts struct {
				Threshold int64 `json:"threshold"`
				Enabled   bool  `json:"enabled"`
			} `json:"alerts"`
		} `json:"brand"`
	}
	decodeResult(t, updateBrandResp.Body, &updateBrandPayload)

	if updateBrandPayload.Brand.Name != "Acme Updated" {
		t.Fatalf("updated brand name = %q, want %q", updateBrandPayload.Brand.Name, "Acme Updated")
	}
	if updateBrandPayload.Brand.Alerts.Threshold != updateThreshold {
		t.Fatalf("updated brand alerts.threshold = %d, want %d", updateBrandPayload.Brand.Alerts.Threshold, updateThreshold)
	}
	if updateBrandPayload.Brand.Alerts.Enabled != updateAlertsEnabled {
		t.Fatalf("updated brand alerts.enabled = %v, want %v", updateBrandPayload.Brand.Alerts.Enabled, updateAlertsEnabled)
	}

	getBrandResp := env.do(t, ownerClient, http.MethodGet, fmt.Sprintf("/v1/brands/%d", createBrandPayload.Brand.ID), nil)
	defer getBrandResp.Body.Close()

	if getBrandResp.StatusCode != http.StatusOK {
		t.Fatalf("get brand status = %d, want %d", getBrandResp.StatusCode, http.StatusOK)
	}

	var getBrandPayload struct {
		Name   string `json:"name"`
		Alerts struct {
			Threshold               int64      `json:"threshold"`
			Enabled                 bool       `json:"enabled"`
			LastNotifiedPeriodStart *time.Time `json:"last_notified_period_start"`
		} `json:"alerts"`
	}
	decodeResult(t, getBrandResp.Body, &getBrandPayload)

	if getBrandPayload.Alerts.Threshold != updateThreshold {
		t.Fatalf("get brand alerts.threshold = %d, want %d", getBrandPayload.Alerts.Threshold, updateThreshold)
	}
	if getBrandPayload.Alerts.Enabled != updateAlertsEnabled {
		t.Fatalf("get brand alerts.enabled = %v, want %v", getBrandPayload.Alerts.Enabled, updateAlertsEnabled)
	}
	if getBrandPayload.Alerts.LastNotifiedPeriodStart != nil {
		t.Fatal("get brand alerts.last_notified_period_start != nil, want nil")
	}

	forbiddenGetBrandResp := env.do(t, otherClient, http.MethodGet, fmt.Sprintf("/v1/brands/%d", createBrandPayload.Brand.ID), nil)
	defer forbiddenGetBrandResp.Body.Close()

	if forbiddenGetBrandResp.StatusCode != http.StatusNotFound {
		t.Fatalf("other user get brand status = %d, want %d", forbiddenGetBrandResp.StatusCode, http.StatusNotFound)
	}

	missingBrandResp := env.do(t, ownerClient, http.MethodPut, "/v1/brands/999999", map[string]any{
		"name": "Missing brand",
		"alerts": map[string]any{
			"threshold": 1,
		},
	})
	defer missingBrandResp.Body.Close()

	if missingBrandResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing brand status = %d, want %d", missingBrandResp.StatusCode, http.StatusNotFound)
	}
}

func TestE2EBrandOwnershipIsolationAcrossResources(t *testing.T) {
	env := newE2EEnv(t)
	ownerClient := env.newClient(t)
	otherClient := env.newClient(t)

	signUpAndDiscardResult(t, env, ownerClient, "owner-isolation@example.com")
	signUpAndDiscardResult(t, env, otherClient, "other-isolation@example.com")

	ownerBrandID := createBrandAndDecodeID(t, env, ownerClient, "Owner Brand")
	otherBrandID := createBrandAndDecodeID(t, env, otherClient, "Other Brand")

	ownerListResp := env.do(t, ownerClient, http.MethodGet, "/v1/brands", nil)
	defer ownerListResp.Body.Close()

	if ownerListResp.StatusCode != http.StatusOK {
		t.Fatalf("owner list brands status = %d, want %d", ownerListResp.StatusCode, http.StatusOK)
	}

	var ownerListPayload struct {
		Brands []struct {
			ID uint `json:"id"`
		} `json:"brands"`
	}
	decodeResult(t, ownerListResp.Body, &ownerListPayload)

	if got := len(ownerListPayload.Brands); got != 1 {
		t.Fatalf("owner brand count = %d, want %d", got, 1)
	}
	if ownerListPayload.Brands[0].ID != ownerBrandID {
		t.Fatalf("owner brand id = %d, want %d", ownerListPayload.Brands[0].ID, ownerBrandID)
	}

	otherListResp := env.do(t, otherClient, http.MethodGet, "/v1/brands", nil)
	defer otherListResp.Body.Close()

	if otherListResp.StatusCode != http.StatusOK {
		t.Fatalf("other list brands status = %d, want %d", otherListResp.StatusCode, http.StatusOK)
	}

	var otherListPayload struct {
		Brands []struct {
			ID uint `json:"id"`
		} `json:"brands"`
	}
	decodeResult(t, otherListResp.Body, &otherListPayload)

	if got := len(otherListPayload.Brands); got != 1 {
		t.Fatalf("other brand count = %d, want %d", got, 1)
	}
	if otherListPayload.Brands[0].ID != otherBrandID {
		t.Fatalf("other brand id = %d, want %d", otherListPayload.Brands[0].ID, otherBrandID)
	}

	if err := env.db.Model(&db.Brand{}).
		Where("id = ?", ownerBrandID).
		Updates(map[string]any{
			"topics_dirty":      false,
			"topics_refreshing": false,
		}).Error; err != nil {
		t.Fatalf("mark owner brand topics clean: %v", err)
	}

	message := db.Message{
		URL:         "https://example.com/owner-topic",
		SourceKey:   "brandradar-rss",
		Title:       "Owner Topic Title",
		Body:        "Owner Topic Body",
		PublishedAt: timePtr(time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Hour)),
	}
	if err := env.db.Create(&message).Error; err != nil {
		t.Fatalf("create owner message: %v", err)
	}

	topic := db.Topic{
		BrandID: ownerBrandID,
		Name:    "Owner Topic",
		Score:   77,
	}
	if err := env.db.Create(&topic).Error; err != nil {
		t.Fatalf("create owner topic: %v", err)
	}

	if err := env.db.Create(&db.BrandMessage{
		BrandID:   ownerBrandID,
		MessageID: message.ID,
		Score:     0.91,
		CreatedAt: time.Now().UTC(),
	}).Error; err != nil {
		t.Fatalf("create owner brand message: %v", err)
	}

	if err := env.db.Create(&db.TopicMessage{
		TopicID:   topic.ID,
		MessageID: message.ID,
	}).Error; err != nil {
		t.Fatalf("create owner topic message: %v", err)
	}

	secondTopic := db.Topic{
		BrandID: ownerBrandID,
		Name:    "Owner Topic 2",
		Score:   42,
	}
	if err := env.db.Create(&secondTopic).Error; err != nil {
		t.Fatalf("create owner second topic: %v", err)
	}

	if err := env.db.Create(&db.TopicMessage{
		TopicID:   secondTopic.ID,
		MessageID: message.ID,
	}).Error; err != nil {
		t.Fatalf("create owner second topic message: %v", err)
	}

	ownerGraphResp := env.do(t, ownerClient, http.MethodGet, fmt.Sprintf("/v1/brands/%d/graph", ownerBrandID), nil)
	defer ownerGraphResp.Body.Close()

	if ownerGraphResp.StatusCode != http.StatusOK {
		t.Fatalf("owner graph status = %d, want %d", ownerGraphResp.StatusCode, http.StatusOK)
	}

	var ownerGraphPayload struct {
		GraphData []struct {
			Timestamp    int64 `json:"timestamp"`
			MessageCount int64 `json:"message_count"`
		} `json:"graph_data"`
	}
	decodeResult(t, ownerGraphResp.Body, &ownerGraphPayload)
	if got := len(ownerGraphPayload.GraphData); got != 1 {
		t.Fatalf("owner graph point count = %d, want %d", got, 1)
	}
	if message.PublishedAt == nil {
		t.Fatal("owner message published_at = nil, want timestamp")
	}
	if ownerGraphPayload.GraphData[0].Timestamp != message.PublishedAt.Unix() {
		t.Fatalf("owner graph timestamp = %d, want %d", ownerGraphPayload.GraphData[0].Timestamp, message.PublishedAt.Unix())
	}
	if ownerGraphPayload.GraphData[0].MessageCount != 1 {
		t.Fatalf("owner graph message_count = %d, want %d", ownerGraphPayload.GraphData[0].MessageCount, 1)
	}

	ownerTopicMessagesResp := env.do(t, ownerClient, http.MethodGet, fmt.Sprintf("/v1/brands/%d/topics/%d", ownerBrandID, topic.ID), nil)
	defer ownerTopicMessagesResp.Body.Close()

	if ownerTopicMessagesResp.StatusCode != http.StatusOK {
		t.Fatalf("owner topic messages status = %d, want %d", ownerTopicMessagesResp.StatusCode, http.StatusOK)
	}

	var ownerTopicMessagesPayload struct {
		Messages []struct {
			ID          uint       `json:"id"`
			PublishedAt *time.Time `json:"published_at"`
			Score       float64    `json:"score"`
		} `json:"messages"`
	}
	decodeResult(t, ownerTopicMessagesResp.Body, &ownerTopicMessagesPayload)
	if got := len(ownerTopicMessagesPayload.Messages); got != 1 {
		t.Fatalf("owner topic message count = %d, want %d", got, 1)
	}
	if ownerTopicMessagesPayload.Messages[0].ID != message.ID {
		t.Fatalf("owner topic message id = %d, want %d", ownerTopicMessagesPayload.Messages[0].ID, message.ID)
	}
	if ownerTopicMessagesPayload.Messages[0].PublishedAt == nil {
		t.Fatal("owner topic message published_at = nil, want timestamp")
	}
	if !ownerTopicMessagesPayload.Messages[0].PublishedAt.Equal(*message.PublishedAt) {
		t.Fatalf("owner topic message published_at = %s, want %s", ownerTopicMessagesPayload.Messages[0].PublishedAt.Format(time.RFC3339), message.PublishedAt.Format(time.RFC3339))
	}
	if ownerTopicMessagesPayload.Messages[0].Score != 0.91 {
		t.Fatalf("owner topic message score = %v, want %v", ownerTopicMessagesPayload.Messages[0].Score, 0.91)
	}

	cases := []struct {
		name    string
		method  string
		path    string
		payload any
	}{
		{
			name:   "get brand",
			method: http.MethodGet,
			path:   fmt.Sprintf("/v1/brands/%d", ownerBrandID),
		},
		{
			name:   "update brand",
			method: http.MethodPut,
			path:   fmt.Sprintf("/v1/brands/%d", ownerBrandID),
			payload: map[string]any{
				"name": "Hijacked Brand",
			},
		},
		{
			name:   "delete brand",
			method: http.MethodDelete,
			path:   fmt.Sprintf("/v1/brands/%d", ownerBrandID),
		},
		{
			name:   "list sources",
			method: http.MethodGet,
			path:   fmt.Sprintf("/v1/brands/%d/sources", ownerBrandID),
		},
		{
			name:   "create source",
			method: http.MethodPost,
			path:   fmt.Sprintf("/v1/brands/%d/sources", ownerBrandID),
			payload: map[string]any{
				"key": "brandradar-rss",
			},
		},
		{
			name:   "update source",
			method: http.MethodPut,
			path:   fmt.Sprintf("/v1/brands/%d/sources/1", ownerBrandID),
			payload: map[string]any{
				"key": "brandradar-web",
			},
		},
		{
			name:   "delete source",
			method: http.MethodDelete,
			path:   fmt.Sprintf("/v1/brands/%d/sources/1", ownerBrandID),
		},
		{
			name:   "list topics",
			method: http.MethodGet,
			path:   fmt.Sprintf("/v1/brands/%d/topics", ownerBrandID),
		},
		{
			name:   "get graph",
			method: http.MethodGet,
			path:   fmt.Sprintf("/v1/brands/%d/graph", ownerBrandID),
		},
		{
			name:   "get topic messages",
			method: http.MethodGet,
			path:   fmt.Sprintf("/v1/brands/%d/topics/%d", ownerBrandID, topic.ID),
		},
	}

	for _, tc := range cases {
		resp := env.do(t, otherClient, tc.method, tc.path, tc.payload)
		if resp.StatusCode != http.StatusNotFound {
			resp.Body.Close()
			t.Fatalf("%s status = %d, want %d", tc.name, resp.StatusCode, http.StatusNotFound)
		}
		resp.Body.Close()
	}
}

func TestE2EListTopicsReturnsTriggeredAlertNotifications(t *testing.T) {
	env := newE2EEnv(t)
	client := env.newClient(t)

	signUpAndDiscardResult(t, env, client, "alerts@example.com")

	createBrandResp := env.do(t, client, http.MethodPost, "/v1/brands", map[string]any{
		"name": "Acme Alerts",
		"alerts": map[string]any{
			"threshold": 1,
			"enabled":   true,
		},
	})
	defer createBrandResp.Body.Close()

	if createBrandResp.StatusCode != http.StatusCreated {
		t.Fatalf("create brand status = %d, want %d", createBrandResp.StatusCode, http.StatusCreated)
	}

	var createBrandPayload struct {
		Brand struct {
			ID uint `json:"id"`
		} `json:"brand"`
	}
	decodeResult(t, createBrandResp.Body, &createBrandPayload)

	if err := env.db.Model(&db.Brand{}).
		Where("id = ?", createBrandPayload.Brand.ID).
		Updates(map[string]any{
			"topics_dirty":      false,
			"topics_refreshing": false,
		}).Error; err != nil {
		t.Fatalf("mark topics clean: %v", err)
	}

	now := time.Now().UTC()
	currentPeriodStart := now.Truncate(time.Hour)
	recentPublishedAt := []time.Time{
		now.Add(-1 * time.Second),
		now.Add(-2 * time.Second),
	}
	if recentPublishedAt[1].Before(currentPeriodStart) {
		recentPublishedAt[0] = currentPeriodStart
		recentPublishedAt[1] = currentPeriodStart
	}
	messages := []db.Message{
		{URL: "https://example.com/posts/1", SourceKey: "test-source", Title: "Recent 1", Body: "Recent body 1", PublishedAt: timePtr(recentPublishedAt[0])},
		{URL: "https://example.com/posts/2", SourceKey: "test-source", Title: "Recent 2", Body: "Recent body 2", PublishedAt: timePtr(recentPublishedAt[1])},
		{URL: "https://example.com/posts/3", SourceKey: "test-source", Title: "Old 1", Body: "Old body 1", PublishedAt: timePtr(currentPeriodStart.Add(-1 * time.Second))},
		{URL: "https://example.com/posts/4", SourceKey: "test-source", Title: "Old 2", Body: "Old body 2", PublishedAt: timePtr(now.Add(-3 * time.Hour))},
	}
	if err := env.db.Create(&messages).Error; err != nil {
		t.Fatalf("create messages: %v", err)
	}

	links := []db.BrandMessage{
		{BrandID: createBrandPayload.Brand.ID, MessageID: messages[0].ID, CreatedAt: now},
		{BrandID: createBrandPayload.Brand.ID, MessageID: messages[1].ID, CreatedAt: now},
		{BrandID: createBrandPayload.Brand.ID, MessageID: messages[2].ID, CreatedAt: now},
		{BrandID: createBrandPayload.Brand.ID, MessageID: messages[3].ID, CreatedAt: now},
	}
	if err := env.db.Create(&links).Error; err != nil {
		t.Fatalf("create brand messages: %v", err)
	}

	listTopicsResp := env.do(t, client, http.MethodGet, fmt.Sprintf("/v1/brands/%d/topics", createBrandPayload.Brand.ID), nil)
	defer listTopicsResp.Body.Close()

	if listTopicsResp.StatusCode != http.StatusOK {
		t.Fatalf("list topics status = %d, want %d", listTopicsResp.StatusCode, http.StatusOK)
	}

	var listTopicsPayload struct {
		Refreshing    bool `json:"refreshing"`
		Notifications []struct {
			Threshold    int64 `json:"threshold"`
			MessageCount int64 `json:"message_count"`
		} `json:"notifications"`
	}
	decodeResult(t, listTopicsResp.Body, &listTopicsPayload)

	if listTopicsPayload.Refreshing {
		t.Fatal("refreshing = true, want false")
	}
	if got := len(listTopicsPayload.Notifications); got != 1 {
		t.Fatalf("notification count = %d, want %d", got, 1)
	}
	if listTopicsPayload.Notifications[0].Threshold != 1 {
		t.Fatalf("notification threshold = %d, want %d", listTopicsPayload.Notifications[0].Threshold, 1)
	}
	if listTopicsPayload.Notifications[0].MessageCount != 2 {
		t.Fatalf("notification message_count = %d, want %d", listTopicsPayload.Notifications[0].MessageCount, 2)
	}

	secondListTopicsResp := env.do(t, client, http.MethodGet, fmt.Sprintf("/v1/brands/%d/topics", createBrandPayload.Brand.ID), nil)
	defer secondListTopicsResp.Body.Close()

	if secondListTopicsResp.StatusCode != http.StatusOK {
		t.Fatalf("second list topics status = %d, want %d", secondListTopicsResp.StatusCode, http.StatusOK)
	}

	var secondListTopicsPayload struct {
		Notifications []struct {
			Threshold int64 `json:"threshold"`
		} `json:"notifications"`
	}
	decodeResult(t, secondListTopicsResp.Body, &secondListTopicsPayload)

	if got := len(secondListTopicsPayload.Notifications); got != 0 {
		t.Fatalf("second notification count = %d, want %d", got, 0)
	}

	var persistedBrand db.Brand
	if err := env.db.Select("id", "alert_threshold", "alerts_enabled", "last_alert_notified_period_start").Where("id = ?", createBrandPayload.Brand.ID).First(&persistedBrand).Error; err != nil {
		t.Fatalf("load brand: %v", err)
	}
	if persistedBrand.AlertThreshold != 1 {
		t.Fatalf("persisted brand alert_threshold = %d, want %d", persistedBrand.AlertThreshold, 1)
	}
	if !persistedBrand.AlertsEnabled {
		t.Fatal("persisted brand alerts_enabled = false, want true")
	}
	if persistedBrand.LastAlertNotifiedPeriodStart == nil {
		t.Fatal("persisted brand last_alert_notified_period_start = nil, want timestamp")
	}
}

func newE2EEnv(t *testing.T) *e2eEnv {
	t.Helper()

	cfg := loadE2EConfig(t)

	gormDB, err := db.Connect(cfg)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}

	resetDatabase(t, gormDB)

	testServer := httptest.NewServer(newRouter(Deps{
		Config: cfg,
		DB:     gormDB,
	}))

	env := &e2eEnv{
		server: testServer,
		db:     gormDB,
	}

	t.Cleanup(func() {
		testServer.Close()
		resetDatabase(t, gormDB)

		sqlDB, err := gormDB.DB()
		if err != nil {
			t.Fatalf("get sql db: %v", err)
		}
		if err := sqlDB.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	})

	return env
}

func loadE2EConfig(t *testing.T) config.Config {
	t.Helper()

	if os.Getenv("RUN_E2E_TESTS") != "1" {
		t.Skip("set RUN_E2E_TESTS=1 to run e2e tests")
	}

	host := requiredEnv(t, "E2E_TEST_DB_HOST")
	port := envOrDefault("E2E_TEST_DB_PORT", "5432")
	user := requiredEnv(t, "E2E_TEST_DB_USER")
	dbName := requiredEnv(t, "E2E_TEST_DB_NAME")

	if !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing to run e2e tests against non-test database %q", dbName)
	}

	t.Setenv("DB_HOST", host)
	t.Setenv("DB_PORT", port)
	t.Setenv("DB_USER", user)
	t.Setenv("DB_PASSWORD", os.Getenv("E2E_TEST_DB_PASSWORD"))
	t.Setenv("DB_NAME", dbName)
	t.Setenv("ENVIRONMENT", "dev")
	t.Setenv("SERVER_ADDR", ":0")
	t.Setenv("JWT_SECRET_KEY", "test-secret-key")
	t.Setenv("JWT_EXPIRATION", "3600")
	t.Setenv("JWT_COOKIE_SECURE", "false")
	t.Setenv("ALLOWED_ORIGINS", "*")
	t.Setenv("ML_SERVER_ADDRESS", "http://localhost:8081")

	return config.LoadConfig()
}

func requiredEnv(t *testing.T, key string) string {
	t.Helper()

	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		t.Skipf("%s is required to run e2e tests", key)
	}

	return value
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func resetDatabase(t *testing.T, gormDB *gorm.DB) {
	t.Helper()

	tables := []string{
		"topic_messages",
		"brand_messages",
		"topics",
		"messages",
		"keywords",
		"brands",
		"users",
	}
	if gormDB.Migrator().HasTable("alerts") {
		tables = append([]string{"alerts"}, tables...)
	}

	err := gormDB.Exec(fmt.Sprintf(`
		TRUNCATE TABLE
			%s
		RESTART IDENTITY CASCADE
	`, strings.Join(tables, ",\n\t\t\t"))).Error
	if err != nil {
		t.Fatalf("reset database: %v", err)
	}
}

func (e *e2eEnv) newClient(t *testing.T) *http.Client {
	t.Helper()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("create cookie jar: %v", err)
	}

	return &http.Client{
		Jar:     jar,
		Timeout: 10 * time.Second,
	}
}

func (e *e2eEnv) do(t *testing.T, client *http.Client, method, path string, payload any) *http.Response {
	t.Helper()

	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(t.Context(), method, e.server.URL+path, body)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("send request: %v", err)
	}

	return resp
}

func signUpAndDiscardResult(t *testing.T, env *e2eEnv, client *http.Client, email string) {
	t.Helper()

	resp := env.do(t, client, http.MethodPost, "/v1/auth/signup", map[string]any{
		"name":     strings.TrimSuffix(email, "@example.com"),
		"email":    email,
		"password": "password123",
	})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("signup status = %d, want %d", resp.StatusCode, http.StatusCreated)
	}

	var payload struct {
		ID uint `json:"id"`
	}
	decodeResult(t, resp.Body, &payload)
	if payload.ID == 0 {
		t.Fatal("signup returned zero id")
	}
}

func createBrandAndDecodeID(t *testing.T, env *e2eEnv, client *http.Client, name string) uint {
	t.Helper()

	resp := env.do(t, client, http.MethodPost, "/v1/brands", map[string]any{
		"name": name,
	})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create brand status = %d, want %d", resp.StatusCode, http.StatusCreated)
	}

	var payload struct {
		Brand struct {
			ID uint `json:"id"`
		} `json:"brand"`
	}
	decodeResult(t, resp.Body, &payload)
	if payload.Brand.ID == 0 {
		t.Fatal("create brand returned zero id")
	}

	return payload.Brand.ID
}

func decodeResult(t *testing.T, body io.Reader, dst any) {
	t.Helper()

	envelope := decodeEnvelope(t, body)
	if envelope.Error != "" {
		t.Fatalf("unexpected API error: %s", envelope.Error)
	}
	if err := json.Unmarshal(envelope.Result, dst); err != nil {
		t.Fatalf("decode result: %v", err)
	}
}

func decodeEnvelope(t *testing.T, body io.Reader) apiEnvelope {
	t.Helper()

	var envelope apiEnvelope
	decodeJSON(t, body, &envelope)
	return envelope
}

func decodeJSON(t *testing.T, body io.Reader, dst any) {
	t.Helper()

	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("decode json: %v; body=%s", err, string(raw))
	}
}

func assertHasValidationError(t *testing.T, details []apiErrorDetail, field, rule string) {
	t.Helper()

	for _, detail := range details {
		if detail.Field == field && detail.Rule == rule {
			return
		}
	}

	t.Fatalf("missing validation error for field=%q rule=%q in %+v", field, rule, details)
}

func timePtr(value time.Time) *time.Time {
	return &value
}
