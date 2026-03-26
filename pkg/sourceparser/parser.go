package sourceparser

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

type Message struct {
	URL         string
	Title       string
	Body        string
	PublishedAt *time.Time
}

func Parse(ctx context.Context, client *http.Client, source CatalogSource) ([]Message, error) {
	if client == nil {
		slog.Warn("No http client is passed to Parse function", "source", source.Name)
		client = &http.Client{
			Timeout: 15 * time.Second,
		}
	}

	switch source.Parser {
	case ParserKindWebsite:
		return parseWebsite(ctx, client, source)
	case ParserKindRSS:
		return parseRSS(ctx, client, source)
	case ParserKindTelegram:
		return parseTelegram(ctx, client, source)
	default:
		return nil, fmt.Errorf("parser %q is not supported", source.Parser)
	}
}
