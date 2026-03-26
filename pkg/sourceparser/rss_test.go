package sourceparser

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseFeedMessagesBrandRadarSampleIgnoresSyntheticPubDates(t *testing.T) {
	const data = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <item><title>Post 1</title><link>/post/11004726</link><description>Body 1</description><pubDate>2026-03-16T09:22:48.265229+00:00</pubDate></item>
    <item><title>Post 2</title><link>/post/11004727</link><description>Body 2</description><pubDate>2026-03-16T09:22:49.265229+00:00</pubDate></item>
    <item><title>Post 3</title><link>/post/11004728</link><description>Body 3</description><pubDate>2026-03-16T09:22:47.265229+00:00</pubDate></item>
    <item><title>Post 4</title><link>/post/11004729</link><description>Body 4</description><pubDate>2026-03-16T09:22:48.765229+00:00</pubDate></item>
    <item><title>Post 5</title><link>/post/11004730</link><description>Body 5</description><pubDate>2026-03-16T09:22:48.965229+00:00</pubDate></item>
    <item><title>Post 6</title><link>/post/11004731</link><description>Body 6</description><pubDate>2026-03-16T09:22:48.365229+00:00</pubDate></item>
    <item><title>Post 7</title><link>/post/11004732</link><description>Body 7</description><pubDate>2026-03-16T09:22:48.565229+00:00</pubDate></item>
    <item><title>Post 8</title><link>/post/11004733</link><description>Body 8</description><pubDate>2026-03-16T09:22:48.665229+00:00</pubDate></item>
    <item><title>Post 9</title><link>/post/11004734</link><description>Body 9</description><pubDate>2026-03-16T09:22:48.865229+00:00</pubDate></item>
    <item><title>Post 10</title><link>/post/11004735</link><description>Body 10</description><pubDate>2026-03-16T09:22:48.165229+00:00</pubDate></item>
  </channel>
</rss>`

	messages, ok := parseFeedMessages([]byte(data), "http://example.com/rss.xml")
	if !ok {
		t.Fatal("parseFeedMessages returned ok=false")
	}
	if len(messages) < 10 {
		t.Fatalf("len(messages) = %d, want at least 10", len(messages))
	}

	for i := 0; i < 10; i++ {
		if messages[i].PublishedAt != nil {
			t.Fatalf("message %d published_at = %s, want nil for synthetic batch pubDate", i, messages[i].PublishedAt.Format(time.RFC3339Nano))
		}
	}

	if messages[0].URL != "http://example.com/post/11004726" {
		t.Fatalf("url = %q, want normalized rss post url", messages[0].URL)
	}
}

func TestParseFeedMessagesKeepsLegitRSSPubDates(t *testing.T) {
	const feed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <item>
      <title>One</title>
      <link>http://rss/post/1</link>
      <description>Body</description>
      <pubDate>2026-03-16T09:22:48.265229+00:00</pubDate>
    </item>
    <item>
      <title>Two</title>
      <link>http://rss/post/2</link>
      <description>Body</description>
      <pubDate>2026-03-18T09:22:48.265229+00:00</pubDate>
    </item>
  </channel>
</rss>`

	messages, ok := parseFeedMessages([]byte(feed), "http://example.com/rss.xml")
	if !ok {
		t.Fatal("parseFeedMessages returned ok=false")
	}
	if len(messages) != 2 {
		t.Fatalf("len(messages) = %d, want 2", len(messages))
	}

	want, err := time.Parse(time.RFC3339Nano, "2026-03-16T09:22:48.265229+00:00")
	if err != nil {
		t.Fatalf("parse expected published_at: %v", err)
	}
	if messages[0].PublishedAt == nil {
		t.Fatal("published_at = nil, want timestamp")
	}
	if !messages[0].PublishedAt.Equal(want) {
		t.Fatalf("published_at = %s, want %s", messages[0].PublishedAt.Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
	}
}

func TestParseRSSUsesHomepagePublishedAt(t *testing.T) {
	const feed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <item>
      <title>Example</title>
      <link>http://rss/post/11004936</link>
      <description>Feed body</description>
      <pubDate>2026-03-16T09:22:48.265229+00:00</pubDate>
    </item>
  </channel>
</rss>`

	const homepage = `<!doctype html>
<html lang="ru">
<body>
  <article>
    <h2><a href="/post/11004936">Example</a></h2>
    <div class="meta">Опубликовано: 2026-03-16T10:27:16.646758+00:00</div>
    <p>HTML body preview</p>
  </article>
</body>
</html>`

	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			var body string
			switch req.URL.String() {
			case "http://example.com/rss.xml":
				body = feed
			case "http://example.com/":
				body = homepage
			default:
				return nil, os.ErrNotExist
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		}),
	}

	messages, err := parseRSS(context.Background(), client, CatalogSource{
		Key:    "brandradar-rss",
		Name:   "BrandRadar RSS Website",
		URL:    "http://example.com/rss.xml",
		Type:   "news",
		Parser: ParserKindRSS,
	})
	if err != nil {
		t.Fatalf("parseRSS: %v", err)
	}
	if len(messages) != 1 {
		t.Fatalf("len(messages) = %d, want 1", len(messages))
	}

	want, err := time.Parse(time.RFC3339Nano, "2026-03-16T10:27:16.646758+00:00")
	if err != nil {
		t.Fatalf("parse expected published_at: %v", err)
	}
	if messages[0].PublishedAt == nil {
		t.Fatal("published_at = nil, want homepage timestamp")
	}
	if !messages[0].PublishedAt.Equal(want) {
		t.Fatalf("published_at = %s, want %s", messages[0].PublishedAt.Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
	}
	if messages[0].Body != "Feed body" {
		t.Fatalf("body = %q, want RSS body", messages[0].Body)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}
