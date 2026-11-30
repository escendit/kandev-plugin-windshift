package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validSettings() WorkspaceSettings {
	s := DefaultSettings()
	s.BaseURL = "https://windshift.example.com"
	s.WindshiftWorkspaceID = 7
	s.Timezone = "Europe/Zurich"
	return s
}

func TestDefaultSettings(t *testing.T) {
	s := DefaultSettings()
	assert.False(t, s.AutoClose)
	assert.True(t, s.CommentOnClose)
	assert.False(t, s.AutoBookTime)
	assert.Equal(t, TimeSourceSessions, s.TimeSource)
	assert.True(t, s.RoundingEnabled)
	assert.Equal(t, 30, s.RoundingIncrement)
	assert.Equal(t, RoundUp, s.RoundingMode)
}

func TestSettingsValidation(t *testing.T) {
	assert.NoError(t, validSettings().Validate())

	cases := map[string]func(*WorkspaceSettings){
		"plain http":        func(s *WorkspaceSettings) { s.BaseURL = "http://windshift.example.com" },
		"url with path":     func(s *WorkspaceSettings) { s.BaseURL = "https://windshift.example.com/app" },
		"missing workspace": func(s *WorkspaceSettings) { s.WindshiftWorkspaceID = 0 },
		"bad increment":     func(s *WorkspaceSettings) { s.RoundingIncrement = 7 },
		"bad mode":          func(s *WorkspaceSettings) { s.RoundingMode = "down" },
		"bad timezone":      func(s *WorkspaceSettings) { s.Timezone = "Mars/Base" },
		"server timezone":   func(s *WorkspaceSettings) { s.Timezone = "Local" },
		"empty query":       func(s *WorkspaceSettings) { s.BaseURL = "https://windshift.example.com/?" },
		"empty fragment":    func(s *WorkspaceSettings) { s.BaseURL = "https://windshift.example.com#" },
		"credentials":       func(s *WorkspaceSettings) { s.BaseURL = "https://u:p@windshift.example.com" },
		"turns not yet":     func(s *WorkspaceSettings) { s.TimeSource = TimeSourceTurns },
		"unknown source":    func(s *WorkspaceSettings) { s.TimeSource = "guess" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			s := validSettings()
			mutate(&s)
			assert.Error(t, s.Validate())
		})
	}

	local := validSettings()
	local.BaseURL = "http://localhost:8080"
	assert.NoError(t, local.Validate(), "plain http is allowed for localhost development")
}

func TestStoreKeepsSettingsAndTokensPerWorkspace(t *testing.T) {
	host := newFakeHost(t)
	store := Store{Host: host}
	ctx := context.Background()

	a := validSettings()
	a.AutoClose = true
	require.NoError(t, store.SaveSettings(ctx, "ws-a", a))
	require.NoError(t, store.SaveToken(ctx, "ws-a", "crw_a"))
	b := validSettings()
	b.WindshiftWorkspaceID = 9
	require.NoError(t, store.SaveSettings(ctx, "ws-b", b))
	require.NoError(t, store.SaveToken(ctx, "ws-b", "crw_b"))

	gotA, found, err := store.LoadSettings(ctx, "ws-a")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, a, gotA)
	gotB, _, _ := store.LoadSettings(ctx, "ws-b")
	assert.Equal(t, 9, gotB.WindshiftWorkspaceID)

	tokA, _ := store.Token(ctx, "ws-a")
	tokB, _ := store.Token(ctx, "ws-b")
	assert.Equal(t, "crw_a", tokA)
	assert.Equal(t, "crw_b", tokB)

	_, found, _ = store.LoadSettings(ctx, "ws-c")
	assert.False(t, found)
	tokC, _ := store.Token(ctx, "ws-c")
	assert.Empty(t, tokC)

	for key, value := range host.state {
		assert.NotContains(t, value, "token", "token must not be stored in Host state (%s)", key)
	}

	require.NoError(t, store.Disconnect(ctx, "ws-a"))
	_, found, _ = store.LoadSettings(ctx, "ws-a")
	assert.False(t, found)
	tokA, _ = store.Token(ctx, "ws-a")
	assert.Empty(t, tokA)
	tokB, _ = store.Token(ctx, "ws-b")
	assert.Equal(t, "crw_b", tokB)
}

func TestStoreRejectsEmptyWorkspaceID(t *testing.T) {
	store := Store{Host: newFakeHost(t)}
	assert.Error(t, store.SaveSettings(context.Background(), "", validSettings()))
	assert.Error(t, store.SaveToken(context.Background(), "", "x"))
}

func TestStoreTaskLinkAndLedger(t *testing.T) {
	store := Store{Host: newFakeHost(t)}
	ctx := context.Background()

	_, found, err := store.Link(ctx, "task-1")
	require.NoError(t, err)
	assert.False(t, found)

	link := TaskLink{WorkspaceID: "ws-a", ItemID: 42, ItemKey: "WEB-12", ItemTitle: "Fix login", ItemURL: "https://w/workspaces/7/items/42", TimeProjectID: 4}
	require.NoError(t, store.SaveLink(ctx, "task-1", link))
	got, found, _ := store.Link(ctx, "task-1")
	assert.True(t, found)
	assert.Equal(t, link, got)

	ledger, err := store.Ledger(ctx, "task-1")
	require.NoError(t, err)
	assert.False(t, ledger.Processed("evt-1"))
	ledger.MarkProcessed("evt-1")
	ledger.MarkSessionsBooked([]string{"s1", "s2"})
	require.NoError(t, store.SaveLedger(ctx, "task-1", ledger))

	again, _ := store.Ledger(ctx, "task-1")
	assert.True(t, again.Processed("evt-1"))
	assert.True(t, again.SessionBooked("s1"))
	assert.False(t, again.SessionBooked("s3"))

	require.NoError(t, store.DeleteLink(ctx, "task-1"))
	_, found, _ = store.Link(ctx, "task-1")
	assert.False(t, found)
}

func TestLedgerBoundsProcessedEvents(t *testing.T) {
	var l Ledger
	for i := 0; i < maxProcessedEvents+10; i++ {
		l.MarkProcessed(string(rune('a'+i%26)) + string(rune('0'+i/26)))
	}
	assert.Len(t, l.ProcessedEvents, maxProcessedEvents)
}

func TestLedgerUnmarkStepsWithPrefix(t *testing.T) {
	var l Ledger
	l.MarkStep("a:1")
	l.MarkStep("b")
	l.MarkStep("a:2")
	assert.True(t, l.UnmarkStepsWithPrefix("a:"))
	assert.False(t, l.UnmarkStepsWithPrefix("missing"))
	assert.Equal(t, []string{"b"}, l.CompletedSteps)
}
