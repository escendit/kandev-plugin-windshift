package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The TestLive tests run the Windshift client against a live instance. They
// are skipped unless WINDSHIFT_E2E_URL and WINDSHIFT_E2E_TOKEN are set; see
// docs/e2e.md. They only read, except with WINDSHIFT_E2E_WRITE=1, which
// posts one comment and three short worklogs on WINDSHIFT_E2E_ITEM_ID. They
// never change an item's status.

type liveEnv struct {
	client          *WindshiftClient
	workspaceID     int
	itemID          int
	inheritedItemID int
	write           bool
}

func newLiveEnv(t *testing.T) liveEnv {
	t.Helper()
	baseURL, token := os.Getenv("WINDSHIFT_E2E_URL"), os.Getenv("WINDSHIFT_E2E_TOKEN")
	if baseURL == "" || token == "" {
		t.Skip("set WINDSHIFT_E2E_URL and WINDSHIFT_E2E_TOKEN to run against a live Windshift")
	}
	return liveEnv{
		client:          NewWindshiftClient(baseURL, token, nil),
		workspaceID:     liveInt(t, "WINDSHIFT_E2E_WORKSPACE_ID"),
		itemID:          liveInt(t, "WINDSHIFT_E2E_ITEM_ID"),
		inheritedItemID: liveInt(t, "WINDSHIFT_E2E_INHERITED_ITEM_ID"),
		write:           os.Getenv("WINDSHIFT_E2E_WRITE") == "1",
	}
}

func liveInt(t *testing.T, name string) int {
	t.Helper()
	raw := os.Getenv(name)
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	require.NoError(t, err, "%s must be a number", name)
	return n
}

func (e liveEnv) need(t *testing.T, value int, name string) {
	t.Helper()
	if value == 0 {
		t.Skipf("set %s to run this check", name)
	}
}

func TestLiveWorkspaceLookups(t *testing.T) {
	env := newLiveEnv(t)
	ctx := context.Background()

	workspaces, err := env.client.ListWorkspaces(ctx)
	require.NoError(t, err, "the token needs workspaces:read")
	require.NotEmpty(t, workspaces)

	env.need(t, env.workspaceID, "WINDSHIFT_E2E_WORKSPACE_ID")
	_, err = env.client.ListTimeProjects(ctx, env.workspaceID)
	require.NoError(t, err, "the token needs time:read")
	statuses, err := env.client.ListStatuses(ctx, env.workspaceID)
	require.NoError(t, err)
	assert.NotEmpty(t, statuses)
	page, err := env.client.ListItems(ctx, ItemQuery{WorkspaceID: env.workspaceID, Page: 1, PageSize: 5})
	require.NoError(t, err, "the token needs items:read")
	for _, it := range page.Items {
		assert.Equal(t, env.workspaceID, it.WorkspaceID)
	}
}

func TestLiveItemAndTransitions(t *testing.T) {
	env := newLiveEnv(t)
	env.need(t, env.itemID, "WINDSHIFT_E2E_ITEM_ID")
	ctx := context.Background()

	item, err := env.client.GetItem(ctx, env.itemID)
	require.NoError(t, err)
	assert.Equal(t, env.itemID, item.ID)
	transitions, err := env.client.AvailableTransitions(ctx, env.itemID)
	require.NoError(t, err)
	assert.NotEmpty(t, transitions.Current)
}

// TestLiveSCMLinks checks the shape of an item's Development section.
// Windshift 0.9.6 and older have no such route and answer 404.
func TestLiveSCMLinks(t *testing.T) {
	env := newLiveEnv(t)
	env.need(t, env.itemID, "WINDSHIFT_E2E_ITEM_ID")

	links, err := env.client.ListSCMLinks(context.Background(), env.itemID)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		t.Skip("this Windshift has no scm-links route (0.9.6 or older)")
	}
	require.NoError(t, err)
	for _, l := range links {
		assert.Equal(t, env.itemID, l.ItemID)
		assert.Contains(t, []string{"branch", "pull_request", "commit"}, l.LinkType)
		assert.NotEmpty(t, l.ExternalID)
	}
	t.Logf("item %d has %d SCM links", env.itemID, len(links))
}

func TestLiveInheritedTimeProject(t *testing.T) {
	env := newLiveEnv(t)
	env.need(t, env.inheritedItemID, "WINDSHIFT_E2E_INHERITED_ITEM_ID")

	item, err := env.client.GetItem(context.Background(), env.inheritedItemID)
	require.NoError(t, err)
	assert.Positive(t, item.TimeProjectID, "an item that inherits its time project resolves to it")
}

// TestLiveWrites posts a comment and worklogs, including two that overlap,
// to check that Windshift accepts the overlapping per-session worklogs the
// plugin books on days with more than 24h of parallel time.
func TestLiveWrites(t *testing.T) {
	env := newLiveEnv(t)
	if !env.write {
		t.Skip("set WINDSHIFT_E2E_WRITE=1 to post a comment and worklogs")
	}
	env.need(t, env.itemID, "WINDSHIFT_E2E_ITEM_ID")
	ctx := context.Background()

	item, err := env.client.GetItem(ctx, env.itemID)
	require.NoError(t, err)
	require.Positive(t, item.TimeProjectID, "the item needs a time project (own or inherited)")

	stamp := time.Now().UTC().Format(time.RFC3339)
	_, err = env.client.Comment(ctx, env.itemID, "kandev-plugin-windshift e2e check "+stamp)
	require.NoError(t, err, "the token needs items:write")

	date := time.Now().UTC().Format("2006-01-02")
	for _, start := range []string{"00:00", "00:05", "00:05"} {
		entry := WorklogEntry{Date: date, StartTime: start, Minutes: 5}
		id, err := env.client.CreateWorklog(ctx, worklogRequest(entry, item.TimeProjectID, env.itemID, "UTC", "kandev-plugin-windshift e2e "+stamp))
		require.NoError(t, err, "worklog at %s (the last two overlap); the token needs time:write", start)
		assert.Positive(t, id)
	}
}
