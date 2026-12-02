package main

import (
	"context"
	"net/http"
	"os"
	"regexp"
	"testing"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// newLinkFixture is a configured, enabled workspace ws-a with an unlinked
// task-1 on a Kandev host that serves source-issue links with both grants.
func newLinkFixture(t *testing.T, overrides ...map[string]func(http.ResponseWriter)) *actionFixture {
	t.Helper()
	f := newActionFixture(t, overrides...)
	f.configure(t, "ws-a")
	require.NoError(t, f.plugin.store().SetEnabled(context.Background(), "ws-a", true))
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login", ResourceVersion: "tv1"}
	f.host.links = linkSupport{enabled: true, writeGranted: true, readGranted: true}
	return f
}

func hostLinkOf(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	link, ok := out["link"].(map[string]any)
	require.True(t, ok, "the response has a link: %v", out)
	hostLink, ok := link["host_link"].(map[string]any)
	require.True(t, ok, "the link has a host_link: %v", link)
	return hostLink
}

func TestTaskLinkAlsoLinksTheTaskInKandev(t *testing.T) {
	f := newLinkFixture(t)
	status, out := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)

	hostLink := hostLinkOf(t, out)
	assert.Equal(t, "linked", hostLink["status"])
	assert.Equal(t, float64(42), hostLink["item_id"])

	require.Len(t, f.host.links.commands, 1)
	cmd := f.host.links.commands[0]
	assert.Equal(t, pluginsdk.SourceIssueLinkCommand{
		RequestID: cmd.RequestID, WorkspaceID: "ws-a", TaskID: "task-1", IdempotencyKey: "windshift-link-task-1-42",
		ExpectedTaskResourceVersion: "tv1", Provider: "windshift", SourceID: "42",
		SourceURL:        "https://windshift.example.com/workspaces/7/items/42",
		ApprovalRevision: 3, ManifestDigest: "digest-1",
	}, cmd)
	assert.NotEmpty(t, cmd.RequestID)

	status, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, "linked", hostLinkOf(t, out)["status"])
	assert.Len(t, f.host.links.commands, 1, "a linked task is not linked again")
}

func TestTaskGetLinksTasksLinkedBeforeTheUpgrade(t *testing.T) {
	f := newLinkFixture(t)
	require.NoError(t, f.plugin.store().SaveLink(context.Background(), "task-1", TaskLink{
		WorkspaceID: "ws-a", BaseURL: "https://windshift.example.com", WindshiftWorkspaceID: 7,
		ItemID: 42, ItemKey: "WEB-12", ItemURL: "https://windshift.example.com/workspaces/7/items/42",
	}))
	status, out := f.invoke(t, "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, "linked", hostLinkOf(t, out)["status"])
	require.Len(t, f.host.links.commands, 1)

	link, _, err := f.plugin.store().Link(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, hostLinkLinked, link.HostLink.Status, "the outcome is saved")
}

func TestStaleLinksAreNeverLinkedInKandev(t *testing.T) {
	f := newLinkFixture(t)
	// Saved against a Windshift instance the workspace no longer uses.
	require.NoError(t, f.plugin.store().SaveLink(context.Background(), "task-1", TaskLink{
		WorkspaceID: "ws-a", BaseURL: "https://old-windshift.example.com", WindshiftWorkspaceID: 7,
		ItemID: 42, ItemKey: "WEB-12",
	}))
	status, out := f.invoke(t, "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Nil(t, out["link"])
	assert.Empty(t, f.host.links.commands, "Kandev keeps a first link for good, so a stale one is never sent")
}

func TestHostLinkOutcomes(t *testing.T) {
	cases := []struct {
		name    string
		links   linkSupport
		status  string
		reason  string
		retried bool // task.get tries again
	}{
		{name: "older Kandev", links: linkSupport{}, status: hostLinkUnavailable, reason: "Kandev 0.106.0", retried: true},
		{name: "write grant missing", links: linkSupport{enabled: true, readGranted: true}, status: hostLinkNeedsPermission,
			reason: sourceIssuesWriteGrant, retried: true},
		{name: "host denies", links: linkSupport{enabled: true, writeGranted: true, readGranted: true, result: pluginsdk.CommandDenied},
			status: hostLinkNeedsPermission, reason: sourceIssuesWriteGrant, retried: true},
		{name: "already linked elsewhere", links: linkSupport{enabled: true, writeGranted: true, readGranted: true, result: pluginsdk.CommandConflict},
			status: hostLinkConflict, reason: "already has a source issue"},
		{name: "transient failure", links: linkSupport{enabled: true, writeGranted: true, readGranted: true, err: status.Error(codes.Unavailable, "down")},
			status: hostLinkError, reason: "down", retried: true},
		{name: "read grant missing", links: linkSupport{enabled: true, writeGranted: true}, status: hostLinkLinked, reason: sourceIssuesReadGrant},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLinkFixture(t)
			f.host.links = tc.links
			status, out := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
			require.Equal(t, 200, status, "the plugin's own link never depends on Kandev's: %v", out)
			hostLink := hostLinkOf(t, out)
			assert.Equal(t, tc.status, hostLink["status"])
			assert.Contains(t, hostLink["reason"], tc.reason)

			before := len(f.host.links.commands)
			_, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
			hostLinkOf(t, out)
			if tc.retried {
				if tc.links.enabled && tc.links.writeGranted {
					assert.Greater(t, len(f.host.links.commands), before, "task.get tries again")
				}
			} else {
				assert.Equal(t, before, len(f.host.links.commands), "task.get does not try again")
			}
		})
	}
}

func TestRelinkingToAnotherItemIsAConflictInKandev(t *testing.T) {
	f := newLinkFixture(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/43": reply(200, `{"data":{"id":43,"key":"WEB-13","title":"Fix logout","workspace_id":7}}`),
	})
	_, out := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	assert.Equal(t, "linked", hostLinkOf(t, out)["status"])

	_, out = f.invoke(t, "task.unlink", "ws-a", "task-1", nil)
	assert.Nil(t, out["link"])

	status, out := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 43})
	require.Equal(t, 200, status, out)
	hostLink := hostLinkOf(t, out)
	assert.Equal(t, hostLinkConflict, hostLink["status"])
	assert.Equal(t, float64(43), hostLink["item_id"])
	assert.Equal(t, "WEB-13", out["link"].(map[string]any)["item_key"], "the plugin link still moves")

	status, out = f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	assert.Equal(t, hostLinkLinked, hostLinkOf(t, out)["status"], "linking the first item again works in Kandev too")
}

func TestCompletionLinksTheTaskInKandev(t *testing.T) {
	f := newLinkFixture(t)
	require.NoError(t, f.plugin.store().SaveLink(context.Background(), "task-1", TaskLink{
		WorkspaceID: "ws-a", BaseURL: "https://windshift.example.com", WindshiftWorkspaceID: 7,
		ItemID: 42, ItemKey: "WEB-12", ItemURL: "https://windshift.example.com/workspaces/7/items/42",
	}))
	f.host.links.err = status.Error(codes.Unavailable, "down")
	err := f.plugin.OnEvent(context.Background(), &pluginsdk.Event{
		EventID: "e1", EventType: eventTaskStateChanged, WorkspaceID: "ws-a",
		Payload: map[string]any{"task_id": "task-1", "workspace_id": "ws-a", "new_state": "IN_PROGRESS"},
	})
	require.NoError(t, err, "a failed Kandev link never fails the event")
	assert.Empty(t, f.host.links.commands, "only completion links")

	f.host.links.err = nil
	require.NoError(t, f.plugin.OnEvent(context.Background(), &pluginsdk.Event{
		EventID: "e2", EventType: eventTaskStateChanged, WorkspaceID: "ws-a",
		Payload: map[string]any{"task_id": "task-1", "workspace_id": "ws-a", "new_state": taskStateCompleted},
	}))
	link, _, err := f.plugin.store().Link(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, hostLinkLinked, link.HostLink.Status)
}

func TestManifestDeclaresTheSourceIssueProvider(t *testing.T) {
	raw, err := os.ReadFile("../manifest.yaml")
	require.NoError(t, err)
	manifest := string(raw)
	assert.Regexp(t, regexp.MustCompile(`(?m)^source_issue_providers: \["`+windshiftProviderID+`"\]$`), manifest)
	assert.Regexp(t, regexp.MustCompile(`(?m)^\s+api_read: \[[^\]]*"source_issues"[^\]]*\]$`), manifest)
	assert.Regexp(t, regexp.MustCompile(`(?m)^min_kandev_version: "0\.10[6-9]\.\d+"$`), manifest, "providers need Kandev 0.106.0")
}

func TestSettingsReportWhetherKandevCanUseLinkedItems(t *testing.T) {
	cases := []struct {
		name      string
		links     linkSupport
		available bool
		reason    string
	}{
		{name: "older Kandev", reason: "Kandev 0.106.0"},
		{name: "no grants", links: linkSupport{enabled: true}, reason: sourceIssuesWriteGrant},
		{name: "read grant missing", links: linkSupport{enabled: true, writeGranted: true}, reason: sourceIssuesReadGrant},
		{name: "both grants", links: linkSupport{enabled: true, writeGranted: true, readGranted: true}, available: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLinkFixture(t)
			f.host.links = tc.links
			status, out := f.invoke(t, "settings.get", "ws-a", "", nil)
			require.Equal(t, 200, status, out)
			got, ok := out["source_issues"].(map[string]any)
			require.True(t, ok, "settings.get reports source_issues: %v", out)
			assert.Equal(t, tc.available, got["available"])
			if tc.reason != "" {
				assert.Contains(t, got["reason"], tc.reason)
			}
		})
	}
}
