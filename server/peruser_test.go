package main

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/status"
)

func (f *actionFixture) invokeAs(t *testing.T, actor, key, workspaceID, taskID string, body any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	resp, err := f.plugin.HandleAction(context.Background(), &pluginsdk.PluginActionRequest{
		ActionKey: key,
		Context:   pluginsdk.VerifiedActionContext{ActorID: actor, WorkspaceID: workspaceID, TaskID: taskID},
		Body:      raw,
	})
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(resp.Body, &out))
	status := resp.Status
	if status == 0 {
		status = 200
	}
	return status, out
}

// switchMode turns a configured workspace into the given auth mode, keeping
// its token as the service token unless dropToken is set.
func (f *actionFixture) switchMode(t *testing.T, workspaceID string, mode AuthMode, dropToken bool) {
	t.Helper()
	store := f.plugin.store()
	settings, found, err := store.LoadSettings(context.Background(), workspaceID)
	require.NoError(t, err)
	require.True(t, found)
	settings.AuthMode = mode
	require.NoError(t, store.SaveSettings(context.Background(), workspaceID, settings))
	if dropToken {
		require.NoError(t, store.Host.DeleteSecret(context.Background(), tokenSecretKey(workspaceID)))
	}
}

func (f *actionFixture) connect(t *testing.T, workspaceID, actor, token string) {
	t.Helper()
	require.NoError(t, f.plugin.store().SaveUserCredential(context.Background(), workspaceID, actor, UserCredential{
		Kind: credentialToken, BaseURL: "https://windshift.example.com", Token: token,
	}))
}

func TestPerUserBrowsingUsesTheCallersOwnToken(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	f.switchMode(t, "ws-a", AuthUserToken, false)

	status, out := f.invokeAs(t, "user-2", "items.list", "ws-a", "", nil)
	assert.Equal(t, 409, status, "no fallback to the service token for browsing")
	assert.Contains(t, out["error"], "Your Windshift connection")

	f.connect(t, "ws-a", "user-2", "crw_grace")
	status, out = f.invokeAs(t, "user-2", "items.list", "ws-a", "", map[string]any{"me_user_id": 42, "view": map[string]any{"assignee": "me"}})
	require.Equal(t, 200, status, out)
	assert.Equal(t, "crw_grace", *f.token)
	query, _ := url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, "assignee = currentUser() AND statusCompleted = false", query.Get("ql"), "with their own token Me is the user; a Me choice is ignored")
}

func TestPerUserFacetsAreCachedPerUser(t *testing.T) {
	f := newActionFixture(t, facetRoutes())
	f.configure(t, "ws-a")
	f.switchMode(t, "ws-a", AuthUserToken, false)
	f.connect(t, "ws-a", "user-1", "crw_ada")
	f.connect(t, "ws-a", "user-2", "crw_grace")

	status, out := f.invokeAs(t, "user-1", "items.facets", "ws-a", "", map[string]any{"scope": "configured"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, "user_token", out["auth_mode"])
	before := f.gets("/rest/api/v2/workspaces")
	status, out = f.invokeAs(t, "user-2", "items.facets", "ws-a", "", map[string]any{"scope": "configured"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, before+1, f.gets("/rest/api/v2/workspaces"), "another user's lookups are not reused")
	assert.Equal(t, "crw_grace", *f.token)
}

func TestLinkingRecordsWhoLinked(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	status, out := f.invokeAs(t, "user-7", "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	link, found, err := f.plugin.store().Link(context.Background(), "task-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "user-7", link.LinkedBy)
}

func TestPerUserManualCloseActsAsTheCaller(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	status, out := f.invokeAs(t, "user-1", "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	f.switchMode(t, "ws-a", AuthUserToken, true)

	status, out = f.invokeAs(t, "user-2", "task.close", "ws-a", "task-1", map[string]any{"status_id": 9})
	assert.Equal(t, 409, status, out)

	f.connect(t, "ws-a", "user-2", "crw_grace")
	status, out = f.invokeAs(t, "user-2", "task.close", "ws-a", "task-1", map[string]any{"status_id": 9})
	require.Equal(t, 200, status, out)
	assert.Equal(t, "crw_grace", *f.token)
}

func (f *actionFixture) gets(path string) int {
	n := 0
	for _, c := range *f.calls {
		if c.Method == "GET" && c.Path == path {
			n++
		}
	}
	return n
}

func TestPerUserCompletionActsAsTheOwnerOrRecordsWhyItSkipped(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	status, out := f.invokeAs(t, "user-1", "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	f.switchMode(t, "ws-a", AuthUserToken, true)
	ctx := context.Background()

	require.NoError(t, f.plugin.completion().HandleEvent(ctx, completedEvent("evt-1")), "a skip is not retried")
	assert.Equal(t, 0, f.posts("/rest/api/v2/items/42/transition"), "nothing is written as anyone else")
	status, out = f.invokeAs(t, "user-1", "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Contains(t, out["skipped"], "has not connected Windshift")

	f.connect(t, "ws-a", "user-1", "crw_ada")
	require.NoError(t, f.plugin.completion().HandleEvent(ctx, completedEvent("evt-2")))
	assert.Equal(t, 1, f.posts("/rest/api/v2/items/42/transition"))
	assert.Equal(t, "crw_ada", *f.token, "acts as the user who linked the task")
	status, out = f.invokeAs(t, "user-1", "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Nil(t, out["skipped"], "a later success clears the note")
}

func TestPerUserManualBookClearsTheSkipNote(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	status, out := f.invokeAs(t, "user-1", "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	f.switchMode(t, "ws-a", AuthUserToken, true)
	require.NoError(t, f.plugin.completion().HandleEvent(context.Background(), completedEvent("evt-1")))

	f.connect(t, "ws-a", "user-2", "crw_grace")
	status, out = f.invokeAs(t, "user-2", "task.book", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	status, out = f.invokeAs(t, "user-2", "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Nil(t, out["skipped"])
}

func TestPerUserProviderActsAsTheTaskCreatorOrRefuses(t *testing.T) {
	f := newProviderFixture(t)
	f.switchMode(t, "ws-a", AuthUserToken, true)
	f.host.tasks["task-1"].CreatedBy = "user-3"

	_, err := f.capabilities(t, "42")
	require.Error(t, err)
	assert.Equal(t, "PermissionDenied", status.Code(err).String(), "nobody to act as")

	f.connect(t, "ws-a", "user-3", "crw_creator")
	resp, err := f.capabilities(t, "42")
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "crw_creator", *f.token)
}
