package handlers

import (
	"strings"
	"unicode/utf8"
)

const (
	maxTopicPreviewRunes = 200
	maxTopicNameRunes    = 255
)

func cleanTopicText(value string) string {
	return strings.TrimSpace(strings.ToValidUTF8(value, ""))
}

func truncateTopicText(value string, limit int) string {
	value = cleanTopicText(value)
	if limit <= 0 {
		return ""
	}

	if utf8.RuneCountInString(value) <= limit {
		return value
	}

	return string([]rune(value)[:limit])
}
