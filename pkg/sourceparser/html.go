package sourceparser

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

const maxFetchedBodyBytes = 32 << 20

func fetchURL(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}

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

func parseHTMLDocument(data []byte) (*html.Node, error) {
	return html.Parse(strings.NewReader(string(data)))
}

func findFirstNode(root *html.Node, match func(*html.Node) bool) *html.Node {
	if root == nil {
		return nil
	}
	if match(root) {
		return root
	}
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if found := findFirstNode(child, match); found != nil {
			return found
		}
	}

	return nil
}

func findNodes(root *html.Node, match func(*html.Node) bool) []*html.Node {
	var result []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node == nil {
			return
		}
		if match(node) {
			result = append(result, node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return result
}

func attrValue(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}

	return ""
}

func hasClass(node *html.Node, className string) bool {
	classes := strings.Fields(attrValue(node, "class"))
	for _, value := range classes {
		if value == className {
			return true
		}
	}

	return false
}

func innerText(node *html.Node) string {
	if node == nil {
		return ""
	}

	var parts []string
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current == nil {
			return
		}
		if current.Type == html.TextNode {
			trimmed := strings.TrimSpace(current.Data)
			if trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)

	return strings.Join(parts, " ")
}

func resolveURL(baseURL, value string) string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return value
	}
	target, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return value
	}

	return base.ResolveReference(target).String()
}

func normalizeMessageURL(baseURL, value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return strings.TrimSpace(baseURL)
	}

	resolved := resolveURL(baseURL, trimmed)

	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" {
		return resolved
	}

	target, err := url.Parse(resolved)
	if err != nil {
		return resolved
	}

	if target.Host != "" && !strings.EqualFold(target.Host, base.Host) && !strings.Contains(target.Host, ".") {
		target.Scheme = base.Scheme
		target.Host = base.Host
		return target.String()
	}

	return resolved
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}

	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= limit {
		return string(runes)
	}

	return strings.TrimSpace(string(runes[:limit]))
}
