package main

import (
	"context"
	"strings"
	"testing"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthModeDefaultsToSharedAndRejectsUnknownModes(t *testing.T) {
	s := DefaultSettings()
	s.BaseURL, s.WindshiftWorkspaceID = "https://windshift.example.com", 7
	assert.Equal(t, AuthShared, s.Mode(), "settings saved before modes existed are shared")
	require.NoError(t, s.Validate())
	for _, mode := range []AuthMode{AuthShared, AuthUserToken} {
		s.AuthMode = mode
		require.NoError(t, s.Validate(), mode)
		assert.Equal(t, mode, s.Mode())
	}
	s.AuthMode = AuthUserOAuth
	require.Error(t, s.Validate(), "OAuth needs a client")
	s.OAuthClientID, s.OAuthRedirectURI = "kandev", "https://kandev.example.com/api/plugins/kandev-plugin-windshift/webhooks/oauth-callback"
	require.NoError(t, s.Validate())
	assert.Equal(t, AuthUserOAuth, s.Mode())
	s.AuthMode = "everyone"
	require.Error(t, s.Validate())
	assert.False(t, AuthShared.PerUser())
	assert.True(t, AuthUserToken.PerUser())
	assert.True(t, AuthUserOAuth.PerUser())
}

func TestUserCredentialsArePerActorAndWorkspaceAndKeepActorIDsOutOfKeys(t *testing.T) {
	host := newFakeHost(t)
	store := Store{Host: host}
	ctx := context.Background()
	cred := UserCredential{Kind: credentialToken, BaseURL: "https://windshift.example.com", Token: "crw_ada", WindshiftUserName: "Ada"}

	require.NoError(t, store.SaveUserCredential(ctx, "ws-a", "user-1", cred))
	got, found, err := store.UserCredential(ctx, "ws-a", "user-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "crw_ada", got.Token)
	assert.Equal(t, credentialVersion, got.V)

	_, found, _ = store.UserCredential(ctx, "ws-a", "user-2")
	assert.False(t, found, "another user")
	_, found, _ = store.UserCredential(ctx, "ws-b", "user-1")
	assert.False(t, found, "another workspace")
	for key := range host.secrets {
		assert.NotContains(t, key, "user-1", "actor ids are hashed in secret keys")
	}

	require.NoError(t, store.DeleteUserCredential(ctx, "ws-a", "user-1"))
	_, found, _ = store.UserCredential(ctx, "ws-a", "user-1")
	assert.False(t, found)

	require.Error(t, store.SaveUserCredential(ctx, "ws-a", "", cred), "an actor is required")
}

func TestUserCredentialOnlyCountsForItsURLAndMode(t *testing.T) {
	settings := DefaultSettings()
	settings.BaseURL, settings.AuthMode = "https://windshift.example.com", AuthUserToken
	cred := UserCredential{V: credentialVersion, Kind: credentialToken, BaseURL: settings.BaseURL, Token: "crw"}
	assert.True(t, cred.usableWith(settings))

	moved := settings
	moved.BaseURL = "https://other.example.com"
	assert.False(t, cred.usableWith(moved), "never sent to another URL")

	oauth := settings
	oauth.AuthMode = AuthUserOAuth
	assert.False(t, cred.usableWith(oauth), "a token credential is not an OAuth one")

	shared := settings
	shared.AuthMode = AuthShared
	assert.False(t, cred.usableWith(shared), "shared mode never uses per-user credentials")

	empty := cred
	empty.Token = ""
	assert.False(t, empty.usableWith(settings))
}

// credentialFixture is a configured workspace in a given auth mode.
func credentialFixture(t *testing.T, mode AuthMode, serviceToken string) (*windshiftPlugin, *fakeHost) {
	t.Helper()
	host := newFakeHost(t)
	plugin := newWindshiftPlugin()
	plugin.SetHost(host)
	settings := DefaultSettings()
	settings.BaseURL, settings.WindshiftWorkspaceID, settings.AuthMode = "https://windshift.example.com", 7, mode
	store := plugin.store()
	require.NoError(t, store.SaveSettings(context.Background(), "ws-a", settings))
	if serviceToken != "" {
		require.NoError(t, store.SaveToken(context.Background(), "ws-a", serviceToken))
	}
	return plugin, host
}

func connectUser(t *testing.T, plugin *windshiftPlugin, actor, token string) {
	t.Helper()
	require.NoError(t, plugin.store().SaveUserCredential(context.Background(), "ws-a", actor, UserCredential{
		Kind: credentialToken, BaseURL: "https://windshift.example.com", Token: token,
	}))
}

func TestInteractiveCredentialPerMode(t *testing.T) {
	ctx := context.Background()

	plugin, _ := credentialFixture(t, AuthShared, "crw_workspace")
	connectUser(t, plugin, "user-1", "crw_ada") // ignored in shared mode
	cred, err := plugin.actorCredential(ctx, "ws-a", "user-1")
	require.NoError(t, err)
	assert.Equal(t, "crw_workspace", cred.token)
	assert.False(t, cred.perUser)

	plugin, _ = credentialFixture(t, AuthUserToken, "crw_service")
	connectUser(t, plugin, "user-1", "crw_ada")
	cred, err = plugin.actorCredential(ctx, "ws-a", "user-1")
	require.NoError(t, err)
	assert.Equal(t, "crw_ada", cred.token)
	assert.True(t, cred.perUser)

	_, err = plugin.actorCredential(ctx, "ws-a", "user-2")
	require.ErrorIs(t, err, ErrConnectRequired, "browsing never falls back to the service token")
	status, message := classifyError(err)
	assert.Equal(t, 409, status)
	assert.Contains(t, message, "Your Windshift connection")
}

func TestBackgroundCredentialUsesTheOwnerThenTheServiceToken(t *testing.T) {
	ctx := context.Background()
	link := TaskLink{LinkedBy: "user-1"}

	plugin, host := credentialFixture(t, AuthUserToken, "crw_service")
	connectUser(t, plugin, "user-1", "crw_ada")
	cred, err := plugin.backgroundCredential(ctx, "ws-a", "task-1", link)
	require.NoError(t, err)
	assert.Equal(t, "crw_ada", cred.token, "the user who linked the task")

	host.tasks["task-1"] = &pluginsdk.Task{ID: "task-1", CreatedBy: "user-2"}
	connectUser(t, plugin, "user-2", "crw_grace")
	cred, err = plugin.backgroundCredential(ctx, "ws-a", "task-1", TaskLink{})
	require.NoError(t, err)
	assert.Equal(t, "crw_grace", cred.token, "the task's creator when nobody is recorded as linking it")

	cred, err = plugin.backgroundCredential(ctx, "ws-a", "task-2", TaskLink{LinkedBy: "user-9"})
	require.NoError(t, err)
	assert.Equal(t, "crw_service", cred.token, "the service token when the owner has not connected")

	plugin, _ = credentialFixture(t, AuthUserToken, "")
	_, err = plugin.backgroundCredential(ctx, "ws-a", "task-2", TaskLink{LinkedBy: "user-9"})
	require.ErrorIs(t, err, ErrOwnerNotConnected)

	plugin, _ = credentialFixture(t, AuthShared, "crw_workspace")
	cred, err = plugin.backgroundCredential(ctx, "ws-a", "task-1", link)
	require.NoError(t, err)
	assert.Equal(t, "crw_workspace", cred.token)

	plugin, _ = credentialFixture(t, AuthShared, "")
	_, err = plugin.backgroundCredential(ctx, "ws-a", "task-1", link)
	require.ErrorIs(t, err, ErrNotConfigured)
}

func TestActorKeyIsStableAndOpaque(t *testing.T) {
	assert.Equal(t, actorKey("user-1"), actorKey("user-1"))
	assert.NotEqual(t, actorKey("user-1"), actorKey("user-2"))
	assert.False(t, strings.Contains(actorKey("user-1"), "user"))
	assert.Len(t, actorKey("user-1"), 64)
}
