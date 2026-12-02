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
