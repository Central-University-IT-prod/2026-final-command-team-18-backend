package db

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CompiledBrandMatcher struct {
	Brand    Brand
	Keywords []compiledKeywordMatcher
}

type compiledKeywordMatcher struct {
	literal string
	regex   *regexp.Regexp
}

func NormalizeSourceKeys(sourceKeys []string) []string {
	if len(sourceKeys) == 0 {
		return []string{}
	}

	result := make([]string, 0, len(sourceKeys))
	seen := make(map[string]struct{}, len(sourceKeys))
	for _, key := range sourceKeys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, key)
	}

	return result
}

func BrandUsesSource(sourceKeys []string, sourceKey string) bool {
	for _, key := range NormalizeSourceKeys(sourceKeys) {
		if key == sourceKey {
			return true
		}
	}

	return false
}

func MatchingBrands(brands []Brand, title, body string) []Brand {
	matchers := CompileBrandMatchers(brands)
	return MatchingBrandsWithCompiled(matchers, title, body)
}

func CompileBrandMatchers(brands []Brand) []CompiledBrandMatcher {
	matchers := make([]CompiledBrandMatcher, 0, len(brands))
	for _, brand := range brands {
		matchers = append(matchers, compileBrandMatcher(brand))
	}

	return matchers
}

func MatchingBrandsWithCompiled(matchers []CompiledBrandMatcher, title, body string) []Brand {
	content := strings.ToLower(strings.TrimSpace(title + "\n" + body))
	result := make([]Brand, 0, len(matchers))
	for _, matcher := range matchers {
		if matcher.matches(content) {
			result = append(result, matcher.Brand)
		}
	}

	return result
}

func matchesBrandMessage(brand Brand, normalizedContent string) bool {
	return compileBrandMatcher(brand).matches(normalizedContent)
}

func keywordMatchesContent(normalizedKeyword, normalizedContent string) bool {
	return compileKeywordMatcher(normalizedKeyword).matches(normalizedContent)
}

func compileBrandMatcher(brand Brand) CompiledBrandMatcher {
	matcher := CompiledBrandMatcher{
		Brand:    brand,
		Keywords: make([]compiledKeywordMatcher, 0, len(brand.Keywords)),
	}

	for _, keyword := range brand.Keywords {
		normalizedKeyword := strings.ToLower(strings.TrimSpace(keyword.Text))
		if normalizedKeyword == "" {
			continue
		}
		matcher.Keywords = append(matcher.Keywords, compileKeywordMatcher(normalizedKeyword))
	}

	return matcher
}

func compileKeywordMatcher(normalizedKeyword string) compiledKeywordMatcher {
	if normalizedKeyword == "" {
		return compiledKeywordMatcher{}
	}

	if !strings.ContainsAny(normalizedKeyword, `\.+*?()|[]{}^$`) {
		return compiledKeywordMatcher{literal: normalizedKeyword}
	}

	if _, err := regexp.Compile(normalizedKeyword); err == nil {
		pattern := buildKeywordMatchPattern(normalizedKeyword)
		if re, err := regexp.Compile(pattern); err == nil {
			return compiledKeywordMatcher{regex: re}
		}
	}

	return compiledKeywordMatcher{literal: normalizedKeyword}
}

func (m CompiledBrandMatcher) matches(normalizedContent string) bool {
	if len(m.Keywords) == 0 {
		return true
	}

	for _, keyword := range m.Keywords {
		if keyword.matches(normalizedContent) {
			return true
		}
	}

	return false
}

func (m compiledKeywordMatcher) matches(normalizedContent string) bool {
	if m.regex != nil {
		return m.regex.MatchString(normalizedContent)
	}
	if m.literal == "" {
		return false
	}

	return keywordLiteralMatchesContent(m.literal, normalizedContent)
}

func keywordLiteralMatchesContent(normalizedKeyword, normalizedContent string) bool {
	offset := 0
	for {
		idx := strings.Index(normalizedContent[offset:], normalizedKeyword)
		if idx < 0 {
			return false
		}

		start := offset + idx
		end := start + len(normalizedKeyword)
		if hasKeywordBoundaryBefore(normalizedContent, start) && hasKeywordBoundaryAfter(normalizedContent, end) {
			return true
		}

		offset = start + 1
		if offset >= len(normalizedContent) {
			return false
		}
	}
}

func hasKeywordBoundaryBefore(value string, start int) bool {
	if start <= 0 {
		return true
	}

	r, _ := utf8.DecodeLastRuneInString(value[:start])
	return !isKeywordWordRune(r)
}

func hasKeywordBoundaryAfter(value string, end int) bool {
	if end >= len(value) {
		return true
	}

	r, _ := utf8.DecodeRuneInString(value[end:])
	return !isKeywordWordRune(r)
}

func isKeywordWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

func buildKeywordMatchPattern(normalizedKeyword string) string {
	if !strings.ContainsAny(normalizedKeyword, `\.+*?()|[]{}^$`) {
		return `(^|[^\pL\pN_])(?:` + regexp.QuoteMeta(normalizedKeyword) + `)([^\pL\pN_]|$)`
	}

	if _, err := regexp.Compile(normalizedKeyword); err == nil {
		if hasExplicitRegexpBoundary(normalizedKeyword) {
			return normalizedKeyword
		}

		return `(^|[^\pL\pN_])(?:` + normalizedKeyword + `)([^\pL\pN_]|$)`
	}

	return `(^|[^\pL\pN_])(?:` + regexp.QuoteMeta(normalizedKeyword) + `)([^\pL\pN_]|$)`
}

func hasExplicitRegexpBoundary(value string) bool {
	if strings.Contains(value, `\b`) || strings.Contains(value, `\m`) || strings.Contains(value, `\M`) {
		return true
	}

	if strings.HasPrefix(value, "^") || strings.HasSuffix(value, "$") {
		return true
	}

	return false
}

func SyncBrand(ctx context.Context, dbConn *gorm.DB, brandID uint) error {
	window := ResolveTopicsWindow(time.Now().UTC(), time.Time{}, time.Time{})
	return SyncBrandForWindow(ctx, dbConn, brandID, window)
}

func SyncBrandForWindow(ctx context.Context, dbConn *gorm.DB, brandID uint, window TimeWindow) error {
	var brand Brand
	err := dbConn.WithContext(ctx).
		Where("id = ?", brandID).
		Preload("Keywords", func(tx *gorm.DB) *gorm.DB {
			return tx.Order("id ASC")
		}).
		First(&brand).Error
	if err != nil {
		return err
	}

	sourceKeys := NormalizeSourceKeys(brand.SourceKeys)
	matcher := compileBrandMatcher(brand)

	if err := dbConn.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("brand_id = ?", brand.ID).Delete(&BrandMessage{}).Error; err != nil {
			return err
		}

		if len(sourceKeys) == 0 {
			return nil
		}

		var messages []Message
		query := tx.Where("source_key IN ?", sourceKeys)
		if !window.From.IsZero() {
			query = query.Where("published_at >= ?", window.From.UTC())
		}
		if !window.To.IsZero() {
			query = query.Where("published_at <= ?", window.To.UTC())
		}
		if err := query.
			Order("id ASC").
			Find(&messages).Error; err != nil {
			return err
		}

		links := make([]BrandMessage, 0, len(messages))
		for _, msg := range messages {
			if !matcher.matches(strings.ToLower(strings.TrimSpace(msg.Title + "\n" + msg.Body))) {
				continue
			}
			links = append(links, BrandMessage{
				BrandID:   brand.ID,
				MessageID: msg.ID,
			})
		}

		if len(links) == 0 {
			return nil
		}

		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&links).Error
	}); err != nil {
		return err
	}

	return MarkBrandsTopicsDirtyWindow(ctx, dbConn, []uint{brandID}, window.From, window.To)
}
