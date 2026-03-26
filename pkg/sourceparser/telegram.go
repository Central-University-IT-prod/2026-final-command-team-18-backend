package sourceparser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const telegramMaxPages = 256

func parseTelegram(ctx context.Context, client *http.Client, source CatalogSource) ([]Message, error) {
	previewURL := telegramPreviewURL(source.URL)

	body, err := fetchURL(ctx, client, previewURL)
	if err != nil {
		return nil, err
	}

	return parseTelegramPages(ctx, client, source, previewURL, body)
}

func parseTelegramPages(ctx context.Context, client *http.Client, source CatalogSource, previewURL string, body []byte) ([]Message, error) {
	result, nextBefore, err := parseTelegramDocument(source, previewURL, body)
	if err != nil {
		return nil, err
	}

	seenURLs := make(map[string]struct{}, len(result))
	for _, message := range result {
		seenURLs[message.URL] = struct{}{}
	}

	seenBefore := map[string]struct{}{}
	for pageCount := 0; nextBefore != "" && pageCount < telegramMaxPages; pageCount++ {
		if _, exists := seenBefore[nextBefore]; exists {
			break
		}
		seenBefore[nextBefore] = struct{}{}

		pageBody, err := fetchTelegramPage(ctx, client, previewURL, nextBefore)
		if err != nil {
			return nil, err
		}

		pageMessages, nextCursor, err := parseTelegramDocument(source, previewURL, pageBody)
		if err != nil {
			return nil, err
		}

		for _, message := range pageMessages {
			if _, exists := seenURLs[message.URL]; exists {
				continue
			}
			seenURLs[message.URL] = struct{}{}
			result = append(result, message)
		}

		nextBefore = nextCursor
	}

	if len(result) == 0 {
		return []Message{
			{
				URL:   source.URL,
				Title: source.Name,
				Body:  source.Name,
			},
		}, nil
	}

	return result, nil
}

func parseTelegramDocument(source CatalogSource, previewURL string, body []byte) ([]Message, string, error) {
	pageBody, err := decodeTelegramBody(body)
	if err != nil {
		return nil, "", err
	}

	return parseTelegramPage(source, previewURL, pageBody)
}

func parseTelegramPage(source CatalogSource, previewURL string, body []byte) ([]Message, string, error) {
	doc, err := parseHTMLDocument(body)
	if err != nil {
		return nil, "", err
	}

	posts := telegramPostNodes(doc)

	result := make([]Message, 0, len(posts))
	for _, post := range posts {
		linkNode := findFirstNode(post, func(node *html.Node) bool {
			return node.Type == html.ElementNode && node.Data == "a" && hasClass(node, "tgme_widget_message_date")
		})
		textNode := findFirstNode(post, func(node *html.Node) bool {
			return node.Type == html.ElementNode && node.Data == "div" && hasClass(node, "tgme_widget_message_text")
		})

		postURL := source.URL
		if linkNode != nil {
			if href := attrValue(linkNode, "href"); strings.TrimSpace(href) != "" {
				postURL = normalizeMessageURL(previewURL, href)
			}
		}

		bodyText := strings.TrimSpace(innerText(textNode))
		if bodyText == "" {
			continue
		}

		title := bodyText
		title = truncateRunes(title, 120)

		result = append(result, Message{
			URL:         postURL,
			Title:       title,
			Body:        bodyText,
			PublishedAt: parseTelegramPublishedAt(post),
		})
	}

	return result, telegramNextBefore(doc), nil
}

func telegramPreviewURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return rawURL
	}

	cleanPath := strings.Trim(strings.TrimSpace(parsed.Path), "/")
	if cleanPath == "" || strings.HasPrefix(cleanPath, "s/") {
		return parsed.String()
	}

	parsed.Path = path.Join("/s", cleanPath)
	parsed.RawPath = ""
	return parsed.String()
}

func parseTelegramPublishedAt(root *html.Node) *time.Time {
	timeNode := findFirstNode(root, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "time"
	})
	if timeNode == nil {
		return nil
	}

	if parsed := parsePublishedAt(attrValue(timeNode, "datetime")); parsed != nil {
		return parsed
	}

	return parsePublishedAt(innerText(timeNode))
}

func telegramPostNodes(doc *html.Node) []*html.Node {
	posts := findNodes(doc, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "div" && hasClass(node, "tgme_widget_message_wrap")
	})
	if len(posts) > 0 {
		return posts
	}

	return findNodes(doc, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "div" && hasClass(node, "tgme_widget_message")
	})
}

func telegramNextBefore(doc *html.Node) string {
	node := findFirstNode(doc, func(node *html.Node) bool {
		return node.Type == html.ElementNode &&
			node.Data == "a" &&
			(hasClass(node, "js-messages_more") || hasClass(node, "tme_messages_more"))
	})
	if node == nil {
		return ""
	}

	if before := strings.TrimSpace(attrValue(node, "data-before")); before != "" {
		return before
	}

	href := strings.TrimSpace(attrValue(node, "href"))
	if href == "" {
		return ""
	}

	parsed, err := url.Parse(href)
	if err != nil {
		return ""
	}

	return strings.TrimSpace(parsed.Query().Get("before"))
}

func fetchTelegramPage(ctx context.Context, client *http.Client, previewURL, before string) ([]byte, error) {
	pageURL, err := telegramBeforeURL(previewURL, before)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pageURL, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	req.Header.Set("Origin", "https://t.me")
	req.Header.Set("Referer", previewURL)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	return io.ReadAll(io.LimitReader(resp.Body, maxFetchedBodyBytes))
}

func telegramBeforeURL(previewURL, before string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(previewURL))
	if err != nil {
		return "", err
	}

	query := parsed.Query()
	query.Set("before", strings.TrimSpace(before))
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func decodeTelegramBody(body []byte) ([]byte, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return body, nil
	}

	if trimmed[0] != '"' {
		return []byte(trimmed), nil
	}

	var decoded string
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return nil, err
	}

	return []byte(decoded), nil
}
