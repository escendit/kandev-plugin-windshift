package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type actionFixture struct {
	host   *fakeHost
	plugin *windshiftPlugin
	calls  *[]recordedRequest
	token  *string
}

func newActionFixture(t *testing.T, overrides ...map[string]func(http.ResponseWriter)) *actionFixture {
	host := newFakeHost(t)
	routes := map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/workspaces": reply(200, `{"data":[{"id":7,"key":"WEB","name":"Web","active":true}]}`),
		"GET /rest/api/v2/items": reply(200, `{"data":[{"id":42,"key":"WEB-12","title":"Fix login","status_name":"Open","workspace_id":7}],
			"pagination":{"page":1,"page_size":50,"total_items":1,"total_pages":1}}`),
		"GET /rest/api/v2/items/42": reply(200, `{"data":{"id":42,"key":"WEB-12","title":"Fix login","workspace_id":7,"time_project_id":4,
			"description":"Users cannot log in."}}`),
		"GET /rest/api/v2/items/42/available-transitions": reply(200, `{"data":{"current_status":"Open","available_transitions":[
			{"id":1,"name":"Open","builtin_key":"open","value":"open"},{"id":9,"name":"Done","builtin_key":"done","value":"done"}]}}`),
		"POST /rest/api/v2/items/42/transition":       reply(200, `{"data":{"no_op":false}}`),
		"POST /rest/api/v2/items/42/comments":         reply(201, `{"data":{"id":1}}`),
		"POST /rest/api/v2/time/worklogs":             reply(201, `{"data":{"id":77}}`),
		"GET /rest/api/v2/workspaces/7/time-projects": reply(200, `{"data":[{"id":4,"name":"Acme","status":"Active"}]}`),
		"GET /rest/api/v2/workspaces/7/statuses":      reply(200, `{"data":[{"id":1,"name":"Open","builtin_key":"open"},{"id":9,"name":"Done","builtin_key":"done"}]}`),
	}
	for _, o := range overrides {
		for k, v := range o {
			routes[k] = v
		}
	}
	client, calls := fakeWindshift(t, routes)
	var usedToken string
	plugin := newWindshiftPlugin()
	plugin.newClient = func(base, token string) *WindshiftClient {
		usedToken = token
		return client
	}
	plugin.now = func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }
	plugin.SetHost(host)
	return &actionFixture{host: host, plugin: plugin, calls: calls, token: &usedToken}
}

func (f *actionFixture) invoke(t *testing.T, key, workspaceID, taskID string, body any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	resp, err := f.plugin.HandleAction(context.Background(), &pluginsdk.PluginActionRequest{
		ActionKey: key,
		Context:   pluginsdk.VerifiedActionContext{ActorID: "user-1", WorkspaceID: workspaceID, TaskID: taskID},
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

func settingsBody(token string) map[string]any {
	return map[string]any{
		"token": token,
		"settings": map[string]any{
			"base_url": "https://windshift.example.com", "windshift_workspace_id": 7, "windshift_workspace_name": "Web",
			"auto_close": true, "comment_on_close": true, "auto_book_time": true, "time_source": "sessions",
			"rounding_enabled": true, "rounding_increment": 30, "rounding_mode": "up", "timezone": "Europe/Zurich",
		},
	}
}

func (f *actionFixture) configure(t *testing.T, workspaceID string) {
	status, out := f.invoke(t, "settings.save", workspaceID, "", settingsBody("crw_secret"))
	require.Equal(t, 200, status, out)
}

func TestSettingsSaveProbesTokenAndNeverReturnsIt(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	assert.Equal(t, "crw_secret", *f.token, "the token is probed before saving")

	status, out := f.invoke(t, "settings.get", "ws-a", "", nil)
	assert.Equal(t, 200, status)
	assert.Equal(t, true, out["configured"])
	assert.Equal(t, true, out["token_set"])
	assert.NotContains(t, mustJSON(t, out), "crw_secret")
	settings := out["settings"].(map[string]any)
	assert.Equal(t, "https://windshift.example.com", settings["base_url"])
	assert.Equal(t, float64(30), settings["rounding_increment"])

	status, out = f.invoke(t, "settings.get", "ws-b", "", nil)
	assert.Equal(t, 200, status)
	assert.Equal(t, false, out["configured"], "another workspace sees nothing")
	assert.Equal(t, float64(30), out["settings"].(map[string]any)["rounding_increment"], "defaults are returned")
}

func TestSettingsSaveKeepsExistingTokenWhenBlank(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	*f.token = ""
	status, _ := f.invoke(t, "settings.save", "ws-a", "", settingsBody(""))
	require.Equal(t, 200, status)
	assert.Equal(t, "crw_secret", *f.token, "the stored token is reused for the probe")
	stored, _ := Store{Host: f.host}.Token(context.Background(), "ws-a")
	assert.Equal(t, "crw_secret", stored)
}

func TestStoredTokenIsNeverSentToANewURL(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	*f.token = ""

	moved := settingsBody("")
	moved["settings"].(map[string]any)["base_url"] = "https://attacker.example.com"
	status, out := f.invoke(t, "settings.save", "ws-a", "", moved)
	assert.Equal(t, 400, status)
	assert.Contains(t, out["error"], "token again")

	status, out = f.invoke(t, "windshift.workspaces", "ws-a", "", map[string]any{"base_url": "https://attacker.example.com"})
	assert.Equal(t, 400, status)
	assert.Contains(t, out["error"], "token again")
	assert.Empty(t, *f.token, "no Windshift call was made with the stored token")

	status, _ = f.invoke(t, "windshift.workspaces", "ws-a", "", map[string]any{"base_url": "https://windshift.example.com/"})
	assert.Equal(t, 200, status, "the saved URL still reuses the stored token")
}

func TestSettingsSaveRejectsInvalidInput(t *testing.T) {
	f := newActionFixture(t)
	status, out := f.invoke(t, "settings.save", "ws-a", "", settingsBody(""))
	assert.Equal(t, 400, status)
	assert.Contains(t, out["error"], "token")

	bad := settingsBody("crw_x")
	bad["settings"].(map[string]any)["rounding_increment"] = 7
	status, out = f.invoke(t, "settings.save", "ws-a", "", bad)
	assert.Equal(t, 400, status)
	assert.Contains(t, out["error"], "increment")

	_, found, _ := Store{Host: f.host}.LoadSettings(context.Background(), "ws-a")
	assert.False(t, found, "nothing is stored after a rejected save")
}

func TestSettingsDisconnect(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	status, _ := f.invoke(t, "settings.disconnect", "ws-a", "", nil)
	assert.Equal(t, 200, status)
	_, out := f.invoke(t, "settings.get", "ws-a", "", nil)
	assert.Equal(t, false, out["configured"])
}

func TestLookupActionsUseFormCredentialsBeforeSaving(t *testing.T) {
	f := newActionFixture(t)
	status, out := f.invoke(t, "windshift.workspaces", "ws-a", "", map[string]any{"base_url": "https://windshift.example.com", "token": "crw_new"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, "crw_new", *f.token)
	assert.Equal(t, "Web", out["workspaces"].([]any)[0].(map[string]any)["name"])

	f.configure(t, "ws-a")
	status, out = f.invoke(t, "windshift.statuses", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Len(t, out["statuses"], 2)
	status, out = f.invoke(t, "windshift.time_projects", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, "Acme", out["time_projects"].([]any)[0].(map[string]any)["name"])
}

func TestItemsListLinkCloseAndBook(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login"}
	f.host.sessions = []pluginsdk.Session{session("s1", "task-1", "2026-11-29T08:00:00Z", "2026-11-29T08:20:00Z")}

	status, out := f.invoke(t, "items.list", "ws-a", "", map[string]any{"search": "login", "page": 1})
	require.Equal(t, 200, status, out)
	items := out["items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, "https://windshift.example.com/workspaces/7/items/42", items[0].(map[string]any)["url"])

	status, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status)
	assert.Nil(t, out["link"])

	status, out = f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	link := out["link"].(map[string]any)
	assert.Equal(t, "WEB-12", link["item_key"])
	assert.Equal(t, float64(4), link["time_project_id"])

	status, out = f.invoke(t, "task.transitions", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Len(t, out["options"], 1, "the current status is excluded")

	status, out = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9, "comment": "Shipped"})
	require.Equal(t, 200, status, out)

	status, out = f.invoke(t, "task.book", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, float64(30), out["minutes"])

	status, out = f.invoke(t, "task.book", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, float64(0), out["minutes"], "already booked")

	var writes []string
	for _, c := range *f.calls {
		if c.Method == http.MethodPost {
			writes = append(writes, c.Path)
		}
	}
	assert.Equal(t, []string{"/rest/api/v2/items/42/comments", "/rest/api/v2/items/42/transition", "/rest/api/v2/time/worklogs"}, writes)

	status, _ = f.invoke(t, "task.unlink", "ws-a", "task-1", nil)
	assert.Equal(t, 200, status)
	status, out = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9})
	assert.Equal(t, 409, status)
	assert.Contains(t, out["error"], "not linked")
}

func (f *actionFixture) posts(path string) int {
	n := 0
	for _, c := range *f.calls {
		if c.Method == http.MethodPost && c.Path == path {
			n++
		}
	}
	return n
}

func TestManualCloseRetryDoesNotRepeatTheComment(t *testing.T) {
	transitionCalls := 0
	f := newActionFixture(t, map[string]func(http.ResponseWriter){
		"POST /rest/api/v2/items/42/transition": func(w http.ResponseWriter) {
			transitionCalls++
			if transitionCalls == 1 {
				reply(503, `{"error":{"code":"unavailable","message":"down"}}`)(w)
				return
			}
			reply(200, `{"data":{"no_op":false}}`)(w)
		},
	})
	f.configure(t, "ws-a")
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login"}
	status, out := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	const comments, transitions = "/rest/api/v2/items/42/comments", "/rest/api/v2/items/42/transition"

	status, _ = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9, "comment": "Shipped"})
	require.NotEqual(t, 200, status, "the failed transition is reported")
	assert.Equal(t, 1, f.posts(comments))

	status, out = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9, "comment": " Shipped "})
	require.Equal(t, 200, status, out)
	assert.Equal(t, 1, f.posts(comments), "the retry skips the comment that was already posted")
	assert.Equal(t, 2, f.posts(transitions), "the retry runs the transition again")

	status, out = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9, "comment": "Shipped"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, 2, f.posts(comments), "after a successful close, the same comment is posted again")
	assert.Equal(t, 3, f.posts(transitions))

	status, out = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9, "comment": "Shipped"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, 4, f.posts(transitions), "the transition runs on every close, even at the same time")
}

func TestManualCloseForgetsTheFailedCommentOnceClosed(t *testing.T) {
	transitionCalls := 0
	f := newActionFixture(t, map[string]func(http.ResponseWriter){
		"POST /rest/api/v2/items/42/transition": func(w http.ResponseWriter) {
			transitionCalls++
			if transitionCalls == 1 {
				reply(503, `{"error":{"code":"unavailable","message":"down"}}`)(w)
				return
			}
			reply(200, `{"data":{"no_op":false}}`)(w)
		},
	})
	f.configure(t, "ws-a")
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login"}
	status, out := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	const comments = "/rest/api/v2/items/42/comments"

	status, _ = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9, "comment": "Shipped"})
	require.NotEqual(t, 200, status)
	status, out = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9, "comment": "Other text"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, 2, f.posts(comments))

	status, out = f.invoke(t, "task.close", "ws-a", "task-1", map[string]any{"status_id": 9, "comment": "Shipped"})
	require.Equal(t, 200, status, out)
	assert.Equal(t, 3, f.posts(comments), "a close after a successful one posts its comment, even with the text of an earlier failed attempt")
}

func TestItemsDraftDescribesTheItemWithoutCreatingATask(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	status, out := f.invoke(t, "items.draft", "ws-a", "", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)

	assert.EqualValues(t, 42, out["item_id"])
	assert.EqualValues(t, 7, out["windshift_workspace_id"], "remembered repositories are kept per Windshift workspace")
	assert.Equal(t, "WEB-12", out["key"])
	assert.Equal(t, "Fix login", out["title"])
	assert.Equal(t, "https://windshift.example.com/workspaces/7/items/42", out["url"])
	assert.Equal(t, "Users cannot log in.", out["description"])
	assert.Equal(t, "WEB-12: Fix login", out["task_title"])
	assert.Equal(t, false, out["title_shortened"])
	assert.Empty(t, f.host.created, "the native dialog creates the task, not the plugin")
	_, found, _ := Store{Host: f.host}.Link(context.Background(), "task-1")
	assert.False(t, found)
}

func TestItemsDraftShortensLongTitles(t *testing.T) {
	for name, title := range map[string]string{
		"ascii":     "Fix the login flow when users sign in with an expired single sign-on session",
		"non-ascii": "Überarbeite die Anmeldung für Benutzer mit abgelaufener Sitzung — 認証エラーを修正する",
	} {
		t.Run(name, func(t *testing.T) {
			itemJSON := mustJSON(t, map[string]any{"data": map[string]any{
				"id": 42, "key": "WEB-12", "title": title, "workspace_id": 7, "time_project_id": 4,
				"description": "Users cannot log in.", "item_type_name": "Bug",
			}})
			f := newActionFixture(t, map[string]func(http.ResponseWriter){
				"GET /rest/api/v2/items/42": reply(200, itemJSON),
			})
			f.configure(t, "ws-a")
			status, out := f.invoke(t, "items.draft", "ws-a", "", map[string]any{"item_id": 42})
			require.Equal(t, 200, status, out)

			taskTitle := out["task_title"].(string)
			assert.LessOrEqual(t, utf8.RuneCountInString(taskTitle), maxTaskTitleRunes)
			assert.True(t, utf8.ValidString(taskTitle))
			assert.True(t, strings.HasPrefix(taskTitle, "WEB-12: "), taskTitle)
			assert.True(t, strings.HasSuffix(taskTitle, "…"), taskTitle)
			assert.Equal(t, true, out["title_shortened"])
			assert.Equal(t, title, out["title"], "the full item title is returned for the prompt")
			assert.Equal(t, "Bug", out["type_name"])
		})
	}
}

func TestTaskTitle(t *testing.T) {
	title, shortened := taskTitle("WEB-12", "Fix login")
	assert.Equal(t, "WEB-12: Fix login", title)
	assert.False(t, shortened)

	exact := strings.Repeat("é", maxTaskTitleRunes-len("WEB-12: "))
	title, shortened = taskTitle("WEB-12", exact)
	assert.Equal(t, "WEB-12: "+exact, title, "60 runes fit even though they are more than 60 bytes")
	assert.False(t, shortened)

	title, shortened = taskTitle("WEB-12", strings.Repeat("x", 100))
	assert.Equal(t, "WEB-12: "+strings.Repeat("x", maxTaskTitleRunes-len("WEB-12: ")-1)+"…", title, "no space: hard cut")
	assert.True(t, shortened)

	title, shortened = taskTitle("WEB-12", "  ")
	assert.Equal(t, "WEB-12", title, "an empty title leaves no dangling separator")
	assert.False(t, shortened)

	title, _ = taskTitle(strings.Repeat("K", 70), "title")
	assert.Equal(t, maxTaskTitleRunes, utf8.RuneCountInString(title), "an over-long key is cut too")
}

func TestLinkRejectsItemsFromOtherWindshiftWorkspaces(t *testing.T) {
	f := newActionFixture(t)
	body := settingsBody("crw_secret")
	body["settings"].(map[string]any)["windshift_workspace_id"] = 8
	status, out := f.invoke(t, "settings.save", "ws-a", "", body)
	require.Equal(t, 200, status, out)

	status, out = f.invoke(t, "items.draft", "ws-a", "", map[string]any{"item_id": 42})
	assert.Equal(t, 400, status)
	assert.Contains(t, out["error"], "not in the configured Windshift workspace")

	status, _ = f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	assert.Equal(t, 400, status)
	_, found, _ := Store{Host: f.host}.Link(context.Background(), "task-1")
	assert.False(t, found)
}

func TestActionErrors(t *testing.T) {
	f := newActionFixture(t)
	status, _ := f.invoke(t, "nope", "ws-a", "", nil)
	assert.Equal(t, 404, status)

	require.NoError(t, Store{Host: f.host}.SetEnabled(context.Background(), "ws-a", true))
	status, out := f.invoke(t, "items.list", "ws-a", "", nil)
	assert.Equal(t, 409, status)
	assert.Contains(t, out["error"], "not configured")

	status, _ = f.invoke(t, "task.get", "ws-a", "", nil)
	assert.Equal(t, 400, status, "task actions need a task")
}

func mustJSON(t *testing.T, v any) string {
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

func TestConcurrentBookingBooksOnce(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login"}
	f.host.sessions = []pluginsdk.Session{session("s1", "task-1", "2026-11-29T08:00:00Z", "2026-11-29T08:20:00Z")}
	status, out := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.invoke(t, "task.book", "ws-a", "task-1", nil)
		}()
	}
	wg.Wait()

	worklogs := 0
	for _, c := range *f.calls {
		if c.Path == "/rest/api/v2/time/worklogs" {
			worklogs++
		}
	}
	assert.Equal(t, 1, worklogs, "simultaneous bookings must not book the same session twice")
}

func TestActionsPassNormalizedColorsToTheUI(t *testing.T) {
	f := newActionFixture(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items": reply(200, `{"data":[{"id":42,"key":"WEB-12","title":"Fix login","status_name":"Open","workspace_id":7,
			"status_color":"blue","priority_name":"High","priority_color":"#F97316"}],"pagination":{"page":1,"page_size":50,"total_items":1,"total_pages":1}}`),
		"GET /rest/api/v2/items/42": reply(200, `{"data":{"id":42,"key":"WEB-12","title":"Fix login","workspace_id":7,"time_project_id":4,
			"status_name":"Open","status_color":"blue","priority_name":"High","priority_color":"orange"}}`),
		"GET /rest/api/v2/items/42/available-transitions": reply(200, `{"data":{"current_status":"Open","available_transitions":[
			{"id":1,"name":"Open","category_color":"blue"},{"id":9,"name":"Done","builtin_key":"done","category_color":"green"},
			{"id":10,"name":"Parked","category_color":"bad;value"}]}}`),
	})
	f.configure(t, "ws-a")
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login"}

	status, out := f.invoke(t, "items.list", "ws-a", "", map[string]any{})
	require.Equal(t, 200, status, out)
	item := out["items"].([]any)[0].(map[string]any)
	assert.Equal(t, "#3b82f6", item["status_color"])
	assert.Equal(t, "High", item["priority_name"])
	assert.Equal(t, "#f97316", item["priority_color"])

	status, out = f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)

	status, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	require.NotNil(t, out["link"])
	assert.Equal(t, map[string]any{
		"status_name": "Open", "status_color": "#3b82f6", "priority_name": "High", "priority_color": "#f97316", "done": false,
	}, out["item"], "task.get reads the item's live status")

	status, out = f.invoke(t, "task.transitions", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	options := out["options"].([]any)
	require.Len(t, options, 2)
	assert.Equal(t, "#22c55e", options[0].(map[string]any)["color"])
	assert.Equal(t, "", options[1].(map[string]any)["color"], "an invalid color is dropped")
}

func TestTaskGetStillLoadsWhenWindshiftFails(t *testing.T) {
	var failing bool // requests are served one at a time by fakeWindshift
	item := reply(200, `{"data":{"id":42,"key":"WEB-12","title":"Fix login","workspace_id":7,"time_project_id":4}}`)
	f := newActionFixture(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items/42": func(w http.ResponseWriter) {
			if failing {
				reply(500, `oops`)(w)
				return
			}
			item(w)
		},
	})
	f.configure(t, "ws-a")
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login"}
	status, out := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)

	failing = true
	status, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.NotNil(t, out["link"], "the link still loads")
	assert.Contains(t, out, "item")
	assert.Nil(t, out["item"], "the live status is left out")
}

func TestSettingsEnableTogglesPerWorkspace(t *testing.T) {
	f := newActionFixture(t)

	status, out := f.invoke(t, "settings.enabled", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, false, out["enabled"], "off by default")
	_, out = f.invoke(t, "settings.get", "ws-a", "", nil)
	assert.Equal(t, false, out["enabled"])

	status, out = f.invoke(t, "settings.enable", "ws-a", "", map[string]any{"enabled": true})
	require.Equal(t, 200, status, out)
	assert.Equal(t, true, out["enabled"], "returns the settings.get payload")
	assert.Equal(t, false, out["configured"])

	_, out = f.invoke(t, "settings.enabled", "ws-a", "", nil)
	assert.Equal(t, true, out["enabled"])
	_, out = f.invoke(t, "settings.enabled", "ws-b", "", nil)
	assert.Equal(t, false, out["enabled"], "other workspaces are unaffected")

	status, out = f.invoke(t, "settings.enable", "ws-a", "", map[string]any{})
	assert.Equal(t, 400, status, "enabled is required")
	assert.Contains(t, out["error"], "enabled")
}

func TestDisabledWorkspaceRefusesItemAndTaskActions(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login"}
	status, _ := f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status)

	status, _ = f.invoke(t, "settings.enable", "ws-a", "", map[string]any{"enabled": false})
	require.Equal(t, 200, status)
	before := len(*f.calls)

	for _, key := range []string{"items.list", "items.draft", "windshift.statuses", "windshift.time_projects"} {
		status, out := f.invoke(t, key, "ws-a", "", map[string]any{"item_id": 42})
		assert.Equal(t, 409, status, key)
		assert.Contains(t, out["error"], "not enabled", key)
	}
	for _, key := range []string{"task.link", "task.unlink", "task.transitions", "task.close", "task.book"} {
		status, out := f.invoke(t, key, "ws-a", "task-1", map[string]any{"item_id": 42, "status_id": 9})
		assert.Equal(t, 409, status, key)
		assert.Contains(t, out["error"], "not enabled", key)
	}
	assert.Len(t, *f.calls, before, "nothing reaches Windshift")

	status, out := f.invoke(t, "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, "an open task panel gets a quiet answer")
	assert.Equal(t, false, out["enabled"])
	assert.Nil(t, out["link"])

	// Settings keep working while disabled.
	status, out = f.invoke(t, "settings.get", "ws-a", "", nil)
	require.Equal(t, 200, status)
	assert.Equal(t, true, out["configured"], "the connection is kept")
	assert.Equal(t, false, out["enabled"])
	status, _ = f.invoke(t, "settings.check", "ws-a", "", nil)
	assert.Equal(t, 200, status)
	status, _ = f.invoke(t, "windshift.workspaces", "ws-a", "", nil)
	assert.Equal(t, 200, status)
	status, _ = f.invoke(t, "settings.save", "ws-a", "", settingsBody(""))
	assert.Equal(t, 200, status)

	// Turning it back on restores everything, including the link.
	status, _ = f.invoke(t, "settings.enable", "ws-a", "", map[string]any{"enabled": true})
	require.Equal(t, 200, status)
	status, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
	require.Equal(t, 200, status)
	assert.Equal(t, true, out["enabled"])
	assert.Equal(t, "WEB-12", out["link"].(map[string]any)["item_key"])
	status, _ = f.invoke(t, "items.list", "ws-a", "", nil)
	assert.Equal(t, 200, status)

	status, _ = f.invoke(t, "settings.disconnect", "ws-a", "", nil)
	assert.Equal(t, 200, status)
}

func TestEveryActionIsDeclaredInTheManifest(t *testing.T) {
	raw, err := os.ReadFile("../manifest.yaml")
	require.NoError(t, err)
	manifest := string(raw)
	for key := range newWindshiftPlugin().actions() {
		assert.Contains(t, manifest, `key: "`+key+`"`, "Kandev only routes declared actions")
	}
	adminOnly := regexp.MustCompile(`key: "settings\.enable"\s+scope: "workspace"\s+access: "admin"`)
	assert.Regexp(t, adminOnly, manifest, "only administrators turn Windshift on or off")
}

func TestImportIsGoneAndTasksAreNotWritten(t *testing.T) {
	raw, err := os.ReadFile("../manifest.yaml")
	require.NoError(t, err)
	manifest := string(raw)
	assert.NotContains(t, manifest, `key: "items.import"`)
	assert.Regexp(t, regexp.MustCompile(`(?m)^\s+api_write: \["source_issues"\]$`), manifest,
		"the native dialog creates tasks; the plugin only links them in Kandev's source-issue contract")
	assert.Regexp(t, regexp.MustCompile(`(?m)^\s+user_state: true$`), manifest, "host.storage needs the user_state capability")
	_, ok := newWindshiftPlugin().actions()["items.import"]
	assert.False(t, ok)
}

func (f *actionFixture) lastCall(path string) recordedRequest {
	for i := len(*f.calls) - 1; i >= 0; i-- {
		if (*f.calls)[i].Path == path {
			return (*f.calls)[i]
		}
	}
	return recordedRequest{}
}

func TestItemsListTurnsTheViewIntoAWindshiftQuery(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")

	status, out := f.invoke(t, "items.list", "ws-a", "", map[string]any{"page": 2, "view": map[string]any{
		"scope": "all", "assignee": "unassigned", "types": []string{"Bug"}, "priorities": []string{"High", "Low"},
		"sort": "priority", "order": "desc", "search": "fix login",
	}})
	require.Equal(t, 200, status, out)
	query, err := url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	require.NoError(t, err)
	assert.Equal(t, "", query.Get("workspace_id"), "all workspaces")
	assert.Equal(t, `assignee IS EMPTY AND type IN ("Bug") AND priority IN ("High", "Low") AND statusCompleted = false`, query.Get("ql"))
	assert.Equal(t, "-priority", query.Get("sort"))
	assert.Equal(t, "fix login", query.Get("search"))
	assert.Equal(t, "2", query.Get("page"))

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"view": map[string]any{"search": "WEB-1"}})
	require.Equal(t, 200, status, out)
	query, _ = url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, "7", query.Get("workspace_id"), "the configured workspace by default")
	assert.Equal(t, `assignee = currentUser() AND statusCompleted = false AND workspaceKey = "WEB" AND key >= "WEB-1" AND key < "WEB-2"`, query.Get("ql"), "defaults to my open items; a key prefix uses QL")
	assert.Equal(t, "", query.Get("search"))
	assert.Equal(t, "-updated_at", query.Get("sort"))

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"view": map[string]any{"scope": "12"}})
	require.Equal(t, 200, status, out)
	query, _ = url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, "12", query.Get("workspace_id"))

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"view": map[string]any{"sort": "title"}})
	assert.Equal(t, 400, status)
	assert.Contains(t, out["error"], "sort")
}

func TestItemsListResolvesMeToTheUsersChosenWindshiftUser(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")

	status, out := f.invoke(t, "items.list", "ws-a", "", map[string]any{"me_user_id": 42, "view": map[string]any{"assignee": "me", "include_completed": true}})
	require.Equal(t, 200, status, out)
	query, _ := url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, `assignee = 42`, query.Get("ql"))

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"me_user_id": 0, "view": map[string]any{"assignee": "me", "include_completed": true}})
	require.Equal(t, 200, status, out)
	query, _ = url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, `assignee = currentUser()`, query.Get("ql"), "no choice: the token owner")

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"me_user_id": -3, "view": map[string]any{"assignee": "me", "include_completed": true}})
	assert.Equal(t, 400, status, out)

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"me_user_id": 42, "me_base_url": "https://windshift.example.com", "view": map[string]any{"assignee": "me", "include_completed": true}})
	require.Equal(t, 200, status, out)
	query, _ = url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, `assignee = 42`, query.Get("ql"), "a choice made for this Windshift")

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"me_user_id": 42, "me_base_url": "https://old.example.com", "view": map[string]any{"assignee": "me", "include_completed": true}})
	require.Equal(t, 200, status, out)
	query, _ = url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, `assignee = currentUser()`, query.Get("ql"), "a choice made for another Windshift URL is ignored")
}

func TestItemsListWithoutAViewKeepsTheOldBehaviour(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	status, out := f.invoke(t, "items.list", "ws-a", "", map[string]any{"search": "login"})
	require.Equal(t, 200, status, out)
	query, _ := url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, "7", query.Get("workspace_id"))
	assert.Equal(t, "login", query.Get("search"))
	assert.Equal(t, "", query.Get("ql"), "an older UI sees every assignee and completed items, as before")
}

func TestItemsListHidesCompletedItemsUnlessAsked(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")

	status, out := f.invoke(t, "items.list", "ws-a", "", map[string]any{"view": map[string]any{}})
	require.Equal(t, 200, status, out)
	query, _ := url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, `assignee = currentUser() AND statusCompleted = false`, query.Get("ql"), "a stored view without the field hides completed items")

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"view": map[string]any{"include_completed": true}})
	require.Equal(t, 200, status, out)
	query, _ = url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, `assignee = currentUser()`, query.Get("ql"), "Show completed")

	status, out = f.invoke(t, "items.list", "ws-a", "", map[string]any{"view": map[string]any{"statuses": []string{"Done"}}})
	require.Equal(t, 200, status, out)
	query, _ = url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, `assignee = currentUser() AND status IN ("Done")`, query.Get("ql"), "a chosen done status is listed")
}

func TestItemsListReturnsRichItems(t *testing.T) {
	f := newActionFixture(t, map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/items": reply(200, `{"data":[
			{"id":42,"key":"WEB-12","title":"Fix login","workspace_id":7,"workspace_key":"WEB","workspace_name":"Web",
			 "item_type_name":"Bug","item_type_icon":"Bug","item_type_color":"red","priority_name":"High","priority_icon":"ChevronUp",
			 "assignee_id":5,"assignee_name":"Ada","assignee_avatar":"/avatars/5.png","labels":[{"id":1,"name":"ui","color":"blue"}],
			 "created_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-30T09:00:00Z","due_date":"2026-12-24"},
			{"id":43,"key":"OPS-1","title":"Elsewhere","workspace_id":8,"assignee_avatar":"https://evil.example/x.png"},
			{"id":44,"key":"WEB-13","title":"Script","workspace_id":7,"assignee_id":6,"assignee_avatar":"javascript:alert(1)"}],
			"pagination":{"page":1,"page_size":50,"total_items":3,"total_pages":1}}`),
	})
	f.configure(t, "ws-a")
	status, out := f.invoke(t, "items.list", "ws-a", "", map[string]any{"view": map[string]any{"scope": "all"}})
	require.Equal(t, 200, status, out)
	items := out["items"].([]any)
	require.Len(t, items, 3)

	first := items[0].(map[string]any)
	assert.Equal(t, "Bug", first["type_name"])
	assert.Equal(t, "Bug", first["type_icon"])
	assert.Equal(t, "#ef4444", first["type_color"])
	assert.Equal(t, "ChevronUp", first["priority_icon"])
	assert.Equal(t, "WEB", first["workspace_key"])
	assert.Equal(t, "Web", first["workspace_name"])
	assert.Equal(t, map[string]any{"id": float64(5), "name": "Ada", "avatar_url": "https://windshift.example.com/avatars/5.png"}, first["assignee"],
		"a relative avatar is resolved against the instance")
	assert.Equal(t, []any{map[string]any{"id": float64(1), "name": "ui", "color": "#3b82f6"}}, first["labels"])
	assert.Equal(t, "2026-11-01T10:00:00Z", first["created_at"])
	assert.Equal(t, "2026-11-30T09:00:00Z", first["updated_at"])
	assert.Equal(t, "2026-12-24", first["due_date"])
	assert.Equal(t, true, first["importable"])

	second := items[1].(map[string]any)
	assert.Equal(t, false, second["importable"], "only the configured workspace can be imported")
	assert.Nil(t, second["assignee"], "no assignee")
	assert.Equal(t, []any{}, second["labels"])
	assert.Equal(t, "https://windshift.example.com/workspaces/8/items/43", second["url"])

	third := items[2].(map[string]any)
	assert.Equal(t, "", third["assignee"].(map[string]any)["avatar_url"], "unsafe avatar URLs are dropped")
}

func TestSafeAvatarURL(t *testing.T) {
	base := "https://windshift.example.com"
	for raw, want := range map[string]string{
		"":                                    "",
		"/avatars/5.png":                      base + "/avatars/5.png",
		"avatars/5.png":                       base + "/avatars/5.png",
		base + "/a.png":                       base + "/a.png",
		"https://evil.example/a.png":          "",
		"//evil.example/a.png":                "",
		"javascript:alert(1)":                 "",
		"data:image/png;base64,AAAA":          "",
		"http://windshift.example.com/a.png":  "",
		"https://windshift.example.com:8443/": "",
	} {
		assert.Equal(t, want, safeAvatarURL(base, raw), raw)
	}
}

func TestSettingsGetReportsAgentTurnsAvailability(t *testing.T) {
	f := newActionFixture(t)

	_, out := f.invoke(t, "settings.get", "ws-a", "", nil)
	assert.Equal(t, "sessions", out["settings"].(map[string]any)["time_source"], "older Kandev: new workspaces start on sessions")
	turns := out["turns"].(map[string]any)
	assert.Equal(t, false, turns["available"])
	assert.Contains(t, turns["reason"], "0.106.0")

	f.host.turnSupport = turnSupport{enabled: true, supported: true}
	_, out = f.invoke(t, "settings.get", "ws-a", "", nil)
	assert.Equal(t, "sessions", out["settings"].(map[string]any)["time_source"], "no grant yet")
	assert.Contains(t, out["turns"].(map[string]any)["reason"], sessionTurnsGrant)

	f.host.turnSupport.authorized = true
	_, out = f.invoke(t, "settings.get", "ws-a", "", nil)
	assert.Equal(t, "turns", out["settings"].(map[string]any)["time_source"], "new workspaces default to agent turns when available")
	assert.Equal(t, map[string]any{"available": true}, out["turns"])

	f.configure(t, "ws-a") // saves time_source "sessions"
	_, out = f.invoke(t, "settings.get", "ws-a", "", nil)
	assert.Equal(t, "sessions", out["settings"].(map[string]any)["time_source"], "a saved choice is kept")
}

func TestTaskGetAndBookReportTheTimeSource(t *testing.T) {
	f := newActionFixture(t)
	body := settingsBody("crw_secret")
	body["settings"].(map[string]any)["time_source"] = "turns"
	status, out := f.invoke(t, "settings.save", "ws-a", "", body)
	require.Equal(t, 200, status, out)
	f.host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", WorkspaceID: "ws-a", Title: "Kandev: fix login"}
	f.host.sessions = []pluginsdk.Session{session("s1", "task-1", "2026-11-29T08:00:00Z", "2026-11-29T08:20:00Z")}
	status, out = f.invoke(t, "task.link", "ws-a", "task-1", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)

	_, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
	assert.Equal(t, "turns", out["time_source"])
	assert.Equal(t, false, out["turns"].(map[string]any)["available"])

	status, out = f.invoke(t, "task.book", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, "sessions", out["source"])
	assert.Contains(t, out["warning"], "0.106.0")

	f.host.turnSupport = turnSupport{enabled: true, supported: true, authorized: true, turns: []fakeTurn{
		turn("t1", "task-1", "s2", "2026-11-29T10:00:00Z", "2026-11-29T10:05:00Z"),
	}}
	_, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
	assert.Equal(t, map[string]any{"available": true}, out["turns"])
	status, out = f.invoke(t, "task.book", "ws-a", "task-1", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, "turns", out["source"])
	assert.Nil(t, out["warning"])
	_, out = f.invoke(t, "task.get", "ws-a", "task-1", nil)
	assert.Equal(t, float64(1), out["booked_turns"])
	assert.Equal(t, float64(1), out["booked_sessions"])
}

const scmLinksRoute = "GET /rest/api/v2/items/42/scm-links"

func TestItemsDraftIncludesSanitizedSCMLinks(t *testing.T) {
	f := newActionFixture(t, map[string]func(http.ResponseWriter){
		scmLinksRoute: reply(200, `{"data":[
			{"id":1,"item_id":42,"workspace_repository_id":3,"link_type":"branch","external_id":" feature/WEB-12-login ",
			 "external_url":"https://github.com/acme/web/tree/feature/WEB-12-login","repository_name":"acme/web",
			 "repository_url":"https://github.com/acme/web","provider_type":"github","author_name":"Ann",
			 "created_at":"2026-11-30T10:00:00Z","updated_at":"2026-11-30T10:00:00Z"},
			{"id":2,"item_id":42,"workspace_repository_id":3,"link_type":"pull_request","external_id":"17",
			 "external_url":"https://user:pw@github.com/acme/web/pull/17?token=x#frag","title":"Fix login","state":"open",
			 "repository_name":"acme/web","repository_url":"https://github.com/acme/web","provider_type":"github",
			 "created_at":"2026-11-30T11:00:00Z","updated_at":"2026-12-01T09:00:00Z"},
			{"id":3,"item_id":42,"workspace_repository_id":3,"link_type":"tag","external_id":"v1",
			 "created_at":"2026-11-30T11:00:00Z","updated_at":"2026-12-01T09:30:00Z"},
			{"id":4,"item_id":42,"workspace_repository_id":3,"link_type":"commit","external_id":"abc1234def",
			 "external_url":"javascript:alert(1)","title":"`+strings.Repeat("t", 300)+`","repository_name":"acme/web",
			 "repository_url":"ftp://github.com/acme/web","created_at":"2026-11-29T10:00:00Z","updated_at":"2026-11-29T10:00:00Z"}
		]}`),
	})
	f.configure(t, "ws-a")
	status, out := f.invoke(t, "items.draft", "ws-a", "", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)

	links, ok := out["scm_links"].([]any)
	require.True(t, ok, out)
	require.Len(t, links, 3, "unknown link types are dropped")
	pr := links[0].(map[string]any)
	assert.Equal(t, map[string]any{
		"link_type": "pull_request", "external_id": "17", "external_url": "https://github.com/acme/web/pull/17",
		"title": "Fix login", "state": "open", "repository_name": "acme/web", "repository_url": "https://github.com/acme/web",
		"provider_type": "github", "updated_at": "2026-12-01T09:00:00Z",
	}, pr, "newest first; credentials, query and fragment are stripped; only allowlisted fields")
	branch := links[1].(map[string]any)
	assert.Equal(t, "branch", branch["link_type"])
	assert.Equal(t, "feature/WEB-12-login", branch["external_id"])
	assert.NotContains(t, branch, "author_name")
	commit := links[2].(map[string]any)
	assert.Equal(t, "", commit["external_url"], "non-http URLs are dropped")
	assert.Equal(t, "", commit["repository_url"])
	assert.Equal(t, maxSCMTitleRunes, utf8.RuneCountInString(commit["title"].(string)))
}

func TestItemsDraftCapsSCMLinks(t *testing.T) {
	rows := make([]map[string]any, 0, maxSCMLinks+10)
	for i := 0; i < maxSCMLinks+10; i++ {
		rows = append(rows, map[string]any{"id": i + 1, "item_id": 42, "workspace_repository_id": 3, "link_type": "commit",
			"external_id": "sha", "created_at": "2026-11-29T10:00:00Z",
			"updated_at": time.Date(2026, 11, 1, 0, i, 0, 0, time.UTC).Format(time.RFC3339)})
	}
	f := newActionFixture(t, map[string]func(http.ResponseWriter){scmLinksRoute: reply(200, mustJSON(t, map[string]any{"data": rows}))})
	f.configure(t, "ws-a")
	status, out := f.invoke(t, "items.draft", "ws-a", "", map[string]any{"item_id": 42})
	require.Equal(t, 200, status, out)
	links := out["scm_links"].([]any)
	require.Len(t, links, maxSCMLinks)
	assert.Equal(t, rows[len(rows)-1]["updated_at"], links[0].(map[string]any)["updated_at"], "the newest links are kept")
}

func TestItemsDraftWithoutSCMLinksStillSucceeds(t *testing.T) {
	for name, route := range map[string]func(http.ResponseWriter){
		"older windshift": reply(404, `{"error":{"code":"not_found","message":"no route"}}`),
		"server error":    reply(500, `{"error":{"code":"internal","message":"boom"}}`),
		"malformed":       reply(200, `{"data":"nope"}`),
	} {
		t.Run(name, func(t *testing.T) {
			f := newActionFixture(t, map[string]func(http.ResponseWriter){scmLinksRoute: route})
			f.configure(t, "ws-a")
			status, out := f.invoke(t, "items.draft", "ws-a", "", map[string]any{"item_id": 42})
			require.Equal(t, 200, status, out)
			assert.Equal(t, "WEB-12", out["key"])
			assert.Equal(t, []any{}, out["scm_links"])
		})
	}
}

func TestItemsDraftChecksTheWorkspaceBeforeReadingSCMLinks(t *testing.T) {
	f := newActionFixture(t, map[string]func(http.ResponseWriter){scmLinksRoute: reply(200, `{"data":[]}`)})
	body := settingsBody("crw_secret")
	body["settings"].(map[string]any)["windshift_workspace_id"] = 8
	status, out := f.invoke(t, "settings.save", "ws-a", "", body)
	require.Equal(t, 200, status, out)

	status, _ = f.invoke(t, "items.draft", "ws-a", "", map[string]any{"item_id": 42})
	assert.Equal(t, 400, status)
	for _, call := range *f.calls {
		assert.NotEqual(t, "/rest/api/v2/items/42/scm-links", call.Path, "links of another workspace's item are never read")
	}
}
