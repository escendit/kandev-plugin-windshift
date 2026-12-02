package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const providerItem = `{"data":{"id":42,"key":"WEB-12","title":"Fix login","workspace_id":7,"time_project_id":4,
	"status_name":"Open","updated_at":"2026-11-29T10:00:00Z"}}`

// newProviderFixture is a configured, enabled workspace ws-a whose task-1 is
// linked to item 42 (WEB-12).
func newProviderFixture(t *testing.T, overrides ...map[string]func(http.ResponseWriter)) *actionFixture {
	t.Helper()
	routes := map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/42": reply(200, providerItem),
		"GET /rest/api/v2/items/42/available-transitions": reply(200, `{"data":{"current_status":"Open","available_transitions":[
			{"id":1,"name":"Open","builtin_key":"open","value":"open"},
			{"id":5,"name":"Review","value":"review","screen":{"required_field_count":2}},
			{"id":9,"name":"Done","builtin_key":"done","value":"done"}]}}`),
		"POST /rest/api/v2/items/42/comments": reply(201, `{"data":{"id":501}}`),
		"POST /rest/api/v2/time/worklogs":     reply(201, `{"data":{"id":77}}`),
	}
	f := newActionFixture(t, append([]map[string]func(http.ResponseWriter){routes}, overrides...)...)
	f.configure(t, "ws-a")
	ctx := context.Background()
	require.NoError(t, f.plugin.store().SetEnabled(ctx, "ws-a", true))
	require.NoError(t, f.plugin.store().SaveLink(ctx, "task-1", TaskLink{
		WorkspaceID: "ws-a", BaseURL: "https://windshift.example.com", WindshiftWorkspaceID: 7,
		ItemID: 42, ItemKey: "WEB-12", ItemTitle: "Fix login", ItemURL: "https://windshift.example.com/workspaces/7/items/42",
		TimeProjectID: 4,
	}))
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login", ResourceVersion: "tv1"}
	return f
}

func providerContext(workspaceID, taskID string) *pluginsdk.SourceIssueProviderContext {
	return &pluginsdk.SourceIssueProviderContext{
		WorkspaceId: workspaceID, TaskId: taskID, PluginId: "kandev-plugin-windshift",
		InstallationId: "inst-1", ProviderId: windshiftProviderID,
	}
}

func (f *actionFixture) capabilities(t *testing.T, sourceID string) (*pluginsdk.SourceIssueProviderCapabilitiesResponse, error) {
	t.Helper()
	return f.plugin.GetSourceIssueProviderCapabilities(context.Background(), &pluginsdk.SourceIssueProviderCapabilitiesRequest{
		RequestId: "req-1", Context: providerContext("ws-a", "task-1"), SourceId: sourceID,
	})
}

func (f *actionFixture) writeback(t *testing.T, req *pluginsdk.SourceIssueProviderWritebackRequest) (*pluginsdk.SourceIssueProviderWritebackResponse, error) {
	t.Helper()
	if req.Context == nil {
		req.Context = providerContext("ws-a", "task-1")
	}
	if req.SourceId == "" {
		req.SourceId = "42"
	}
	if req.RequestId == "" {
		req.RequestId = "req-w"
	}
	return f.plugin.ApplySourceIssueProviderWriteback(context.Background(), req)
}

func (f *actionFixture) revision(t *testing.T) string {
	t.Helper()
	caps, err := f.capabilities(t, "42")
	require.NoError(t, err)
	return caps.GetRevision()
}

func TestProviderCapabilitiesDescribeTheLinkedItem(t *testing.T) {
	f := newProviderFixture(t)
	caps, err := f.capabilities(t, "42")
	require.NoError(t, err)

	assert.Equal(t, "42", caps.GetSourceId())
	assert.Equal(t, "WEB-12", caps.GetIdentifier())
	assert.Equal(t, "https://windshift.example.com/workspaces/7/items/42", caps.GetUrl())
	assert.Equal(t, "Fix login", caps.GetTitle())
	assert.Equal(t, "Open", caps.GetStatusName())
	assert.Equal(t, []string{"comment", "transition", "worklog"}, caps.GetOperations())
	require.Len(t, caps.GetTransitions(), 1, "the current status and statuses with required fields are left out")
	assert.Equal(t, "9", caps.GetTransitions()[0].GetTargetId())
	assert.Equal(t, "Done", caps.GetTransitions()[0].GetTargetName())
	assert.NotEmpty(t, caps.GetRevision())

	again, err := f.capabilities(t, "42")
	require.NoError(t, err)
	assert.Equal(t, caps.GetRevision(), again.GetRevision(), "an unchanged item keeps its revision")
}

func TestProviderRevisionChangesWithTheItem(t *testing.T) {
	item := providerItem
	f := newProviderFixture(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/42": func(w http.ResponseWriter) { reply(200, item)(w) },
	})
	before := f.revision(t)
	item = strings.Replace(providerItem, "10:00:00Z", "11:00:00Z", 1)
	assert.NotEqual(t, before, f.revision(t))
}

func TestProviderOmitsWorklogsWithoutATimeProject(t *testing.T) {
	f := newProviderFixture(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/42": reply(200, `{"data":{"id":42,"key":"WEB-12","title":"Fix login","workspace_id":7,"updated_at":"2026-11-29T10:00:00Z"}}`),
	})
	link, _, err := f.plugin.store().Link(context.Background(), "task-1")
	require.NoError(t, err)
	link.TimeProjectID = 0
	require.NoError(t, f.plugin.store().SaveLink(context.Background(), "task-1", link))

	caps, err := f.capabilities(t, "42")
	require.NoError(t, err)
	assert.Equal(t, []string{"comment", "transition"}, caps.GetOperations())
}

func TestProviderCapabilityErrors(t *testing.T) {
	cases := []struct {
		name     string
		sourceID string
		setup    func(t *testing.T, f *actionFixture)
		routes   map[string]func(http.ResponseWriter)
		code     codes.Code
	}{
		{name: "bad source id", sourceID: "WEB-12", code: codes.InvalidArgument},
		{name: "disabled workspace", sourceID: "42", code: codes.PermissionDenied, setup: func(t *testing.T, f *actionFixture) {
			require.NoError(t, f.plugin.store().SetEnabled(context.Background(), "ws-a", false))
		}},
		{name: "disconnected workspace", sourceID: "42", code: codes.PermissionDenied, setup: func(t *testing.T, f *actionFixture) {
			require.NoError(t, f.plugin.store().Disconnect(context.Background(), "ws-a"))
		}},
		{name: "task unlinked", sourceID: "42", code: codes.FailedPrecondition, setup: func(t *testing.T, f *actionFixture) {
			require.NoError(t, f.plugin.store().DeleteLink(context.Background(), "task-1"))
		}},
		{name: "task linked to another item", sourceID: "43", code: codes.FailedPrecondition},
		{name: "item moved out of the workspace", sourceID: "42", code: codes.NotFound, routes: map[string]func(http.ResponseWriter){
			"GET /rest/api/v2/items/42": reply(200, `{"data":{"id":42,"key":"OPS-1","workspace_id":8}}`),
		}},
		{name: "token rejected", sourceID: "42", code: codes.PermissionDenied, routes: map[string]func(http.ResponseWriter){
			"GET /rest/api/v2/items/42": reply(401, `{"error":{"code":"unauthorized","message":"bad token"}}`),
		}},
		{name: "item gone", sourceID: "42", code: codes.NotFound, routes: map[string]func(http.ResponseWriter){
			"GET /rest/api/v2/items/42": reply(404, `{"error":{"code":"not_found","message":"gone"}}`),
		}},
		{name: "rate limited", sourceID: "42", code: codes.ResourceExhausted, routes: map[string]func(http.ResponseWriter){
			"GET /rest/api/v2/items/42": reply(429, `{"error":{"code":"rate_limited","message":"slow down"}}`),
		}},
		{name: "windshift down", sourceID: "42", code: codes.Unavailable, routes: map[string]func(http.ResponseWriter){
			"GET /rest/api/v2/items/42": reply(503, `{"error":{"code":"unavailable","message":"down"}}`),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var overrides []map[string]func(http.ResponseWriter)
			if tc.routes != nil {
				overrides = append(overrides, tc.routes)
			}
			f := newProviderFixture(t, overrides...)
			if tc.setup != nil {
				tc.setup(t, f)
			}
			_, err := f.capabilities(t, tc.sourceID)
			require.Error(t, err)
			assert.Equal(t, tc.code, status.Code(err), err.Error())
		})
	}
}

func TestProviderUsesOnlyTheHostContext(t *testing.T) {
	f := newProviderFixture(t)
	_, err := f.plugin.GetSourceIssueProviderCapabilities(context.Background(), &pluginsdk.SourceIssueProviderCapabilitiesRequest{
		RequestId: "req-1", Context: providerContext("ws-b", "task-1"), SourceId: "42",
	})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "ws-b has no Windshift connection, whatever task-1's link says")

	_, err = f.plugin.GetSourceIssueProviderCapabilities(context.Background(), &pluginsdk.SourceIssueProviderCapabilitiesRequest{RequestId: "req-1", SourceId: "42"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func (f *actionFixture) postsTo(path string) []recordedRequest {
	var out []recordedRequest
	for _, c := range *f.calls {
		if c.Method == http.MethodPost && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

const (
	commentsPath   = "/rest/api/v2/items/42/comments"
	transitionPath = "/rest/api/v2/items/42/transition"
	worklogsPath   = "/rest/api/v2/time/worklogs"
)

func TestProviderCommentsOncePerOperation(t *testing.T) {
	f := newProviderFixture(t)
	req := &pluginsdk.SourceIssueProviderWritebackRequest{
		OperationId: "op-1", Operation: "comment", ExpectedRevision: f.revision(t), Body: "Reviewed by the coordinator.",
	}
	resp, err := f.writeback(t, req)
	require.NoError(t, err)
	assert.Equal(t, "comment:501", resp.GetReceiptId())
	posts := f.postsTo(commentsPath)
	require.Len(t, posts, 1)
	assert.Equal(t, "Reviewed by the coordinator.", posts[0].Body["content"])
	assert.Equal(t, false, posts[0].Body["is_private"])

	again, err := f.writeback(t, req)
	require.NoError(t, err)
	assert.Equal(t, "comment:501", again.GetReceiptId(), "a repeated operation returns its receipt")
	assert.Len(t, f.postsTo(commentsPath), 1, "and is not sent again")
}

func TestProviderTransitionsToAnAllowedStatus(t *testing.T) {
	f := newProviderFixture(t, map[string]func(http.ResponseWriter){
		"POST /rest/api/v2/items/42/transition": reply(200, `{"data":{"no_op":false}}`),
	})
	resp, err := f.writeback(t, &pluginsdk.SourceIssueProviderWritebackRequest{
		OperationId: "op-2", Operation: "transition", ExpectedRevision: f.revision(t), TargetId: "9",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, resp.GetReceiptId())
	assert.True(t, strings.HasPrefix(resp.GetReceiptId(), "transition:42:9:"), resp.GetReceiptId())
	posts := f.postsTo(transitionPath)
	require.Len(t, posts, 1)
	assert.Equal(t, float64(9), posts[0].Body["to_status_id"])
}

func TestProviderBooksWorklogsInTheWorkspaceTimezone(t *testing.T) {
	f := newProviderFixture(t)
	resp, err := f.writeback(t, &pluginsdk.SourceIssueProviderWritebackRequest{
		OperationId: "op-3", Operation: "worklog", ExpectedRevision: f.revision(t),
		StartedAt: "2026-11-29T08:00:00Z", DurationSeconds: 1800, Comment: "Pairing session",
	})
	require.NoError(t, err)
	assert.Equal(t, "worklog:77", resp.GetReceiptId())
	posts := f.postsTo(worklogsPath)
	require.Len(t, posts, 1)
	body := posts[0].Body
	assert.Equal(t, float64(4), body["project_id"])
	assert.Equal(t, float64(42), body["item_id"])
	assert.Equal(t, "2026-11-29", body["date"])
	assert.Equal(t, "09:00", body["start_time"], "Europe/Zurich")
	assert.Equal(t, "09:30", body["end_time"])
	assert.Equal(t, float64(30), body["duration_minutes"])
	assert.Equal(t, "Europe/Zurich", body["timezone"])
	assert.Equal(t, "Pairing session", body["description"])
}

func TestProviderWorklogsSplitAtMidnightAndDefaultToTheTaskTitle(t *testing.T) {
	f := newProviderFixture(t)
	resp, err := f.writeback(t, &pluginsdk.SourceIssueProviderWritebackRequest{
		OperationId: "op-4", Operation: "worklog", ExpectedRevision: f.revision(t),
		StartedAt: "2026-11-29T22:30:00Z", DurationSeconds: 3600,
	})
	require.NoError(t, err)
	assert.Equal(t, "worklog:77,77", resp.GetReceiptId())
	posts := f.postsTo(worklogsPath)
	require.Len(t, posts, 2)
	assert.Equal(t, "2026-11-29", posts[0].Body["date"])
	assert.Equal(t, "23:29", posts[0].Body["start_time"], "Windshift end times stop at 23:59, so the day's entry starts a minute early")
	assert.Equal(t, float64(30), posts[0].Body["duration_minutes"])
	assert.Equal(t, "2026-11-30", posts[1].Body["date"])
	assert.Equal(t, "00:00", posts[1].Body["start_time"])
	assert.Equal(t, float64(30), posts[1].Body["duration_minutes"])
	assert.Equal(t, "Kandev: fix login", posts[0].Body["description"])
}

func TestProviderBooksAtLeastAMinute(t *testing.T) {
	f := newProviderFixture(t)
	_, err := f.writeback(t, &pluginsdk.SourceIssueProviderWritebackRequest{
		OperationId: "op-5", Operation: "worklog", ExpectedRevision: f.revision(t),
		StartedAt: "2026-11-29T08:00:00Z", DurationSeconds: 10,
	})
	require.NoError(t, err)
	posts := f.postsTo(worklogsPath)
	require.Len(t, posts, 1)
	assert.Equal(t, float64(1), posts[0].Body["duration_minutes"])
}

// TestProviderRejectsWritesBeforeSending covers failures that must never be
// reported as uncertain: nothing reached Windshift.
func TestProviderRejectsWritesBeforeSending(t *testing.T) {
	cases := []struct {
		name   string
		req    *pluginsdk.SourceIssueProviderWritebackRequest
		routes map[string]func(http.ResponseWriter)
		setup  func(t *testing.T, f *actionFixture)
		code   codes.Code
	}{
		{name: "empty comment", code: codes.InvalidArgument,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "comment", Body: "  "}},
		{name: "current status", code: codes.InvalidArgument,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "transition", TargetId: "1"}},
		{name: "status with required fields", code: codes.InvalidArgument,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "transition", TargetId: "5"}},
		{name: "unknown status", code: codes.InvalidArgument,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "transition", TargetId: "done"}},
		{name: "worklog without duration", code: codes.InvalidArgument,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "worklog", StartedAt: "2026-11-29T08:00:00Z"}},
		{name: "worklog with a bad start", code: codes.InvalidArgument,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "worklog", StartedAt: "yesterday", DurationSeconds: 60}},
		{name: "unknown operation", code: codes.Unimplemented,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "delete"}},
		{name: "worklog without a time project", code: codes.Unimplemented,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "worklog", StartedAt: "2026-11-29T08:00:00Z", DurationSeconds: 60},
			routes: map[string]func(http.ResponseWriter){
				"GET /rest/api/v2/items/42": reply(200, `{"data":{"id":42,"key":"WEB-12","workspace_id":7,"updated_at":"2026-11-29T10:00:00Z"}}`),
			},
			setup: func(t *testing.T, f *actionFixture) {
				link, _, err := f.plugin.store().Link(context.Background(), "task-1")
				require.NoError(t, err)
				link.TimeProjectID = 0
				require.NoError(t, f.plugin.store().SaveLink(context.Background(), "task-1", link))
			}},
		{name: "stale revision", code: codes.FailedPrecondition,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "comment", Body: "hi", ExpectedRevision: "old"}},
		{name: "re-read fails", code: codes.FailedPrecondition,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "comment", Body: "hi"},
			routes: map[string]func(http.ResponseWriter){
				"GET /rest/api/v2/items/42": reply(503, `{"error":{"code":"unavailable","message":"down"}}`),
			}},
		{name: "task unlinked", code: codes.FailedPrecondition,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "comment", Body: "hi"},
			setup: func(t *testing.T, f *actionFixture) {
				require.NoError(t, f.plugin.store().DeleteLink(context.Background(), "task-1"))
			}},
		{name: "disabled workspace", code: codes.PermissionDenied,
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "comment", Body: "hi"},
			setup: func(t *testing.T, f *actionFixture) {
				require.NoError(t, f.plugin.store().SetEnabled(context.Background(), "ws-a", false))
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var overrides []map[string]func(http.ResponseWriter)
			if tc.routes != nil {
				overrides = append(overrides, tc.routes)
			}
			f := newProviderFixture(t, overrides...)
			if tc.setup != nil {
				tc.setup(t, f)
			}
			// Use the current revision where one can be read, so each
			// case fails for its own reason rather than as stale.
			if tc.req.ExpectedRevision == "" {
				tc.req.ExpectedRevision = "rev"
				if caps, err := f.capabilities(t, "42"); err == nil {
					tc.req.ExpectedRevision = caps.GetRevision()
				}
			}
			tc.req.OperationId = "op-x"
			_, err := f.writeback(t, tc.req)
			require.Error(t, err)
			assert.Equal(t, tc.code, status.Code(err), err.Error())
			for _, c := range *f.calls {
				assert.NotEqual(t, http.MethodPost, c.Method, "nothing is sent: %s", c.Path)
			}
		})
	}
}

func TestProviderWriteFailuresAfterSending(t *testing.T) {
	cases := []struct {
		name  string
		route string
		reply func(http.ResponseWriter)
		req   *pluginsdk.SourceIssueProviderWritebackRequest
		code  codes.Code
	}{
		{name: "comment rejected", route: "POST " + commentsPath, reply: reply(422, `{"error":{"code":"invalid","message":"too long"}}`),
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "comment", Body: "hi"}, code: codes.InvalidArgument},
		{name: "comment outcome unknown", route: "POST " + commentsPath, reply: reply(503, `{"error":{"code":"unavailable","message":"down"}}`),
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "comment", Body: "hi"}, code: codes.Unknown},
		{name: "transition conflict", route: "POST " + transitionPath, reply: reply(409, `{"error":{"code":"conflict","message":"moved"}}`),
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "transition", TargetId: "9"}, code: codes.FailedPrecondition},
		{name: "worklog rate limited", route: "POST " + worklogsPath, reply: reply(429, `{"error":{"code":"rate_limited","message":"slow"}}`),
			req: &pluginsdk.SourceIssueProviderWritebackRequest{Operation: "worklog", StartedAt: "2026-11-29T08:00:00Z", DurationSeconds: 60}, code: codes.ResourceExhausted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newProviderFixture(t, map[string]func(http.ResponseWriter){tc.route: tc.reply})
			tc.req.ExpectedRevision = f.revision(t)
			tc.req.OperationId = "op-y"
			_, err := f.writeback(t, tc.req)
			require.Error(t, err)
			assert.Equal(t, tc.code, status.Code(err), err.Error())
		})
	}
}

func TestProviderPartialMultiDayWorklogIsUncertain(t *testing.T) {
	posts := 0
	f := newProviderFixture(t, map[string]func(http.ResponseWriter){
		"POST " + worklogsPath: func(w http.ResponseWriter) {
			posts++
			if posts > 1 {
				reply(400, `{"error":{"code":"invalid","message":"no"}}`)(w)
				return
			}
			reply(201, `{"data":{"id":77}}`)(w)
		},
	})
	_, err := f.writeback(t, &pluginsdk.SourceIssueProviderWritebackRequest{
		OperationId: "op-z", Operation: "worklog", ExpectedRevision: f.revision(t),
		StartedAt: "2026-11-29T22:30:00Z", DurationSeconds: 3600,
	})
	require.Error(t, err)
	assert.Equal(t, codes.Unknown, status.Code(err), "one worklog exists already, so a definite rejection would mislead")
}
