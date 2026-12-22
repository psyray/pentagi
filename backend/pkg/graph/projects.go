package graph

import (
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxProjectNameLen = 120

var allowedProjectColors = map[string]bool{
	"red":    true,
	"orange": true,
	"amber":  true,
	"green":  true,
	"teal":   true,
	"blue":   true,
	"violet": true,
	"pink":   true,
	"slate":  true,
}

var allowedProjectIcons = map[string]bool{
	"folder":    true,
	"target":    true,
	"shield":    true,
	"bug":       true,
	"network":   true,
	"cloud":     true,
	"server":    true,
	"database":  true,
	"globe":     true,
	"lock":      true,
	"code":      true,
	"flag":      true,
	"star":      true,
	"users":     true,
	"briefcase": true,
	"activity":  true,
}

func normalizeProjectName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)

	if trimmed == "" {
		return "", fmt.Errorf("project name is required")
	}

	if utf8.RuneCountInString(trimmed) > maxProjectNameLen {
		return "", fmt.Errorf("project name must not exceed %d characters", maxProjectNameLen)
	}

	return trimmed, nil
}

func normalizeProjectOption(value *string, allowed map[string]bool, field string) (sql.NullString, error) {
	if value == nil {
		return sql.NullString{}, nil
	}

	trimmed := strings.TrimSpace(*value)

	if trimmed == "" {
		return sql.NullString{}, nil
	}

	if !allowed[trimmed] {
		return sql.NullString{}, fmt.Errorf("invalid project %s: %q", field, trimmed)
	}

	return sql.NullString{String: trimmed, Valid: true}, nil
}

func uniqueProjectIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	unique := make([]int64, 0, len(ids))

	for _, id := range ids {
		if seen[id] {
			continue
		}

		seen[id] = true
		unique = append(unique, id)
	}

	return unique
}
