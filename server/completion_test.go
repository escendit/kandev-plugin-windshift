package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type windshiftStub struct {
	client         *WindshiftClient
	callsRef       *[]recordedRequest
	failTransition bool
	// failWorklogsFrom makes the Nth and later worklog POSTs fail (1-based);
	// zero never fails.
	failWorklogsFrom int
	worklogPosts     int
	// item is the GET /items/42 response body; empty answers 404.
	item string
}

// newWindshiftStub serves the routes a completion uses. The route map is read
// per request, so the transition route can be made to fail mid-test.
func newWindshiftStub(t *testing.T) *windshiftStub {
	stub := &windshiftStub{}
	routes := map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/42/available-transitions": reply(200, `{"data":{"current_status":"In Progress","available_transitions":[
			{"id":2,"name":"In Progress","builtin_key":"in_progress","value":"in_progress"},
			{"id":5,"name":"Review","builtin_key":"","value":"review"},
			{"id":9,"name":"Done","builtin_key":"done","value":"done"}]}}`),
		"POST /rest/api/v2/items/42/comments": reply(201, `{"data":{"id":1}}`),
		"GET /rest/api/v2/items/42": func(w http.ResponseWriter) {
			if stub.item == "" {
				reply(404, `{"error":{"code":"not_found","message":"no item"}}`)(w)
				return
			}
			reply(200, stub.item)(w)
		},
		"POST /rest/api/v2/time/worklogs": func(w http.ResponseWriter) {
			stub.worklogPosts++
			if stub.failWorklogsFrom > 0 && stub.worklogPosts >= stub.failWorklogsFrom {
				reply(503, `{"error":{"code":"unavailable","message":"down"}}`)(w)
				return
			}
			reply(201, `{"data":{"id":77}}`)(w)
		},
		"POST /rest/api/v2/items/42/transition": func(w http.ResponseWriter) {
			if stub.failTransition {
				reply(503, `{"error":{"code":"unavailable","message":"down"}}`)(w)
				return
			}
			reply(200, `{"data":{"no_op":false}}`)(w)
		},
	}
	stub.client, stub.callsRef = fakeWindshift(t, routes)
	return stub
}

func (s *windshiftStub) paths() []string {
	var out []string
	for _, c := range *s.callsRef {
		if c.Method != http.MethodGet {
			out = append(out, c.Method+" "+c.Path)
		}
	}
	return out
}

func (s *windshiftStub) bodies(path string) []map[string]any {
	var out []map[string]any
	for _, c := range *s.callsRef {
		if c.Path == path {
			out = append(out, c.Body)
		}
	}
	return out
}

type completionFixture struct {
	host    *fakeHost
	stub    *windshiftStub
	service *CompletionService
}

func newCompletionFixture(t *testing.T, mutate func(*WorkspaceSettings)) *completionFixture {
	host := newFakeHost(t)
	stub := newWindshiftStub(t)
	store := Store{Host: host}
	ctx := context.Background()

	settings := validSettings()
	settings.Timezone = "UTC"
	settings.AutoClose = true
	settings.AutoBookTime = true
	if mutate != nil {
		mutate(&settings)
	}
	require.NoError(t, store.SaveSettings(ctx, "ws-a", settings))
	require.NoError(t, store.SaveToken(ctx, "ws-a", "crw_test"))
	require.NoError(t, store.SaveLink(ctx, "task-1", TaskLink{WorkspaceID: "ws-a", BaseURL: "https://windshift.example.com", WindshiftWorkspaceID: 7, ItemID: 42, ItemKey: "WEB-12", ItemTitle: "Fix login", TimeProjectID: 4}))
	host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login", State: "COMPLETED"}
	host.sessions = []pluginsdk.Session{session("s1", "task-1", "2026-11-29T08:00:00Z", "2026-11-29T08:50:00Z")}

	service := &CompletionService{
		Store:     store,
		NewClient: func(base, token string) *WindshiftClient { return stub.client },
		Now:       func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) },
	}
	return &completionFixture{host: host, stub: stub, service: service}
}

func session(id, taskID, start, end string) pluginsdk.Session {
	s := pluginsdk.Session{ID: id, TaskID: taskID, StartedAt: start}
	if end != "" {
		s.EndedAt = &end
	}
	return s
}

func completedEvent(id string) *pluginsdk.Event {
	return &pluginsdk.Event{
		EventID: id, EventType: "task.state_changed", WorkspaceID: "ws-a", OccurredAt: "2026-11-29T09:00:00Z",
		Payload: map[string]any{"task_id": "task-1", "workspace_id": "ws-a", "old_state": "IN_PROGRESS", "new_state": "COMPLETED"},
	}
}

func TestCompletionClosesCommentsAndBooksOnce(t *testing.T) {
	f := newCompletionFixture(t, nil)
	ctx := context.Background()

	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")))
	assert.Equal(t, []string{
		"POST /rest/api/v2/items/42/comments",
		"POST /rest/api/v2/items/42/transition",
		"POST /rest/api/v2/time/worklogs",
	}, f.stub.paths())
	assert.Equal(t, float64(9), f.stub.bodies("/rest/api/v2/items/42/transition")[0]["to_status_id"], "first Done-type status")
	assert.Contains(t, f.stub.bodies("/rest/api/v2/items/42/comments")[0]["content"], "Kandev: fix login")
	worklog := f.stub.bodies("/rest/api/v2/time/worklogs")[0]
	assert.Equal(t, float64(60), worklog["duration_minutes"], "50 minutes rounded up to 30-minute increments")
	assert.Equal(t, float64(4), worklog["project_id"])
	assert.Equal(t, float64(42), worklog["item_id"])
	assert.Equal(t, "08:00", worklog["start_time"])
	assert.Equal(t, "09:00", worklog["end_time"])
	assert.Equal(t, "Kandev: fix login", worklog["description"])

	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")), "duplicate delivery")
	assert.Len(t, f.stub.paths(), 3, "a duplicate delivery must not repeat anything")
}

func TestCompletionIgnoresOtherStatesAndUnlinkedTasks(t *testing.T) {
	f := newCompletionFixture(t, nil)
	ctx := context.Background()

	inProgress := completedEvent("evt-2")
	inProgress.Payload["new_state"] = "IN_PROGRESS"
	require.NoError(t, f.service.HandleEvent(ctx, inProgress))

	unlinked := completedEvent("evt-3")
	unlinked.Payload["task_id"] = "task-unlinked"
	require.NoError(t, f.service.HandleEvent(ctx, unlinked))

	other := completedEvent("evt-4")
	other.EventType = "task.created"
	require.NoError(t, f.service.HandleEvent(ctx, other))

	assert.Empty(t, f.stub.paths())
}

func TestCompletionRejectsLinkFromAnotherWorkspace(t *testing.T) {
	f := newCompletionFixture(t, nil)
	evt := completedEvent("evt-5")
	evt.WorkspaceID = "ws-b"
	evt.Payload["workspace_id"] = "ws-b"
	require.NoError(t, f.service.HandleEvent(context.Background(), evt))
	assert.Empty(t, f.stub.paths(), "a link belongs to its own Kandev workspace's settings")
}

func TestCompletionRespectsCheckboxes(t *testing.T) {
	t.Run("book only", func(t *testing.T) {
		f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.AutoClose = false })
		require.NoError(t, f.service.HandleEvent(context.Background(), completedEvent("e")))
		assert.Equal(t, []string{"POST /rest/api/v2/time/worklogs"}, f.stub.paths())
	})
	t.Run("close without comment", func(t *testing.T) {
		f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.CommentOnClose = false; s.AutoBookTime = false })
		require.NoError(t, f.service.HandleEvent(context.Background(), completedEvent("e")))
		assert.Equal(t, []string{"POST /rest/api/v2/items/42/transition"}, f.stub.paths())
	})
	t.Run("configured close status", func(t *testing.T) {
		f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.CloseStatusID = 5; s.AutoBookTime = false })
		require.NoError(t, f.service.HandleEvent(context.Background(), completedEvent("e")))
		assert.Equal(t, float64(5), f.stub.bodies("/rest/api/v2/items/42/transition")[0]["to_status_id"])
	})
	t.Run("rounding off", func(t *testing.T) {
		f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.AutoClose = false; s.RoundingEnabled = false })
		require.NoError(t, f.service.HandleEvent(context.Background(), completedEvent("e")))
		assert.Equal(t, float64(50), f.stub.bodies("/rest/api/v2/time/worklogs")[0]["duration_minutes"])
	})
}

func TestCompletionBooksOnlyNewSessionsWhenReopened(t *testing.T) {
	f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.AutoClose = false })
	ctx := context.Background()
	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")))

	f.host.sessions = append(f.host.sessions, session("s2", "task-1", "2026-11-29T10:00:00Z", "2026-11-29T10:10:00Z"))
	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-2")))

	worklogs := f.stub.bodies("/rest/api/v2/time/worklogs")
	require.Len(t, worklogs, 2)
	assert.Equal(t, float64(30), worklogs[1]["duration_minutes"], "only the new 10 minutes, rounded up to 30")
	assert.Equal(t, "10:00", worklogs[1]["start_time"])

	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-3")))
	assert.Len(t, f.stub.bodies("/rest/api/v2/time/worklogs"), 2, "nothing new to book")
}

func TestCompletionUsesEventTimeForUnfinishedSessions(t *testing.T) {
	f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.AutoClose = false; s.RoundingEnabled = false })
	f.host.sessions = []pluginsdk.Session{session("s1", "task-1", "2026-11-29T08:30:00Z", "")}
	require.NoError(t, f.service.HandleEvent(context.Background(), completedEvent("e")))
	assert.Equal(t, float64(30), f.stub.bodies("/rest/api/v2/time/worklogs")[0]["duration_minutes"])
}

func TestCompletionRetryDoesNotRepeatTheComment(t *testing.T) {
	f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.AutoBookTime = false })
	ctx := context.Background()
	f.stub.failTransition = true
	err := f.service.HandleEvent(ctx, completedEvent("evt-1"))
	require.Error(t, err, "a failed step asks Kandev to retry")
	assert.NotContains(t, err.Error(), "crw_test")

	f.stub.failTransition = false
	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")))
	paths := strings.Join(f.stub.paths(), "\n")
	assert.Equal(t, 1, strings.Count(paths, "/comments"))
	assert.Equal(t, 2, strings.Count(paths, "/transition"))
}

func TestCompletionWithoutTimeProjectFails(t *testing.T) {
	f := newCompletionFixture(t, func(s *WorkspaceSettings) { s.AutoClose = false })
	require.NoError(t, f.service.Store.SaveLink(context.Background(), "task-1", TaskLink{WorkspaceID: "ws-a", BaseURL: "https://windshift.example.com", WindshiftWorkspaceID: 7, ItemID: 42, ItemKey: "WEB-12"}))
	err := f.service.HandleEvent(context.Background(), completedEvent("e"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "time project")
}

func TestCompletionBooksOnTheItemsInheritedTimeProject(t *testing.T) {
	for name, defaultProject := range map[string]int{"no default": 0, "default set": 8} {
		t.Run(name, func(t *testing.T) {
			f := newCompletionFixture(t, func(s *WorkspaceSettings) {
				s.AutoClose = false
				s.DefaultTimeProjectID = defaultProject
			})
			// A link saved before inherited projects were read has no project.
			require.NoError(t, f.service.Store.SaveLink(context.Background(), "task-1", TaskLink{WorkspaceID: "ws-a", BaseURL: "https://windshift.example.com", WindshiftWorkspaceID: 7, ItemID: 42, ItemKey: "WEB-12"}))
			f.stub.item = `{"data":{"id":42,"workspace_id":7,"key":"WEB-12","time_project_id":null,"effective_project_id":3}}`

			require.NoError(t, f.service.HandleEvent(context.Background(), completedEvent("e")))
			worklogs := f.stub.bodies("/rest/api/v2/time/worklogs")
			require.Len(t, worklogs, 1)
			assert.Equal(t, float64(3), worklogs[0]["project_id"])
		})
	}
}

func TestManualBookingLeavesRunningSessionsForLater(t *testing.T) {
	f := newCompletionFixture(t, nil)
	ctx := context.Background()
	f.host.sessions = append(f.host.sessions, session("s2", "task-1", "2026-11-29T10:00:00Z", ""))

	tc, err := f.service.load(ctx, "ws-a", "task-1")
	require.NoError(t, err)
	result, err := f.service.bookTime(ctx, tc, time.Time{}, "manual-book")
	require.NoError(t, err)
	assert.Equal(t, 60, result.Minutes, "only the ended session is booked")

	ledger, _ := f.service.Store.Ledger(ctx, "task-1")
	assert.Equal(t, []string{"s1"}, ledger.BookedSessions, "the running session stays unbooked")

	end := "2026-11-29T10:20:00Z"
	f.host.sessions[1].EndedAt = &end
	tc, err = f.service.load(ctx, "ws-a", "task-1")
	require.NoError(t, err)
	result, err = f.service.bookTime(ctx, tc, time.Time{}, "manual-book")
	require.NoError(t, err)
	assert.Equal(t, 30, result.Minutes, "the session is booked once it has ended")
	assert.Len(t, f.stub.bodies("/rest/api/v2/time/worklogs"), 2)
}

func TestManualBookingRetryDoesNotDuplicateWorklogs(t *testing.T) {
	f := newCompletionFixture(t, nil)
	ctx := context.Background()
	f.host.sessions = []pluginsdk.Session{session("s1", "task-1", "2026-11-28T23:00:00Z", "2026-11-29T01:00:00Z")}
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
	assert.Equal(t, []string{"s1"}, ledger.BookedSessions)
	assert.Len(t, ledger.WorklogIDs, 2)
}

func TestCompletionIgnoresLinksFromAPreviousConnection(t *testing.T) {
	ctx := context.Background()
	for name, mutate := range map[string]func(*WorkspaceSettings){
		"another instance":  func(s *WorkspaceSettings) { s.BaseURL = "https://other.example.com" },
		"another workspace": func(s *WorkspaceSettings) { s.WindshiftWorkspaceID = 8 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newCompletionFixture(t, mutate)
			require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")))
			assert.Empty(t, f.stub.paths(), "item 42 may be a different item now; nothing is closed or booked")
		})
	}
}

func TestCompletionIsSkippedWhileWindshiftIsDisabled(t *testing.T) {
	f := newCompletionFixture(t, nil)
	ctx := context.Background()
	store := Store{Host: f.host}
	require.NoError(t, store.SetEnabled(ctx, "ws-a", false))

	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-1")))
	assert.Empty(t, *f.stub.callsRef, "a disabled workspace makes no Windshift calls")
	ledger, err := store.Ledger(ctx, "task-1")
	require.NoError(t, err)
	assert.Empty(t, ledger.ProcessedEvents, "nothing is recorded")
	assert.Empty(t, ledger.BookedSessions)

	require.NoError(t, store.SetEnabled(ctx, "ws-a", true))
	require.NoError(t, f.service.HandleEvent(ctx, completedEvent("evt-2")))
	assert.Equal(t, []string{
		"POST /rest/api/v2/items/42/comments",
		"POST /rest/api/v2/items/42/transition",
		"POST /rest/api/v2/time/worklogs",
	}, f.stub.paths(), "turning it back on restores the automation")
}
