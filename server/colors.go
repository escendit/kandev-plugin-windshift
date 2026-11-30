package main

import (
	"regexp"
	"strings"
)

// Windshift stores status category and priority colors either as #rrggbb or
// as a Tailwind color name. Kandev's stylesheet has no classes for those
// names, so they become their Tailwind 500 shade.
var tailwindColors = map[string]string{
	"red": "#ef4444", "orange": "#f97316", "amber": "#f59e0b", "yellow": "#eab308",
	"lime": "#84cc16", "green": "#22c55e", "emerald": "#10b981", "teal": "#14b8a6",
	"cyan": "#06b6d4", "sky": "#0ea5e9", "blue": "#3b82f6", "indigo": "#6366f1",
	"violet": "#8b5cf6", "purple": "#a855f7", "fuchsia": "#d946ef", "pink": "#ec4899",
	"rose": "#f43f5e", "zinc": "#71717a", "gray": "#6b7280", "grey": "#6b7280",
}

var (
	hexColor      = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	shortHexColor = regexp.MustCompile(`^#[0-9a-f]{3}$`)
)

// normalizeColor returns a Windshift color as lowercase #rrggbb, or "" when
// it is missing or not a color the UI can safely put in an inline style.
func normalizeColor(s string) string {
	c := strings.ToLower(strings.TrimSpace(s))
	switch {
	case hexColor.MatchString(c):
		return c
	case shortHexColor.MatchString(c):
		return string([]byte{'#', c[1], c[1], c[2], c[2], c[3], c[3]})
	}
	return tailwindColors[c]
}
