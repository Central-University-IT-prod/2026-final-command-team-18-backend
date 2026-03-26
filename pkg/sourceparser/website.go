package sourceparser

import (
	"context"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/html"
)

func parseWebsite(ctx context.Context, client *http.Client, source CatalogSource) ([]Message, error) {
	body, err := fetchURL(ctx, client, source.URL)
	if err != nil {
		return nil, err
	}

	return parseWebsiteDocument(source, body)
}

func parseWebsiteDocument(source CatalogSource, body []byte) ([]Message, error) {
	doc, err := parseHTMLDocument(body)
	if err != nil {
		return nil, err
	}

	articles := findNodes(doc, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "article"
	})
	if len(articles) == 0 {
		return []Message{parseWebsitePageMessage(source, doc)}, nil
	}

	messages := make([]Message, 0, len(articles))
	for _, article := range articles {
		msg, ok := parseWebsiteArticle(source.URL, article)
		if !ok {
			continue
		}
		messages = append(messages, msg)
	}

	if len(messages) == 0 {
		return []Message{parseWebsitePageMessage(source, doc)}, nil
	}

	return messages, nil
}

func parseWebsitePageMessage(source CatalogSource, doc *html.Node) Message {
	title := source.Name
	if titleNode := findFirstNode(doc, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "title"
	}); titleNode != nil {
		if parsedTitle := strings.TrimSpace(innerText(titleNode)); parsedTitle != "" {
			title = parsedTitle
		}
	}

	contentNode := findFirstNode(doc, func(node *html.Node) bool {
		return node.Type == html.ElementNode && (node.Data == "main" || node.Data == "article" || node.Data == "body")
	})

	text := strings.TrimSpace(innerText(contentNode))
	if text == "" {
		text = title
	}

	return Message{
		URL:   source.URL,
		Title: title,
		Body:  text,
	}
}

func parseWebsiteArticle(baseURL string, article *html.Node) (Message, bool) {
	titleNode := findFirstNode(article, func(node *html.Node) bool {
		if node.Type != html.ElementNode {
			return false
		}
		switch node.Data {
		case "h1", "h2", "h3":
			return true
		default:
			return false
		}
	})

	title := strings.TrimSpace(innerText(titleNode))
	if title == "" {
		title = strings.TrimSpace(innerText(article))
	}
	if title == "" {
		return Message{}, false
	}

	linkNode := findFirstNode(article, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "a" && strings.TrimSpace(attrValue(node, "href")) != ""
	})

	url := baseURL
	if linkNode != nil {
		url = normalizeMessageURL(baseURL, attrValue(linkNode, "href"))
	}

	bodyParts := make([]string, 0, 4)
	for _, paragraph := range findNodes(article, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "p"
	}) {
		text := strings.TrimSpace(innerText(paragraph))
		if text != "" {
			bodyParts = append(bodyParts, text)
		}
	}

	body := strings.Join(bodyParts, "\n\n")
	if body == "" {
		body = title
	}

	return Message{
		URL:         url,
		Title:       title,
		Body:        body,
		PublishedAt: parseArticlePublishedAt(article),
	}, true
}

func parseArticlePublishedAt(root *html.Node) *time.Time {
	if timeNode := findFirstNode(root, func(node *html.Node) bool {
		return node.Type == html.ElementNode && node.Data == "time"
	}); timeNode != nil {
		if parsed := parsePublishedAt(attrValue(timeNode, "datetime")); parsed != nil {
			return parsed
		}
		if parsed := parsePublishedAt(innerText(timeNode)); parsed != nil {
			return parsed
		}
	}

	metaNode := findFirstNode(root, func(node *html.Node) bool {
		return node.Type == html.ElementNode && hasClass(node, "meta")
	})
	if metaNode == nil {
		return nil
	}

	value := strings.TrimSpace(innerText(metaNode))
	if idx := strings.Index(value, ":"); idx >= 0 {
		value = strings.TrimSpace(value[idx+1:])
	}
	if value == "" {
		return nil
	}

	return parsePublishedAt(value)
}
