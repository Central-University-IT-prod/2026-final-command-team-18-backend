package sourceparser

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const DefaultInterval = 3 * time.Minute

type ParserKind string

const (
	ParserKindWebsite  ParserKind = "website"
	ParserKindRSS      ParserKind = "rss"
	ParserKindTelegram ParserKind = "telegram"
)

type Catalog struct {
	DefaultInterval time.Duration
	Sources         []CatalogSource
}

type CatalogSource struct {
	Key      string
	Name     string
	URL      string
	Type     string
	Parser   ParserKind
	Interval time.Duration
}

type catalogFile struct {
	DefaultInterval string              `json:"default_interval"`
	Sources         []catalogSourceFile `json:"sources"`
}

type catalogSourceFile struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Type     string `json:"type"`
	Parser   string `json:"parser"`
	Interval string `json:"interval,omitempty"`
}

func LoadCatalog(configContent []byte) (Catalog, error) {
	var raw catalogFile
	if err := json.Unmarshal(configContent, &raw); err != nil {
		return Catalog{}, fmt.Errorf("decode catalog file: %w", err)
	}

	defaultInterval := DefaultInterval
	if strings.TrimSpace(raw.DefaultInterval) != "" {
		parsedInterval, err := time.ParseDuration(raw.DefaultInterval)
		if err != nil {
			return Catalog{}, fmt.Errorf("parse default interval: %w", err)
		}
		defaultInterval = parsedInterval
	}

	if defaultInterval <= 0 {
		return Catalog{}, errors.New("default interval must be greater than zero")
	}

	catalog := Catalog{
		DefaultInterval: defaultInterval,
		Sources:         make([]CatalogSource, 0, len(raw.Sources)),
	}

	seenKeys := make(map[string]struct{}, len(raw.Sources))
	seenURLs := make(map[string]struct{}, len(raw.Sources))
	for _, item := range raw.Sources {
		source, err := normalizeCatalogSource(item, defaultInterval)
		if err != nil {
			return Catalog{}, err
		}

		if _, exists := seenKeys[source.Key]; exists {
			return Catalog{}, fmt.Errorf("duplicate source key %q", source.Key)
		}
		if _, exists := seenURLs[source.URL]; exists {
			return Catalog{}, fmt.Errorf("duplicate source url %q", source.URL)
		}

		seenKeys[source.Key] = struct{}{}
		seenURLs[source.URL] = struct{}{}
		catalog.Sources = append(catalog.Sources, source)
	}

	if len(catalog.Sources) == 0 {
		return Catalog{}, errors.New("catalog must contain at least one source")
	}

	return catalog, nil
}

func normalizeCatalogSource(raw catalogSourceFile, defaultInterval time.Duration) (CatalogSource, error) {
	source := CatalogSource{
		Key:    strings.TrimSpace(raw.Key),
		Name:   strings.TrimSpace(raw.Name),
		URL:    strings.TrimSpace(raw.URL),
		Type:   strings.TrimSpace(raw.Type),
		Parser: ParserKind(strings.TrimSpace(raw.Parser)),
	}

	switch {
	case source.Key == "":
		return CatalogSource{}, errors.New("source key is required")
	case source.Name == "":
		return CatalogSource{}, fmt.Errorf("source %q name is required", source.Key)
	case source.URL == "":
		return CatalogSource{}, fmt.Errorf("source %q url is required", source.Key)
	case source.Type == "":
		return CatalogSource{}, fmt.Errorf("source %q type is required", source.Key)
	}

	parsedURL, err := url.Parse(source.URL)
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return CatalogSource{}, fmt.Errorf("source %q url is invalid", source.Key)
	}

	switch source.Parser {
	case ParserKindWebsite, ParserKindRSS, ParserKindTelegram:
	default:
		return CatalogSource{}, fmt.Errorf("source %q parser %q is unsupported", source.Key, raw.Parser)
	}

	switch source.Type {
	case "website", "news", "social", "forum", "other":
	default:
		return CatalogSource{}, fmt.Errorf("source %q type %q is unsupported", source.Key, raw.Type)
	}

	source.Interval = defaultInterval
	if strings.TrimSpace(raw.Interval) != "" {
		source.Interval, err = time.ParseDuration(raw.Interval)
		if err != nil {
			return CatalogSource{}, fmt.Errorf("source %q interval is invalid: %w", source.Key, err)
		}
	}

	if source.Interval <= 0 {
		return CatalogSource{}, fmt.Errorf("source %q interval must be greater than zero", source.Key)
	}

	return source, nil
}

func (c Catalog) FindSource(key string) (CatalogSource, bool) {
	for _, source := range c.Sources {
		if source.Key == key {
			return source, true
		}
	}

	return CatalogSource{}, false
}
