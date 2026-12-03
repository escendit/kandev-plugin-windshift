package main

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func userRoutes() map[string]func(http.ResponseWriter) {
	return map[string]func(http.ResponseWriter){
		"GET /rest/api/v2/users/me": reply(200, `{"data":{"id":5,"username":"ada","full_name":"Ada"}}`),
	}
}

func TestMyConnectionLifecycleWithAPersonalToken(t *testing.T) {
	f := newActionFixture(t, userRoutes())
	f.configure(t, "ws-a")

	status, out := f.invokeAs(t, "user-1", "me.connection.get", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, "shared", out["auth_mode"])
	assert.Equal(t, false, out["connected"])

	status, out = f.invokeAs(t, "user-1", "me.token.save", "ws-a", "", map[string]any{"token": "crw_ada"})
	assert.Equal(t, 409, status, "shared workspaces take no personal tokens")
	assert.Contains(t, out["error"], "shared")

	f.switchMode(t, "ws-a", AuthUserToken, true)
	status, out = f.invokeAs(t, "user-1", "me.token.save", "ws-a", "", map[string]any{"token": "  "})
	assert.Equal(t, 400, status, out)

	status, out = f.invokeAs(t, "user-1", "me.token.save", "ws-a", "", map[string]any{"token": " crw_ada "})
	require.Equal(t, 200, status, out)
	assert.Equal(t, "crw_ada", *f.token, "the token is checked against Windshift before it is kept")
	assert.Equal(t, true, out["connected"])
	assert.Equal(t, "token", out["kind"])
	assert.Equal(t, "Ada", out["name"])
	assert.NotContains(t, mustJSON(t, out), "crw_ada")

	status, out = f.invokeAs(t, "user-2", "me.connection.get", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, false, out["connected"], "only for the user who saved it")

	status, out = f.invokeAs(t, "user-1", "me.disconnect", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, false, out["connected"])
	_, found, _ := f.plugin.store().UserCredential(context.Background(), "ws-a", "user-1")
	assert.False(t, found)
}

func TestMyTokenIsRejectedWhenWindshiftRefusesIt(t *testing.T) {
	f := newActionFixture(t)
	f.configure(t, "ws-a")
	f.switchMode(t, "ws-a", AuthUserToken, true)
	f2 := newActionFixture(t, map[string]func(http.ResponseWriter){"GET /rest/api/v2/workspaces": reply(401, `{"error":"bad token"}`)})
	f.plugin.newClient = f2.plugin.newClient

	status, _ := f.invokeAs(t, "user-1", "me.token.save", "ws-a", "", map[string]any{"token": "crw_bad"})
	assert.Equal(t, 502, status)
	_, found, _ := f.plugin.store().UserCredential(context.Background(), "ws-a", "user-1")
	assert.False(t, found, "a refused token is not kept")
}

func perUserSettings(token string, extra map[string]any) map[string]any {
	body := settingsBody(token)
	settings := body["settings"].(map[string]any)
	settings["auth_mode"] = "user_token"
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func TestPerUserSettingsSaveWithoutAServiceToken(t *testing.T) {
	f := newActionFixture(t, userRoutes())

	status, out := f.invokeAs(t, "admin", "settings.save", "ws-a", "", perUserSettings("", nil))
	assert.Equal(t, 400, status, "nothing to check the connection with")
	assert.Contains(t, out["error"], "service token")

	// With a service token: kept, and the mode is saved.
	status, out = f.invokeAs(t, "admin", "settings.save", "ws-a", "", perUserSettings("crw_service", nil))
	require.Equal(t, 200, status, out)
	assert.Equal(t, true, out["configured"])
	assert.Equal(t, true, out["token_set"])
	assert.Equal(t, "user_token", out["settings"].(map[string]any)["auth_mode"])

	// The admin connects, then removes the service token: checked with their own credential.
	status, out = f.invokeAs(t, "admin", "me.token.save", "ws-a", "", map[string]any{"token": "crw_admin"})
	require.Equal(t, 200, status, out)
	status, out = f.invokeAs(t, "admin", "settings.save", "ws-a", "", perUserSettings("", map[string]any{"remove_service_token": true}))
	require.Equal(t, 200, status, out)
	assert.Equal(t, "crw_admin", *f.token)
	assert.Equal(t, true, out["configured"], "per-user workspaces need no workspace token")
	assert.Equal(t, false, out["token_set"])

	// Saving again keeps working without any workspace token.
	status, out = f.invokeAs(t, "admin", "settings.save", "ws-a", "", perUserSettings("", nil))
	require.Equal(t, 200, status, out)
}

func TestPerUserSettingsDropAServiceTokenSavedForAnotherURL(t *testing.T) {
	f := newActionFixture(t, userRoutes())
	status, out := f.invokeAs(t, "admin", "settings.save", "ws-a", "", perUserSettings("crw_service", nil))
	require.Equal(t, 200, status, out)
	status, out = f.invokeAs(t, "admin", "me.token.save", "ws-a", "", map[string]any{"token": "crw_admin"})
	require.Equal(t, 200, status, out)

	moved := perUserSettings("", nil)
	moved["settings"].(map[string]any)["base_url"] = "https://new.example.com"
	status, out = f.invokeAs(t, "admin", "settings.save", "ws-a", "", moved)
	assert.Equal(t, 400, status, "the admin's credential belongs to the old URL too")

	moved["token"] = "crw_new_service"
	status, out = f.invokeAs(t, "admin", "settings.save", "ws-a", "", moved)
	require.Equal(t, 200, status, out)
	token, _ := f.plugin.store().Token(context.Background(), "ws-a")
	assert.Equal(t, "crw_new_service", token)
}

func TestWorkspacePickerUsesMyCredentialInPerUserModes(t *testing.T) {
	f := newActionFixture(t, userRoutes())
	f.configure(t, "ws-a")
	f.switchMode(t, "ws-a", AuthUserToken, true)

	status, _ := f.invokeAs(t, "admin", "windshift.workspaces", "ws-a", "", nil)
	assert.Equal(t, 400, status, "no token and not connected")

	f.connect(t, "ws-a", "admin", "crw_admin")
	status, out := f.invokeAs(t, "admin", "windshift.workspaces", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, "crw_admin", *f.token)
}
