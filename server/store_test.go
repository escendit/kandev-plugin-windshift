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
		"unknown source":    func(s *WorkspaceSettings) { s.TimeSource = "guess" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			s := validSettings()
			mutate(&s)
			assert.Error(t, s.Validate())
		})
	}

	turns := validSettings()
	turns.TimeSource = TimeSourceTurns
	assert.NoError(t, turns.Validate(), "agent turns is a valid time source")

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

func TestLedgerRecordsBookedTurnsAndTheirSessions(t *testing.T) {
	store := Store{Host: newFakeHost(t)}
	ctx := context.Background()

	ledger, err := store.Ledger(ctx, "task-1")
	require.NoError(t, err)
	ledger.MarkTurnsBooked([]bookedTurn{{TurnID: "t1", SessionID: "s1"}, {TurnID: "t2", SessionID: "s1"}, {TurnID: "t1", SessionID: "s1"}})
	require.NoError(t, store.SaveLedger(ctx, "task-1", ledger))

	again, _ := store.Ledger(ctx, "task-1")
	assert.True(t, again.TurnBooked("t1"))
	assert.True(t, again.TurnBooked("t2"))
	assert.False(t, again.TurnBooked("t3"))
	assert.Equal(t, []string{"t1", "t2"}, again.BookedTurns)
	assert.True(t, again.SessionHasBookedTurns("s1"))
	assert.False(t, again.SessionHasBookedTurns("s2"))
	assert.False(t, again.SessionBooked("s1"), "booking turns does not mark the whole session")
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

func TestEnabledIsOffForNewWorkspaces(t *testing.T) {
	store := Store{Host: newFakeHost(t)}
	enabled, err := store.Enabled(context.Background(), "ws-a")
	require.NoError(t, err)
	assert.False(t, enabled, "a workspace that never opted in is off")
}

func TestEnabledDefaultsOnForWorkspacesConfiguredBeforeTheToggle(t *testing.T) {
	ctx := context.Background()
	store := Store{Host: newFakeHost(t)}
	require.NoError(t, store.SaveSettings(ctx, "ws-a", validSettings()))
	require.NoError(t, store.SaveToken(ctx, "ws-a", "crw_a"))

	enabled, err := store.Enabled(ctx, "ws-a")
	require.NoError(t, err)
	assert.True(t, enabled, "upgrading keeps a configured workspace working")

	require.NoError(t, store.SaveSettings(ctx, "ws-b", validSettings()))
	enabled, err = store.Enabled(ctx, "ws-b")
	require.NoError(t, err)
	assert.False(t, enabled, "settings without a token are not a working connection")
}

func TestSetEnabledIsPerWorkspaceAndKeepsTheConnection(t *testing.T) {
	ctx := context.Background()
	store := Store{Host: newFakeHost(t)}
	require.NoError(t, store.SaveSettings(ctx, "ws-a", validSettings()))
	require.NoError(t, store.SaveToken(ctx, "ws-a", "crw_a"))

	require.NoError(t, store.SetEnabled(ctx, "ws-a", false))
	a, _ := store.Enabled(ctx, "ws-a")
	b, _ := store.Enabled(ctx, "ws-b")
	assert.False(t, a, "a stored flag wins over the configured default")
	assert.False(t, b)

	require.NoError(t, store.SetEnabled(ctx, "ws-b", true))
	a, _ = store.Enabled(ctx, "ws-a")
	b, _ = store.Enabled(ctx, "ws-b")
	assert.False(t, a, "enabling one workspace leaves the others alone")
	assert.True(t, b)

	require.NoError(t, store.SetEnabled(ctx, "ws-a", true))
	settings, found, err := store.LoadSettings(ctx, "ws-a")
	require.NoError(t, err)
	assert.True(t, found, "turning off and on keeps the settings")
	assert.Equal(t, validSettings(), settings)
	token, _ := store.Token(ctx, "ws-a")
	assert.Equal(t, "crw_a", token, "and the token")

	assert.Error(t, store.SetEnabled(ctx, "", true))
	_, err = store.Enabled(ctx, "")
	assert.Error(t, err)
}

func TestDisconnectKeepsTheEnabledFlag(t *testing.T) {
	ctx := context.Background()
	store := Store{Host: newFakeHost(t)}
	require.NoError(t, store.SaveSettings(ctx, "ws-a", validSettings()))
	require.NoError(t, store.SaveToken(ctx, "ws-a", "crw_a"))

	// Configured before the toggle existed: no stored flag yet.
	require.NoError(t, store.Disconnect(ctx, "ws-a"))
	enabled, err := store.Enabled(ctx, "ws-a")
	require.NoError(t, err)
	assert.True(t, enabled, "disconnecting clears the connection, not the opt-in")

	require.NoError(t, store.SetEnabled(ctx, "ws-b", true))
	require.NoError(t, store.Disconnect(ctx, "ws-b"))
	enabled, _ = store.Enabled(ctx, "ws-b")
	assert.True(t, enabled)
}

// racingHost turns Windshift off for a workspace right after the first read
// of its flag, the way another admin's toggle would land between Disconnect's
// read and write.
type racingHost struct {
	*fakeHost
	raced bool
}

func (h *racingHost) GetState(ctx context.Context, scope, scopeID, key string) (map[string]any, bool, error) {
	value, found, err := h.fakeHost.GetState(ctx, scope, scopeID, key)
	if key == enabledKey && !h.raced {
		h.raced = true
		require.NoError(h.t, h.fakeHost.SetState(ctx, scope, scopeID, key, map[string]any{"enabled": false}))
	}
	return value, found, err
}

func TestDisconnectDoesNotUndoAConcurrentTurnOff(t *testing.T) {
	ctx := context.Background()
	host := &racingHost{fakeHost: newFakeHost(t)}
	store := Store{Host: host}
	require.NoError(t, store.SetEnabled(ctx, "ws-a", true))
	require.NoError(t, store.SaveSettings(ctx, "ws-a", validSettings()))
	require.NoError(t, store.SaveToken(ctx, "ws-a", "crw_a"))

	require.NoError(t, store.Disconnect(ctx, "ws-a"))
	require.True(t, host.raced)
	enabled, err := store.Enabled(ctx, "ws-a")
	require.NoError(t, err)
	assert.False(t, enabled, "a stored flag is left alone, so another admin's turn-off stands")
}
