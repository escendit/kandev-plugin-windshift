package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func facetRoutes() map[string]func(http.ResponseWriter) {
	return map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/workspaces": reply(200, `{"data":[{"id":7,"key":"WEB","name":"Web","active":true},{"id":8,"key":"OPS","name":"Ops","active":true}]}`),
		"GET /rest/api/v2/workspaces/7/item-types": reply(200, `{"data":[{"id":1,"name":"Story","icon":"BookOpen","color":"green","sort_order":2},
			{"id":2,"name":"Bug","icon":"Bug","color":"red","sort_order":1}]}`),
		"GET /rest/api/v2/workspaces/8/item-types": reply(200, `{"data":[{"id":9,"name":"bug","icon":"Bug","color":"#000000","sort_order":1},{"id":10,"name":"Incident","icon":"Flame","sort_order":3}]}`),
		"GET /rest/api/v2/workspaces/7/priorities": reply(200, `{"data":[{"id":3,"name":"Low","icon":"ChevronDown","sort_order":3},{"id":4,"name":"High","icon":"ChevronUp","color":"orange","sort_order":1}]}`),
		"GET /rest/api/v2/workspaces/8/priorities": reply(200, `{"data":[{"id":5,"name":"Urgent","icon":"ChevronsUp","sort_order":0}]}`),
		"GET /rest/api/v2/workspaces/7/statuses": reply(200, `{"data":[{"id":1,"name":"Open","category":{"color":"blue"}},{"id":9,"name":"Done","category":{"color":"green","is_completed":true}},
			{"id":10,"name":"Review","category":{"color":"yellow"}}]}`),
		"GET /rest/api/v2/workspaces/8/statuses":         reply(200, `{"data":[{"id":11,"name":"open"},{"id":12,"name":"Triage"}]}`),
		"GET /rest/api/v2/workspaces/7/assignable-users": reply(200, `{"data":[{"id":5,"username":"ada","full_name":"Ada","avatar_url":"/a/5.png"}]}`),
		"GET /rest/api/v2/users/me":                      reply(200, `{"data":{"id":5,"username":"ada","full_name":"Ada"}}`),
	}
}

func names(t *testing.T, list any) []string {
	t.Helper()
	var out []string
	for _, entry := range list.([]any) {
		out = append(out, entry.(map[string]any)["name"].(string))
	}
	return out
}

func TestItemsFacetsForTheConfiguredWorkspace(t *testing.T) {
	f := newActionFixture(t, facetRoutes())
	f.configure(t, "ws-a")

	status, out := f.invoke(t, "items.facets", "ws-a", "", map[string]any{"scope": "configured"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, float64(7), out["configured_workspace_id"])
	assert.Equal(t, []any{
		map[string]any{"id": float64(7), "key": "WEB", "name": "Web"},
		map[string]any{"id": float64(8), "key": "OPS", "name": "Ops"},
	}, out["workspaces"])
	assert.Equal(t, []string{"Bug", "Story"}, names(t, out["types"]), "in Windshift's sort order")
	assert.Equal(t, map[string]any{"name": "Bug", "icon": "Bug", "color": "#ef4444"}, out["types"].([]any)[0])
	assert.Equal(t, []string{"High", "Low"}, names(t, out["priorities"]))
	assert.Equal(t, map[string]any{"name": "Open", "color": "#3b82f6"}, out["statuses"].([]any)[0])
	assert.Equal(t, []string{"Open", "Review", "Done"}, names(t, out["statuses"]), "done statuses come last")
	assert.Equal(t, map[string]any{"name": "Done", "color": "#22c55e", "done": true}, out["statuses"].([]any)[2])
	assert.Equal(t, true, out["users_available"])
	assert.Equal(t, []any{map[string]any{"id": float64(5), "name": "Ada", "avatar_url": "https://windshift.example.com/a/5.png"}}, out["users"])
	assert.Equal(t, map[string]any{"id": float64(5), "name": "Ada"}, out["me"])
	assert.Equal(t, "https://windshift.example.com", out["base_url"], "lets the UI drop a Me choice made for another Windshift")
}

func TestItemsFacetsAcrossAllWorkspacesMergesByName(t *testing.T) {
	f := newActionFixture(t, facetRoutes())
	f.configure(t, "ws-a")

	status, out := f.invoke(t, "items.facets", "ws-a", "", map[string]any{"scope": "all"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, []string{"Bug", "Story", "Incident"}, names(t, out["types"]), "bug and Bug are one entry")
	assert.Equal(t, []string{"Urgent", "High", "Low"}, names(t, out["priorities"]))
	assert.Equal(t, []string{"Open", "Review", "Triage", "Done"}, names(t, out["statuses"]), "merged by name, done statuses last")
}

func TestItemsFacetsSkipAFailingWorkspaceOnlyForAllWorkspaces(t *testing.T) {
	routes := facetRoutes()
	routes["GET /rest/api/v2/workspaces/8/item-types"] = reply(500, `{"error":{"code":"internal","message":"boom"}}`)
	f := newActionFixture(t, routes)
	f.configure(t, "ws-a")

	status, out := f.invoke(t, "items.facets", "ws-a", "", map[string]any{"scope": "all"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, []string{"Bug", "Story"}, names(t, out["types"]), "workspace 8 is skipped")
	assert.Equal(t, []string{"High", "Low"}, names(t, out["priorities"]), "nothing of workspace 8 leaks in")

	status, out = f.invoke(t, "items.facets", "ws-a", "", map[string]any{"scope": "8"})
	assert.NotEqual(t, 200, status, "one chosen workspace that fails is an error: %v", out)
}

func TestItemsFacetsWithoutUsersScope(t *testing.T) {
	routes := facetRoutes()
	routes["GET /rest/api/v2/workspaces/7/assignable-users"] = reply(403, `{"error":{"code":"forbidden","message":"missing scope users:read"}}`)
	routes["GET /rest/api/v2/users/me"] = reply(403, `{"error":{"code":"forbidden","message":"missing scope users:read"}}`)
	f := newActionFixture(t, routes)
	f.configure(t, "ws-a")

	status, out := f.invoke(t, "items.facets", "ws-a", "", map[string]any{})
	require.Equal(t, 200, status, out)
	assert.Equal(t, false, out["users_available"])
	assert.Equal(t, []any{}, out["users"])
	assert.Nil(t, out["me"])
	assert.NotEmpty(t, out["types"], "the other facets still load")
}

func TestItemsFacetsAreCachedUntilSettingsChange(t *testing.T) {
	f := newActionFixture(t, facetRoutes())
	f.configure(t, "ws-a")
	count := func() int {
		n := 0
		for _, c := range *f.calls {
			if c.Path == "/rest/api/v2/workspaces/7/item-types" {
				n++
			}
		}
		return n
	}

	status, _ := f.invoke(t, "items.facets", "ws-a", "", nil)
	require.Equal(t, 200, status)
	status, _ = f.invoke(t, "items.facets", "ws-a", "", nil)
	require.Equal(t, 200, status)
	assert.Equal(t, 1, count(), "a second read within the TTL is cached")

	f.configure(t, "ws-a")
	status, _ = f.invoke(t, "items.facets", "ws-a", "", nil)
	require.Equal(t, 200, status)
	assert.Equal(t, 2, count(), "saving settings drops the cache")

	f.plugin.now = func() time.Time { return time.Date(2026, 11, 29, 12, 10, 0, 0, time.UTC) }
	status, _ = f.invoke(t, "items.facets", "ws-a", "", nil)
	require.Equal(t, 200, status)
	assert.Equal(t, 3, count(), "entries expire")
}

func TestItemsFacetsRejectsAnUnknownScope(t *testing.T) {
	f := newActionFixture(t, facetRoutes())
	f.configure(t, "ws-a")
	status, _ := f.invoke(t, "items.facets", "ws-a", "", map[string]any{"scope": "nope"})
	assert.Equal(t, 400, status)
}

func TestItemsFacetsIsGated(t *testing.T) {
	f := newActionFixture(t, facetRoutes())
	f.configure(t, "ws-a")
	status, _ := f.invoke(t, "settings.enable", "ws-a", "", map[string]any{"enabled": false})
	require.Equal(t, 200, status)
	status, out := f.invoke(t, "items.facets", "ws-a", "", nil)
	assert.Equal(t, 409, status)
	assert.Contains(t, out["error"], "not enabled")
}
