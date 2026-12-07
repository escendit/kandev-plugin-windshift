package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordedRequest struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

func fakeWindshift(t *testing.T, routes map[string]func(w http.ResponseWriter)) (*WindshiftClient, *[]recordedRequest) {
	t.Helper()
	var calls []recordedRequest
	var mu sync.Mutex // requests may arrive concurrently
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		rec := recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &rec.Body))
		}
		calls = append(calls, rec)
		handler, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"no route"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		handler(w)
	}))
	t.Cleanup(srv.Close)
	return NewWindshiftClient(srv.URL, "crw_test", srv.Client()), &calls
}

func reply(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestClientListItemsSendsFiltersAndToken(t *testing.T) {
	client, calls := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items": reply(200, `{"data":[{"id":42,"key":"WEB-12","title":"Fix login","status_name":"In Progress",
			"status_color":"blue","priority_name":"High","priority_color":"#F97316",
			"workspace_id":7,"time_project_id":4,"completed_at":null}],"pagination":{"page":2,"page_size":25,"total_items":26,"total_pages":2}}`),
	})
	page, err := client.ListItems(context.Background(), ItemQuery{WorkspaceID: 7, Search: "login", Page: 2, PageSize: 25})
	require.NoError(t, err)

	require.Len(t, *calls, 1)
	call := (*calls)[0]
	assert.Equal(t, "Bearer crw_test", call.Auth)
	assert.Contains(t, call.Query, "workspace_id=7")
	assert.Contains(t, call.Query, "search=login")
	assert.Contains(t, call.Query, "page=2")
	assert.Contains(t, call.Query, "page_size=25")
	assert.Contains(t, call.Query, "sort=-updated_at")

	require.Len(t, page.Items, 1)
	assert.Equal(t, Item{
		ID: 42, Key: "WEB-12", Title: "Fix login", StatusName: "In Progress", WorkspaceID: 7, TimeProjectID: 4,
		StatusColor: "#3b82f6", PriorityName: "High", PriorityColor: "#f97316",
	}, page.Items[0], "colors are normalized to #rrggbb")
	assert.Equal(t, 2, page.TotalPages)
	assert.Equal(t, 26, page.TotalItems)
}

func TestClientTransitionsCommentAndWorklog(t *testing.T) {
	client, calls := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/42/available-transitions": reply(200, `{"data":{"current_status":"In Progress","available_transitions":[
			{"id":2,"name":"In Progress","builtin_key":"in_progress","value":"in_progress","category_color":"blue"},
			{"id":9,"name":"Done","builtin_key":"done","value":"done","category_color":"#22C55E"},
			{"id":11,"name":"Rejected","builtin_key":"","value":"rejected","category_color":"url(x)","screen":{"id":1,"name":"s","field_count":1,"required_field_count":1}}]}}`),
		"POST /rest/api/v2/items/42/transition": reply(200, `{"data":{"no_op":false}}`),
		"POST /rest/api/v2/items/42/comments":   reply(201, `{"data":{"id":5}}`),
		"POST /rest/api/v2/time/worklogs":       reply(201, `{"data":{"id":77}}`),
	})
	ctx := context.Background()

	transitions, err := client.AvailableTransitions(ctx, 42)
	require.NoError(t, err)
	assert.Equal(t, "In Progress", transitions.Current)
	assert.Equal(t, []Transition{
		{StatusID: 2, Name: "In Progress", BuiltinKey: "in_progress", Value: "in_progress", Color: "#3b82f6"},
		{StatusID: 9, Name: "Done", BuiltinKey: "done", Value: "done", Color: "#22c55e"},
		{StatusID: 11, Name: "Rejected", Value: "rejected", RequiresFields: true},
	}, transitions.Options)

	require.NoError(t, client.Transition(ctx, 42, 9))
	commentID, err := client.Comment(ctx, 42, "Shipped")
	require.NoError(t, err)
	assert.Equal(t, 5, commentID)
	id, err := client.CreateWorklog(ctx, WorklogRequest{
		ProjectID: 4, ItemID: 42, Date: "2026-11-29", StartTime: "08:00", EndTime: "09:00",
		DurationMinutes: 60, Timezone: "Europe/Zurich", Description: "Fix login",
	})
	require.NoError(t, err)
	assert.Equal(t, 77, id)

	got := *calls
	assert.Equal(t, map[string]any{"to_status_id": float64(9), "fields": map[string]any{}}, got[1].Body)
	assert.Equal(t, map[string]any{"content": "Shipped", "is_private": false}, got[2].Body)
	assert.Equal(t, map[string]any{
		"project_id": float64(4), "item_id": float64(42), "date": "2026-11-29", "start_time": "08:00",
		"end_time": "09:00", "duration": "", "duration_minutes": float64(60), "timezone": "Europe/Zurich",
		"description": "Fix login",
	}, got[3].Body)
}

func TestClientWorkspacesAndTimeProjects(t *testing.T) {
	client, _ := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/workspaces": reply(200, `{"data":[{"id":7,"key":"WEB","name":"Web","active":true,"is_template":false},
			{"id":8,"key":"TPL","name":"Tpl","active":true,"is_template":true}],"pagination":{"page":1,"page_size":200,"total_items":2,"total_pages":1}}`),
		"GET /rest/api/v2/workspaces/7/time-projects": reply(200, `{"data":[{"id":4,"name":"Acme","status":"Active"},{"id":5,"name":"Old","status":"Archived"}]}`),
	})
	ctx := context.Background()
	workspaces, err := client.ListWorkspaces(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Workspace{{ID: 7, Key: "WEB", Name: "Web"}}, workspaces)

	projects, err := client.ListTimeProjects(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, []TimeProject{{ID: 4, Name: "Acme"}}, projects)
}

func TestClientMapsErrors(t *testing.T) {
	client, _ := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/workspaces":                    reply(401, `{"error":{"code":"unauthenticated","message":"bad token"}}`),
		"POST /rest/api/v2/items/1/transition":           reply(422, `{"error":{"code":"invalid_request","message":"transition not allowed"}}`),
		"GET /rest/api/v2/items/1/available-transitions": reply(500, `oops`),
	})
	ctx := context.Background()

	_, err := client.ListWorkspaces(ctx)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 401, apiErr.Status)
	assert.True(t, apiErr.IsAuth())

	err = client.Transition(ctx, 1, 9)
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "transition not allowed", apiErr.Message)
	assert.False(t, apiErr.IsAuth())

	_, err = client.AvailableTransitions(ctx, 1)
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 500, apiErr.Status)
	assert.NotContains(t, err.Error(), "crw_test", "errors must never leak the token")
}

func TestNewWindshiftClientNormalizesBaseURL(t *testing.T) {
	client := NewWindshiftClient("https://windshift.example.com/", "t", nil)
	assert.Equal(t, "https://windshift.example.com/rest/api/v2/items", client.url("/items"))
	assert.Equal(t, "https://windshift.example.com/workspaces/7/items/42", itemWebURL("https://windshift.example.com/", 7, 42))
}

func TestClientItemUsesInheritedTimeProject(t *testing.T) {
	client, _ := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/42": reply(200, `{"data":{"id":42,"workspace_id":7,"key":"WEB-12","title":"Fix login","time_project_id":null,"effective_project_id":3,
			"status_name":"Open","status_color":"#6B778C","priority_name":"Low"}}`),
		"GET /rest/api/v2/items/43": reply(200, `{"data":{"id":43,"workspace_id":7,"key":"WEB-13","title":"Own project","time_project_id":4,"effective_project_id":3}}`),
	})
	ctx := context.Background()

	inherited, err := client.GetItem(ctx, 42)
	require.NoError(t, err)
	assert.Equal(t, 3, inherited.TimeProjectID, "an inherited time project is used when the item has none of its own")
	assert.Equal(t, "#6b778c", inherited.StatusColor)
	assert.Equal(t, "Low", inherited.PriorityName)
	assert.Empty(t, inherited.PriorityColor, "a missing color stays empty")

	own, err := client.GetItem(ctx, 43)
	require.NoError(t, err)
	assert.Equal(t, 4, own.TimeProjectID, "the item's own time project wins")
}

func TestClientListItemsParsesRichFieldsAndSendsQLAndSort(t *testing.T) {
	client, calls := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items": reply(200, `{"data":[{"id":42,"key":"WEB-12","title":"Fix login","workspace_id":7,
			"workspace_key":"WEB","workspace_name":"Web","item_type_name":"Bug","item_type_icon":"Bug","item_type_color":"red",
			"priority_name":"High","priority_icon":"ChevronUp","priority_color":"#f97316",
			"assignee_id":5,"assignee_name":"Ada Lovelace","assignee_avatar":"/avatars/5.png",
			"labels":[{"id":1,"name":"frontend","color":"#3B82F6"},{"id":2,"name":"plain","color":"nope"}],
			"created_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-30T09:00:00Z","due_date":"2026-12-24T00:00:00Z"}],
			"pagination":{"page":1,"page_size":50,"total_items":1,"total_pages":1}}`),
	})
	page, err := client.ListItems(context.Background(), ItemQuery{QL: `assignee = currentUser()`, Sort: "due_date"})
	require.NoError(t, err)

	call := (*calls)[0]
	assert.NotContains(t, call.Query, "workspace_id", "no workspace lists across all workspaces")
	assert.Contains(t, call.Query, "ql=assignee+%3D+currentUser%28%29")
	assert.Contains(t, call.Query, "sort=due_date")
	assert.NotContains(t, call.Query, "search=")

	require.Len(t, page.Items, 1)
	it := page.Items[0]
	assert.Equal(t, "WEB", it.WorkspaceKey)
	assert.Equal(t, "Web", it.WorkspaceName)
	assert.Equal(t, "Bug", it.TypeName)
	assert.Equal(t, "Bug", it.TypeIcon)
	assert.Equal(t, "#ef4444", it.TypeColor)
	assert.Equal(t, "ChevronUp", it.PriorityIcon)
	assert.Equal(t, 5, it.AssigneeID)
	assert.Equal(t, "Ada Lovelace", it.AssigneeName)
	assert.Equal(t, "/avatars/5.png", it.AssigneeAvatar)
	assert.Equal(t, []Label{{ID: 1, Name: "frontend", Color: "#3b82f6"}, {ID: 2, Name: "plain"}}, it.Labels)
	assert.Equal(t, "2026-11-01T10:00:00Z", it.CreatedAt)
	assert.Equal(t, "2026-11-30T09:00:00Z", it.UpdatedAt)
	assert.Equal(t, "2026-12-24T00:00:00Z", it.DueDate)
}

func TestClientBrowseLookups(t *testing.T) {
	client, _ := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/workspaces/7/item-types": reply(200, `{"data":[{"id":1,"name":"Bug","display_name":"Bug","icon":"Bug","color":"red","sort_order":2},
			{"id":2,"name":"Story","display_name":"","icon":"BookOpen","color":"","sort_order":1}]}`),
		"GET /rest/api/v2/workspaces/7/priorities": reply(200, `{"data":[{"id":3,"name":"High","icon":"ChevronUp","color":"#F97316","sort_order":1}]}`),
		"GET /rest/api/v2/workspaces/7/statuses": reply(200, `{"data":[{"id":4,"name":"Open","builtin_key":"open","category":{"color":"blue","is_completed":false}},
			{"id":5,"name":"Released","category":{"color":"green","is_completed":true}}]}`),
		"GET /rest/api/v2/workspaces/7/assignable-users": reply(200, `{"data":[{"id":5,"username":"ada","full_name":"Ada Lovelace","avatar_url":"/a/5.png"},
			{"id":6,"username":"bob","full_name":"","avatar_url":null}]}`),
		"GET /rest/api/v2/users/me": reply(200, `{"data":{"id":5,"username":"ada","full_name":"Ada Lovelace","avatar_url":"/a/5.png"}}`),
	})
	ctx := context.Background()

	types, err := client.ListItemTypes(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, []CatalogEntry{{ID: 1, Name: "Bug", Icon: "Bug", Color: "#ef4444", SortOrder: 2}, {ID: 2, Name: "Story", Icon: "BookOpen", SortOrder: 1}}, types)

	priorities, err := client.ListPriorities(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, []CatalogEntry{{ID: 3, Name: "High", Icon: "ChevronUp", Color: "#f97316", SortOrder: 1}}, priorities)

	statuses, err := client.ListStatuses(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, []Status{{ID: 4, Name: "Open", BuiltinKey: "open", Color: "#3b82f6"}, {ID: 5, Name: "Released", Color: "#22c55e", Done: true}}, statuses,
		"a status is done when its category is completed, whatever its name")

	users, err := client.ListAssignableUsers(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, []User{{ID: 5, Name: "Ada Lovelace", AvatarURL: "/a/5.png"}, {ID: 6, Name: "bob"}}, users)

	me, err := client.CurrentUser(ctx)
	require.NoError(t, err)
	assert.Equal(t, &User{ID: 5, Name: "Ada Lovelace", AvatarURL: "/a/5.png"}, me)
}

func TestClientListSCMLinks(t *testing.T) {
	client, calls := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/42/scm-links": reply(200, `{"data":[{"id":1,"item_id":42,"workspace_repository_id":3,
			"link_type":"pull_request","external_id":"17","external_url":"https://github.com/acme/web/pull/17",
			"title":"Fix login","state":"open","repository_name":"acme/web","repository_url":"https://github.com/acme/web",
			"provider_type":"github","created_at":"2026-11-30T10:00:00Z","updated_at":"2026-12-01T10:00:00Z"}]}`),
		"GET /rest/api/v2/items/43/scm-links": reply(200, `{"data":[]}`),
	})
	links, err := client.ListSCMLinks(context.Background(), 42)
	require.NoError(t, err)
	require.Len(t, *calls, 1)
	assert.Equal(t, "Bearer crw_test", (*calls)[0].Auth)
	assert.Equal(t, []SCMLink{{
		ID: 1, ItemID: 42, WorkspaceRepositoryID: 3, LinkType: "pull_request", ExternalID: "17",
		ExternalURL: "https://github.com/acme/web/pull/17", Title: "Fix login", State: "open",
		RepositoryName: "acme/web", RepositoryURL: "https://github.com/acme/web", ProviderType: "github",
		CreatedAt: "2026-11-30T10:00:00Z", UpdatedAt: "2026-12-01T10:00:00Z",
	}}, links)

	empty, err := client.ListSCMLinks(context.Background(), 43)
	require.NoError(t, err)
	assert.NotNil(t, empty, "no links is an empty list, not nil")
	assert.Empty(t, empty)

	_, err = client.ListSCMLinks(context.Background(), 44)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr, "older Windshift has no scm-links route")
	assert.Equal(t, http.StatusNotFound, apiErr.Status)
}
