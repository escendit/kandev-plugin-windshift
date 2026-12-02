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
