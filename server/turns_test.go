package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestTurnsAvailability(t *testing.T) {
	cases := map[string]struct {
		support   turnSupport
		available bool
		reason    string
	}{
		"older Kandev":          {support: turnSupport{}, reason: "Kandev 0.106.0"},
		"discovery fails":       {support: turnSupport{enabled: true, capErr: errors.New("boom")}, reason: "boom"},
		"not supported":         {support: turnSupport{enabled: true, reason: "session_turn_timing_data_unavailable"}, reason: "session_turn_timing_data_unavailable"},
		"not granted":           {support: turnSupport{enabled: true, supported: true}, reason: sessionTurnsGrant},
		"supported and granted": {support: turnSupport{enabled: true, supported: true, authorized: true}, available: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			host := newFakeHost(t)
			host.turnSupport = tc.support
			got := turnsAvailability(context.Background(), host, "ws-a")
			assert.Equal(t, tc.available, got.Available)
			if tc.available {
				assert.Empty(t, got.Reason)
			} else {
				assert.Contains(t, got.Reason, tc.reason)
			}
		})
	}
}

func turnsFixture(t *testing.T) (*completionFixture, *taskContext) {
	f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.TimeSource = TimeSourceTurns })
	f.host.turnSupport = turnSupport{enabled: true, supported: true, authorized: true}
	f.host.sessions = []pluginsdk.Session{
		session("s1", "task-1", "2026-11-29T08:00:00Z", "2026-11-29T12:00:00Z"),
		session("s2", "task-1", "2026-11-29T09:00:00Z", ""),
	}
	f.host.turnSupport.turns = []fakeTurn{
		turn("t1", "task-1", "s1", "2026-11-29T08:00:00Z", "2026-11-29T08:10:00Z"),
		turn("t2", "task-1", "s1", "2026-11-29T11:00:00Z", "2026-11-29T11:20:00Z"),
		turn("t3", "task-1", "s2", "2026-11-29T09:00:00Z", "2026-11-29T09:05:00Z"),
		turn("t4", "task-1", "s2", "2026-11-29T09:30:00Z", ""),
		turn("t5", "task-1", "s2", "2026-11-29T09:40:00Z", "2026-11-29T09:40:00Z"),
		turn("other", "task-2", "s9", "2026-11-29T08:00:00Z", "2026-11-29T09:00:00Z"),
	}
	tc, err := f.service.load(context.Background(), "ws-a", "task-1")
	require.NoError(t, err)
	return f, tc
}

func utc(s string) time.Time {
	parsed, _ := time.Parse(time.RFC3339, s)
	return parsed
}

func TestUnbookedTurnIntervalsPagesThroughTheTasksTurns(t *testing.T) {
	f, tc := turnsFixture(t)
	f.host.turnSupport.pageSize = 2

	intervals, turns, err := f.service.unbookedTurnIntervals(context.Background(), tc, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, []Interval{
		{utc("2026-11-29T08:00:00Z"), utc("2026-11-29T08:10:00Z")},
		{utc("2026-11-29T11:00:00Z"), utc("2026-11-29T11:20:00Z")},
		{utc("2026-11-29T09:00:00Z"), utc("2026-11-29T09:05:00Z")},
	}, intervals, "the open turn waits and the zero-length turn books nothing")
	assert.Equal(t, []bookedTurn{{"t1", "s1"}, {"t2", "s1"}, {"t3", "s2"}}, turns)

	queries := f.host.turnSupport.queries
	require.Len(t, queries, 3, "five task turns in pages of two")
	for i, q := range queries {
		assert.Equal(t, "ws-a", q.WorkspaceID)
		assert.Equal(t, "task-1", q.TaskID)
		assert.Empty(t, q.SessionID)
		assert.NotEmpty(t, q.RequestID)
		if i > 0 {
			assert.Equal(t, "snap-1", q.Page.SnapshotVersion)
			assert.NotEmpty(t, q.Page.Cursor)
		}
	}
}

func TestUnbookedTurnIntervalsBooksOpenTurnsUpToOpenEnd(t *testing.T) {
	f, tc := turnsFixture(t)
	intervals, turns, err := f.service.unbookedTurnIntervals(context.Background(), tc, utc("2026-11-29T10:00:00Z"))
	require.NoError(t, err)
	assert.Contains(t, intervals, Interval{utc("2026-11-29T09:30:00Z"), utc("2026-11-29T10:00:00Z")})
	assert.Contains(t, turns, bookedTurn{"t4", "s2"})
}

func TestUnbookedTurnIntervalsSkipsBookedTurnsAndSessions(t *testing.T) {
	f, tc := turnsFixture(t)
	tc.ledger.MarkTurnsBooked([]bookedTurn{{"t1", "s1"}})
	tc.ledger.MarkSessionsBooked([]string{"s2"})

	_, turns, err := f.service.unbookedTurnIntervals(context.Background(), tc, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, []bookedTurn{{"t2", "s1"}}, turns)
}

func TestUnbookedTurnIntervalsQueriesPerSessionWhenTheTaskIsTooLarge(t *testing.T) {
	f, tc := turnsFixture(t)
	f.host.turnSupport.taskErr = status.Error(codes.ResourceExhausted, "snapshot limit")

	_, turns, err := f.service.unbookedTurnIntervals(context.Background(), tc, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, []bookedTurn{{"t1", "s1"}, {"t2", "s1"}, {"t3", "s2"}}, turns)
	var sessions []string
	for _, q := range f.host.turnSupport.queries[1:] {
		sessions = append(sessions, q.SessionID)
	}
	assert.Equal(t, []string{"s1", "s2"}, sessions)
}

func TestUnbookedTurnIntervalsReturnsHostErrors(t *testing.T) {
	f, tc := turnsFixture(t)
	f.host.turnSupport.listErr = status.Error(codes.PermissionDenied, "grant revoked")
	_, _, err := f.service.unbookedTurnIntervals(context.Background(), tc, time.Time{})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

func TestCompletionBooksAgentTurns(t *testing.T) {
	f, _ := turnsFixture(t)
	ctx := context.Background()
	settings, _, _ := f.service.Store.LoadSettings(ctx, "ws-a")
	settings.AutoClose = false
	settings.RoundingEnabled = false
	require.NoError(t, f.service.Store.SaveSettings(ctx, "ws-a", settings))

	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")))
	worklogs := f.stub.bodies("/rest/api/v2/time/worklogs")
	require.Len(t, worklogs, 1)
	assert.Equal(t, float64(35), worklogs[0]["duration_minutes"], "10 + 20 + 5 minutes of turns, not the 4-hour session")
	assert.Equal(t, "08:00", worklogs[0]["start_time"])

	ledger, _ := f.service.Store.Ledger(ctx, "task-1")
	assert.Equal(t, []string{"t1", "t2", "t3"}, ledger.BookedTurns)
	assert.Equal(t, []string{"s1", "s2"}, ledger.TurnSessions)
	assert.Empty(t, ledger.BookedSessions)

	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")), "duplicate delivery")
	assert.Len(t, f.stub.bodies("/rest/api/v2/time/worklogs"), 1)

	end := "2026-11-29T09:45:00Z"
	f.host.turnSupport.turns[3].CompletedAt = &end
	tc, err := f.service.load(ctx, "ws-a", "task-1")
	require.NoError(t, err)
	result, err := f.service.bookTime(ctx, tc, time.Time{}, "manual-book")
	require.NoError(t, err)
	assert.Equal(t, 15, result.Minutes, "only the turn that has since finished")
	assert.Equal(t, TimeSourceTurns, result.Source)
	assert.Empty(t, result.Warning)
}

func TestBookingFallsBackToSessionsWhenTurnsAreUnavailable(t *testing.T) {
	cases := map[string]struct {
		mutate func(*turnSupport)
		reason string
	}{
		"older Kandev":   {func(ts *turnSupport) { *ts = turnSupport{} }, "Kandev 0.106.0"},
		"not granted":    {func(ts *turnSupport) { ts.authorized = false }, sessionTurnsGrant},
		"grant revoked":  {func(ts *turnSupport) { ts.listErr = status.Error(codes.PermissionDenied, "revoked") }, "revoked"},
		"method missing": {func(ts *turnSupport) { ts.listErr = status.Error(codes.Unimplemented, "unknown method") }, "unknown method"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, _ := turnsFixture(t)
			tc.mutate(&f.host.turnSupport)
			ctx := context.Background()
			task, err := f.service.load(ctx, "ws-a", "task-1")
			require.NoError(t, err)

			result, err := f.service.bookTime(ctx, task, time.Time{}, "manual-book")
			require.NoError(t, err, "unavailable turns never block booking")
			assert.Equal(t, TimeSourceSessions, result.Source)
			assert.Contains(t, result.Warning, tc.reason)
			assert.Equal(t, 240, result.Minutes, "the ended 4-hour session")

			ledger, _ := f.service.Store.Ledger(ctx, "task-1")
			assert.Equal(t, []string{"s1"}, ledger.BookedSessions)
			assert.Empty(t, ledger.BookedTurns)
		})
	}
}

func TestCompletionRetriesOtherTurnReadErrors(t *testing.T) {
	f, _ := turnsFixture(t)
	f.host.turnSupport.listErr = status.Error(codes.Internal, "database is locked")
	err := f.service.HandleEvent(context.Background(), completedEvent("evt-1"))
	require.Error(t, err, "a transient failure asks Kandev to redeliver")
	assert.Contains(t, err.Error(), "database is locked")
	assert.Empty(t, f.stub.bodies("/rest/api/v2/time/worklogs"))
}

func TestSessionsModeSkipsSessionsWithBookedTurns(t *testing.T) {
	f, tc := turnsFixture(t)
	ctx := context.Background()
	_, err := f.service.bookTime(ctx, tc, time.Time{}, "manual-book")
	require.NoError(t, err)

	settings, _, _ := f.service.Store.LoadSettings(ctx, "ws-a")
	settings.TimeSource = TimeSourceSessions
	require.NoError(t, f.service.Store.SaveSettings(ctx, "ws-a", settings))
	f.host.sessions = append(f.host.sessions, session("s3", "task-1", "2026-11-29T13:00:00Z", "2026-11-29T13:10:00Z"))

	tc, err = f.service.load(ctx, "ws-a", "task-1")
	require.NoError(t, err)
	result, err := f.service.bookTime(ctx, tc, time.Time{}, "manual-book")
	require.NoError(t, err)
	assert.Equal(t, TimeSourceSessions, result.Source)
	assert.Equal(t, 30, result.Minutes, "only the new session; s1 and s2 had turns booked")
}

func TestTurnBookingRetryDoesNotDuplicateWorklogs(t *testing.T) {
	f, _ := turnsFixture(t)
	ctx := context.Background()
	f.host.turnSupport.turns = []fakeTurn{
		turn("t1", "task-1", "s1", "2026-11-28T23:00:00Z", "2026-11-28T23:30:00Z"),
		turn("t2", "task-1", "s1", "2026-11-29T01:00:00Z", "2026-11-29T01:20:00Z"),
	}
	f.stub.failWorklogsFrom = 2

	tc, err := f.service.load(ctx, "ws-a", "task-1")
	require.NoError(t, err)
	_, err = f.service.bookTime(ctx, tc, time.Time{}, "manual-book")
	require.Error(t, err, "the second day's worklog fails")

	f.stub.failWorklogsFrom = 0
	tc, err = f.service.load(ctx, "ws-a", "task-1")
	require.NoError(t, err)
	_, err = f.service.bookTime(ctx, tc, time.Time{}, "manual-book")
	require.NoError(t, err)

	var dates []any
	for _, b := range f.stub.bodies("/rest/api/v2/time/worklogs") {
		dates = append(dates, b["date"])
	}
	assert.Equal(t, []any{"2026-11-28", "2026-11-29", "2026-11-29"}, dates, "the retry only repeats the failed day")
	ledger, _ := f.service.Store.Ledger(ctx, "task-1")
	assert.Equal(t, []string{"t1", "t2"}, ledger.BookedTurns)
	assert.Len(t, ledger.WorklogIDs, 2)
}

func TestTurnOutageIsRetriedBeforeFallingBackToSessions(t *testing.T) {
	f, _ := turnsFixture(t)
	f.host.turnSupport.listErr = status.Error(codes.Unavailable, "timing source unavailable")
	ctx := context.Background()

	for attempt := 1; attempt <= turnOutageRetries; attempt++ {
		err := f.service.HandleEvent(ctx, completedEvent("evt-1"))
		require.Error(t, err, "delivery %d asks Kandev to redeliver", attempt)
		assert.Contains(t, err.Error(), "timing source unavailable")
		assert.Empty(t, f.stub.bodies("/rest/api/v2/time/worklogs"))
	}

	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")), "the last delivery falls back")
	assert.NotEmpty(t, f.stub.bodies("/rest/api/v2/time/worklogs"))
	ledger, _ := f.service.Store.Ledger(ctx, "task-1")
	assert.Contains(t, ledger.BookedSessions, "s1")
	assert.Empty(t, ledger.BookedTurns)
	assert.Empty(t, ledger.TurnOutages)
}

func TestTurnOutageCountResetsOnceTurnsAreReadable(t *testing.T) {
	f, _ := turnsFixture(t)
	f.host.turnSupport.listErr = status.Error(codes.Unavailable, "timing source unavailable")
	ctx := context.Background()
	require.Error(t, f.service.HandleEvent(ctx, completedEvent("evt-1")))

	f.host.turnSupport.listErr = nil
	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")))
	ledger, _ := f.service.Store.Ledger(ctx, "task-1")
	assert.NotEmpty(t, ledger.BookedTurns, "turns were booked, not sessions")
	assert.Empty(t, ledger.BookedSessions)
	assert.Empty(t, ledger.TurnOutages)
}

func TestFailedTurnsDiscoveryIsRetriedBeforeFallingBackToSessions(t *testing.T) {
	f, _ := turnsFixture(t)
	f.host.turnSupport.capErr = status.Error(codes.Unavailable, "host restarting")
	ctx := context.Background()

	for attempt := 1; attempt <= turnOutageRetries; attempt++ {
		err := f.service.HandleEvent(ctx, completedEvent("evt-1"))
		require.Error(t, err, "delivery %d asks Kandev to redeliver", attempt)
		assert.Contains(t, err.Error(), "host restarting")
		assert.Empty(t, f.stub.bodies("/rest/api/v2/time/worklogs"))
	}

	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")), "the last delivery falls back")
	ledger, _ := f.service.Store.Ledger(ctx, "task-1")
	assert.Equal(t, []string{"s1"}, ledger.BookedSessions)
	assert.Empty(t, ledger.TurnOutages)
}
