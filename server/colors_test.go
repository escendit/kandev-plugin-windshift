package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeColor(t *testing.T) {
	cases := map[string]string{
		"#22c55e":               "#22c55e",
		"#22C55E":               "#22c55e",
		"  #22c55e ":            "#22c55e",
		"#abc":                  "#aabbcc",
		"green":                 "#22c55e",
		"Emerald":               "#10b981",
		"gray":                  "#6b7280",
		"grey":                  "#6b7280",
		"zinc":                  "#71717a",
		"":                      "",
		"#22c55":                "",
		"#22c55e80":             "",
		"#ggg000":               "",
		"magenta":               "",
		"red;background:url(x)": "",
		"#22c55e;color:red":     "",
		"rgb(1,2,3)":            "",
		"var(--ds-text-subtle)": "",
	}
	for in, want := range cases {
		assert.Equal(t, want, normalizeColor(in), "normalizeColor(%q)", in)
	}
}

func TestNormalizeColorKnowsEveryWindshiftName(t *testing.T) {
	// The Tailwind names Windshift's ValidateColor accepts.
	names := []string{"red", "orange", "amber", "yellow", "lime", "green", "emerald", "teal", "cyan", "sky",
		"blue", "indigo", "violet", "purple", "fuchsia", "pink", "rose", "zinc", "grey", "gray"}
	for _, name := range names {
		assert.Regexp(t, `^#[0-9a-f]{6}$`, normalizeColor(name), name)
	}
}
