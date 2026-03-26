package sourceparser

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/html"
)

type rssDocument struct {
	Channel rssChannel `xml:"channel"`
	Entries []atomItem `xml:"entry"`
}

type rssChannel struct {
	Items []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description"`
	PubDate     string `xml:"pubDate"`
}

type atomItem struct {
	Title   string     `xml:"title"`
	Summary string     `xml:"summary"`
	Updated string     `xml:"updated"`
	Link    []atomLink `xml:"link"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
}

func parseRSS(ctx context.Context, client *http.Client, source CatalogSource) ([]Message, error) {
	feedURL := source.URL
	initialBody, err := fetchURL(ctx, client, source.URL)
	if err != nil {
		return nil, err
	}

	if messages, ok := parseFeedMessages(initialBody, source.URL); ok {
		return enrichRSSPublishedAtFromHTML(ctx, client, source, messages, feedURL)
	}

	doc, err := parseHTMLDocument(initialBody)
	if err != nil {
		return nil, err
	}

	feedURL = discoverFeedURL(source.URL, doc)
	if feedURL == "" {
		return nil, fmt.Errorf("rss feed not found for %s", source.URL)
	}

	feedBody, err := fetchURL(ctx, client, feedURL)
	if err != nil {
		return nil, err
	}

	messages, ok := parseFeedMessages(feedBody, source.URL)
	if !ok {
		return nil, fmt.Errorf("unable to parse rss feed at %s", feedURL)
	}

	return enrichRSSPublishedAtFromHTML(ctx, client, source, messages, feedURL)
}

func parseFeedMessages(data []byte, baseURL string) ([]Message, bool) {
	var document rssDocument
	if err := xml.Unmarshal(data, &document); err != nil {
		return nil, false
	}

	if len(document.Channel.Items) > 0 {
		syntheticPubDates := hasSyntheticBatchPubDates(document.Channel.Items)
		messages := make([]Message, 0, len(document.Channel.Items))
		for _, item := range document.Channel.Items {
			publishedAt := parsePublishedAt(item.PubDate)
			if syntheticPubDates {
				publishedAt = nil
			}
			messages = append(messages, Message{
				URL:         normalizeMessageURL(baseURL, item.Link),
				Title:       strings.TrimSpace(item.Title),
				Body:        strings.TrimSpace(stripTags(item.Description)),
				PublishedAt: publishedAt,
			})
		}
		return messages, true
	}

	if len(document.Entries) > 0 {
		messages := make([]Message, 0, len(document.Entries))
		for _, entry := range document.Entries {
			link := ""
			if len(entry.Link) > 0 {
				link = normalizeMessageURL(baseURL, entry.Link[0].Href)
			}
			messages = append(messages, Message{
				URL:         link,
				Title:       strings.TrimSpace(entry.Title),
				Body:        strings.TrimSpace(stripTags(entry.Summary)),
				PublishedAt: parsePublishedAt(entry.Updated),
			})
		}
		return messages, true
	}

	return nil, false
}

func enrichRSSPublishedAtFromHTML(ctx context.Context, client *http.Client, source CatalogSource, messages []Message, feedURL string) ([]Message, error) {
	if len(messages) == 0 {
		return messages, nil
	}

	homeURL := homepageURLForFeed(feedURL)
	if homeURL == "" {
		return messages, nil
	}

	body, err := fetchURL(ctx, client, homeURL)
	if err != nil {
		return messages, nil
	}

	htmlMessages, err := parseWebsiteDocument(CatalogSource{
		Key:    source.Key,
		Name:   source.Name,
		URL:    homeURL,
		Type:   source.Type,
		Parser: ParserKindWebsite,
	}, body)
	if err != nil {
		return messages, nil
	}

	publishedAtByURL := make(map[string]*time.Time, len(htmlMessages))
	for _, message := range htmlMessages {
		if message.PublishedAt == nil || strings.TrimSpace(message.URL) == "" {
			continue
		}
		publishedAtByURL[normalizeMessageURL(homeURL, message.URL)] = message.PublishedAt
	}

	for i := range messages {
		if publishedAt, ok := publishedAtByURL[normalizeMessageURL(homeURL, messages[i].URL)]; ok {
			messages[i].PublishedAt = publishedAt
		}
	}

	return messages, nil
}

func homepageURLForFeed(feedURL string) string {
	return resolveURL(feedURL, "/")
}

func hasSyntheticBatchPubDates(items []rssItem) bool {
	const (
		minItemsToTrustPattern = 10
		maxItemsToInspect      = 20
		maxBatchWindow         = 5 * time.Second
	)

	if len(items) < minItemsToTrustPattern {
		return false
	}

	inspected := 0
	var minPublishedAt time.Time
	var maxPublishedAt time.Time

	for _, item := range items {
		publishedAt := parsePublishedAt(item.PubDate)
		if publishedAt == nil {
			return false
		}

		current := publishedAt.UTC()
		if inspected == 0 {
			minPublishedAt = current
			maxPublishedAt = current
		} else {
			if current.Before(minPublishedAt) {
				minPublishedAt = current
			}
			if current.After(maxPublishedAt) {
				maxPublishedAt = current
			}
		}

		inspected++
		if inspected >= maxItemsToInspect {
			break
		}
	}

	if inspected < minItemsToTrustPattern {
		return false
	}

	return maxPublishedAt.Sub(minPublishedAt) <= maxBatchWindow
}

func discoverFeedURL(baseURL string, doc *html.Node) string {
	node := findFirstNode(doc, func(current *html.Node) bool {
		if current.Type != html.ElementNode {
			return false
		}

		if current.Data == "link" {
			rel := strings.ToLower(attrValue(current, "rel"))
			if !strings.Contains(rel, "alternate") {
				return false
			}

			contentType := strings.ToLower(attrValue(current, "type"))
			return contentType == "application/rss+xml" || contentType == "application/atom+xml"
		}

		if current.Data != "a" {
			return false
		}

		href := strings.ToLower(strings.TrimSpace(attrValue(current, "href")))
		text := strings.ToLower(strings.TrimSpace(innerText(current)))

		return href != "" && (strings.Contains(text, "rss") || strings.Contains(text, "atom") || strings.Contains(href, "rss") || strings.Contains(href, "feed") || strings.HasSuffix(href, ".xml"))
	})
	if node == nil {
		return ""
	}

	return resolveURL(baseURL, attrValue(node, "href"))
}

func stripTags(value string) string {
	doc, err := html.Parse(strings.NewReader(value))
	if err != nil {
		return value
	}

	return innerText(doc)
}

func parsePublishedAt(value string) *time.Time {
	candidates := []string{
		time.RFC3339Nano,
		time.RFC3339,
		time.RFC1123Z,
		time.RFC1123,
	}
	for _, layout := range candidates {
		parsed, err := time.Parse(layout, strings.TrimSpace(value))
		if err == nil {
			return &parsed
		}
	}

	return nil
}
