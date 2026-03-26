package sourcecron

import (
	"island/pkg/sourceparser"
	"slices"
	"testing"
	"time"
)

func TestBuildMessageEntryKeepsPublishedAtNilWhenParserHasNoTimestamp(t *testing.T) {
	entry, updateColumns := buildMessageEntry(
		sourceparser.CatalogSource{Key: "brandradar-rss"},
		sourceparser.Message{
			URL:   "http://example.com/post/11004726",
			Title: "Example",
			Body:  "Body",
		},
		time.Now().UTC(),
	)

	if entry.PublishedAt != nil {
		t.Fatalf("published_at = %v, want nil", entry.PublishedAt)
	}
	if slices.Contains(updateColumns, "published_at") {
		t.Fatalf("update columns %v unexpectedly include published_at", updateColumns)
	}
}

func TestBuildMessageEntryUsesParserTimestampWhenAvailable(t *testing.T) {
	publishedAt := time.Date(2026, time.March, 16, 9, 22, 48, 265229000, time.UTC)

	entry, updateColumns := buildMessageEntry(
		sourceparser.CatalogSource{Key: "brandradar-rss"},
		sourceparser.Message{
			URL:         "http://example.com/post/11004726",
			Title:       "Example",
			Body:        "Body",
			PublishedAt: &publishedAt,
		},
		time.Now().UTC(),
	)

	if entry.PublishedAt == nil {
		t.Fatal("published_at = nil, want timestamp")
	}
	if !entry.PublishedAt.Equal(publishedAt.UTC()) {
		t.Fatalf("published_at = %s, want %s", entry.PublishedAt.Format(time.RFC3339Nano), publishedAt.UTC().Format(time.RFC3339Nano))
	}
	if !slices.Contains(updateColumns, "published_at") {
		t.Fatalf("update columns %v do not include published_at", updateColumns)
	}
}
