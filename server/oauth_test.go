package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testRedirect = "https://kandev.example.com/api/plugins/kandev-plugin-windshift/webhooks/oauth-callback"

func oauthRoutes() map[string]func(http.ResponseWriter) {
	return map[string]func(http.ResponseWriter){
		"POST /api/oauth/token":     reply(200, `{"access_token":"crw_access","token_type":"Bearer","expires_in":3600,"refresh_token":"rt_1"}`),
		"GET /api/oauth/userinfo":   reply(200, `{"sub":"31","name":"Ada's Kandev agent","username":"ada-kandev"}`),
		"GET /rest/api/v2/users/me": reply(200, `{"data":{"id":31,"username":"ada-kandev","full_name":"Ada's Kandev agent"}}`),
	}
}

func oauthSettings(token string, extra map[string]any) map[string]any {
	body := settingsBody(token)
	settings := body["settings"].(map[string]any)
	settings["auth_mode"] = "user_oauth"
	settings["oauth_client_id"] = "kandev"
	settings["oauth_redirect_uri"] = testRedirect
	body["oauth_client_secret"] = "s3cret"
	for k, v := range extra {
		body[k] = v
	}
	return body
}

// oauthFixture is a workspace in OAuth mode with a service token.
func oauthFixture(t *testing.T) *actionFixture {
	t.Helper()
	f := newActionFixture(t, oauthRoutes())
	status, out := f.invokeAs(t, "admin", "settings.save", "ws-a", "", oauthSettings("crw_service", nil))
	require.Equal(t, 200, status, out)
	return f
}

func (f *actionFixture) callback(t *testing.T, method, query string) *pluginsdk.WebhookResponse {
	t.Helper()
	resp, err := f.plugin.HandleWebhook(context.Background(), &pluginsdk.WebhookRequest{WebhookKey: "oauth-callback", Method: method, Query: query})
	require.NoError(t, err)
	return resp
}

func startOAuth(t *testing.T, f *actionFixture, actor string) url.Values {
	t.Helper()
	status, out := f.invokeAs(t, actor, "me.oauth.start", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	u, err := url.Parse(out["authorize_url"].(string))
	require.NoError(t, err)
	return u.Query()
}

func TestOAuthSettingsNeedAClientAndKeepTheSecretWriteOnly(t *testing.T) {
	f := newActionFixture(t, oauthRoutes())
	status, out := f.invokeAs(t, "admin", "settings.save", "ws-a", "", oauthSettings("crw_service", map[string]any{"oauth_client_secret": ""}))
	assert.Equal(t, 400, status, out)
	assert.Contains(t, out["error"], "client secret")

	missingID := oauthSettings("crw_service", nil)
	missingID["settings"].(map[string]any)["oauth_client_id"] = ""
	status, _ = f.invokeAs(t, "admin", "settings.save", "ws-a", "", missingID)
	assert.Equal(t, 400, status)

	badRedirect := oauthSettings("crw_service", nil)
	badRedirect["settings"].(map[string]any)["oauth_redirect_uri"] = "javascript:alert(1)"
	status, _ = f.invokeAs(t, "admin", "settings.save", "ws-a", "", badRedirect)
	assert.Equal(t, 400, status)

	status, out = f.invokeAs(t, "admin", "settings.save", "ws-a", "", oauthSettings("crw_service", nil))
	require.Equal(t, 200, status, out)
	assert.Equal(t, true, out["oauth_secret_set"])
	assert.NotContains(t, mustJSON(t, out), "s3cret")

	// A blank secret keeps the stored one for the same URL.
	status, out = f.invokeAs(t, "admin", "settings.save", "ws-a", "", oauthSettings("", map[string]any{"oauth_client_secret": ""}))
	require.Equal(t, 200, status, out)
	secret, _, _ := f.host.GetSecret(context.Background(), oauthClientSecretKey("ws-a"))
	assert.Equal(t, "s3cret", secret)

	status, _ = f.invokeAs(t, "admin", "settings.disconnect", "ws-a", "", nil)
	require.Equal(t, 200, status)
	_, found, _ := f.host.GetSecret(context.Background(), oauthClientSecretKey("ws-a"))
	assert.False(t, found, "disconnect forgets the client secret")
}

func TestOAuthStartBuildsAPKCEAuthorizeURL(t *testing.T) {
	f := oauthFixture(t)
	status, out := f.invokeAs(t, "user-1", "me.oauth.start", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	u, err := url.Parse(out["authorize_url"].(string))
	require.NoError(t, err)
	assert.Equal(t, "https", u.Scheme)
	assert.Equal(t, "windshift.example.com", u.Host)
	assert.Equal(t, "/oauth/authorize", u.Path)
	q := u.Query()
	assert.Equal(t, "code", q.Get("response_type"))
	assert.Equal(t, "kandev", q.Get("client_id"))
	assert.Equal(t, testRedirect, q.Get("redirect_uri"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.Len(t, q.Get("code_challenge"), 43)
	assert.Contains(t, q.Get("scope"), "items:write")
	assert.True(t, strings.HasPrefix(q.Get("state"), "ws-a."))
	assert.NotContains(t, out["authorize_url"], "s3cret")

	status, out = f.invokeAs(t, "user-1", "me.oauth.start", "ws-b", "", nil)
	assert.Equal(t, 409, status, out)
}

func TestOAuthCallbackConnectsTheUserWhoStarted(t *testing.T) {
	f := oauthFixture(t)
	q := startOAuth(t, f, "user-1")

	resp := f.callback(t, http.MethodGet, url.Values{"code": {"code-1"}, "state": {q.Get("state")}}.Encode())
	assert.Equal(t, int32(200), resp.Status)
	assert.Contains(t, string(resp.Body), "connected")
	assert.Equal(t, "default-src 'none'", resp.Headers["Content-Security-Policy"])
	assert.Equal(t, "no-store", resp.Headers["Cache-Control"])
	assert.Equal(t, "no-referrer", resp.Headers["Referrer-Policy"])
	assert.NotContains(t, string(resp.Body), "crw_access")

	exchange := f.lastCall("/api/oauth/token")
	verifier := exchange.Body["code_verifier"].(string)
	sum := sha256.Sum256([]byte(verifier))
	assert.Equal(t, base64.RawURLEncoding.EncodeToString(sum[:]), q.Get("code_challenge"), "PKCE verifier matches the challenge")
	assert.Equal(t, testRedirect, exchange.Body["redirect_uri"])
	assert.Equal(t, "s3cret", exchange.Body["client_secret"])

	cred, found, err := f.plugin.store().UserCredential(context.Background(), "ws-a", "user-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, credentialOAuth, cred.Kind)
	assert.Equal(t, "crw_access", cred.AccessToken)
	assert.Equal(t, "rt_1", cred.RefreshToken)
	assert.Equal(t, "Ada's Kandev agent", cred.WindshiftUserName)

	status, out := f.invokeAs(t, "user-1", "me.connection.get", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, true, out["connected"])
	assert.Equal(t, "oauth", out["kind"])
	assert.Equal(t, true, out["oauth_ready"])

	status, out = f.invokeAs(t, "user-1", "items.list", "ws-a", "", nil)
	require.Equal(t, 200, status, out)
	assert.Equal(t, "crw_access", *f.token, "the user browses with their own OAuth token")
}

func TestOAuthCallbackIsSingleUseAndRefusesTheUnexpected(t *testing.T) {
	f := oauthFixture(t)
	q := startOAuth(t, f, "user-1")
	good := url.Values{"code": {"code-1"}, "state": {q.Get("state")}}.Encode()

	assert.Equal(t, int32(405), f.callback(t, http.MethodPost, good).Status)
	resp, err := f.plugin.HandleWebhook(context.Background(), &pluginsdk.WebhookRequest{WebhookKey: "other", Method: http.MethodGet, Query: good})
	require.NoError(t, err)
	assert.Equal(t, int32(404), resp.Status)

	unknown := f.callback(t, http.MethodGet, url.Values{"code": {"c"}, "state": {"ws-a.forged"}}.Encode())
	assert.Equal(t, int32(400), unknown.Status)
	assert.NotContains(t, string(unknown.Body), "forged", "query values are never echoed")

	assert.Equal(t, int32(200), f.callback(t, http.MethodGet, good).Status)
	assert.Equal(t, int32(400), f.callback(t, http.MethodGet, good).Status, "a state works once")

	denied := startOAuth(t, f, "user-2")
	resp = f.callback(t, http.MethodGet, url.Values{"error": {"access_denied"}, "state": {denied.Get("state")}}.Encode())
	assert.Equal(t, int32(400), resp.Status)
	_, found, _ := f.plugin.store().UserCredential(context.Background(), "ws-a", "user-2")
	assert.False(t, found)
}

func TestOAuthCallbackWritesNoStateForUnknownStates(t *testing.T) {
	f := oauthFixture(t)
	resp := f.callback(t, http.MethodGet, url.Values{"code": {"c"}, "state": {"ws-other.forged"}}.Encode())
	assert.Equal(t, int32(400), resp.Status)
	f.host.mu.Lock()
	_, found := f.host.state[stateKey(stateScopeWorkspace, "ws-other", oauthPendingKey)]
	f.host.mu.Unlock()
	assert.False(t, found, "the public callback must not create state for any workspace id it is sent")
}

func TestOAuthStateExpires(t *testing.T) {
	f := oauthFixture(t)
	q := startOAuth(t, f, "user-1")
	f.plugin.now = func() time.Time { return time.Date(2026, 11, 29, 12, 11, 0, 0, time.UTC) }
	resp := f.callback(t, http.MethodGet, url.Values{"code": {"c"}, "state": {q.Get("state")}}.Encode())
	assert.Equal(t, int32(400), resp.Status)
}

func connectOAuth(t *testing.T, f *actionFixture, actor string, expiresAt time.Time) {
	t.Helper()
	require.NoError(t, f.plugin.store().SaveUserCredential(context.Background(), "ws-a", actor, UserCredential{
		Kind: credentialOAuth, BaseURL: "https://windshift.example.com", AccessToken: "crw_old", RefreshToken: "rt_old",
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
	}))
}

func TestOAuthRefreshesAnExpiringTokenOnceForConcurrentCallers(t *testing.T) {
	f := oauthFixture(t)
	connectOAuth(t, f, "user-1", f.plugin.now().Add(time.Minute))

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.plugin.actorCredential(context.Background(), "ws-a", "user-1")
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, f.posts("/api/oauth/token"), "a rotating refresh token is used once")
	assert.Equal(t, "rt_old", f.lastCall("/api/oauth/token").Body["refresh_token"])
	cred, _, _ := f.plugin.store().UserCredential(context.Background(), "ws-a", "user-1")
	assert.Equal(t, "crw_access", cred.AccessToken)
	assert.Equal(t, "rt_1", cred.RefreshToken)

	c, err := f.plugin.actorCredential(context.Background(), "ws-a", "user-1")
	require.NoError(t, err)
	assert.Equal(t, "crw_access", c.token)
	assert.Equal(t, 1, f.posts("/api/oauth/token"), "a fresh token is not refreshed")
}

func TestOAuthRevokedRefreshTokenAsksTheUserToReconnect(t *testing.T) {
	f := newActionFixture(t, oauthRoutes(), map[string]func(http.ResponseWriter){
		"POST /api/oauth/token": reply(400, `{"error":"invalid_grant","error_description":"refresh_token has been revoked"}`),
	})
	status, out := f.invokeAs(t, "admin", "settings.save", "ws-a", "", oauthSettings("crw_service", nil))
	require.Equal(t, 200, status, out)
	connectOAuth(t, f, "user-1", f.plugin.now().Add(-time.Hour))

	_, err := f.plugin.actorCredential(context.Background(), "ws-a", "user-1")
	require.ErrorIs(t, err, ErrConnectRequired)
	_, found, _ := f.plugin.store().UserCredential(context.Background(), "ws-a", "user-1")
	assert.False(t, found, "the revoked credential is forgotten")
}

func TestOAuthModeUsesTheUsersMeChoice(t *testing.T) {
	f := oauthFixture(t)
	connectOAuth(t, f, "user-1", f.plugin.now().Add(time.Hour))
	status, out := f.invokeAs(t, "user-1", "items.list", "ws-a", "", map[string]any{"me_user_id": 5, "me_base_url": "https://windshift.example.com", "view": map[string]any{"assignee": "me"}})
	require.Equal(t, 200, status, out)
	query, _ := url.ParseQuery(f.lastCall("/rest/api/v2/items").Query)
	assert.Equal(t, "assignee = 5 AND statusCompleted = false", query.Get("ql"), "an OAuth token's currentUser() is the agent, so the user's choice applies")
}

func TestTheOAuthCallbackIsADeclaredWebhook(t *testing.T) {
	raw, err := os.ReadFile("../manifest.yaml")
	require.NoError(t, err)
	assert.Regexp(t, regexp.MustCompile(`webhooks:\s+- key: "oauth-callback"`), string(raw), "Kandev only relays declared webhooks")
}

// oauthFixtureWithToken is oauthFixture with a custom token endpoint answer.
func oauthFixtureWithToken(t *testing.T, tokenReply func(http.ResponseWriter)) *actionFixture {
	t.Helper()
	f := newActionFixture(t, oauthRoutes(), map[string]func(http.ResponseWriter){"POST /api/oauth/token": tokenReply})
	status, out := f.invokeAs(t, "admin", "settings.save", "ws-a", "", oauthSettings("crw_service", nil))
	require.Equal(t, 200, status, out)
	return f
}

func TestOAuthRejectedClientKeepsTheUsersGrant(t *testing.T) {
	// Windshift answers 401 invalid_client for a wrong client id or secret,
	// and 400 invalid_grant for a revoked refresh token.
	f := oauthFixtureWithToken(t, reply(401, `{"error":"invalid_client","error_description":"bad secret"}`))
	connectOAuth(t, f, "user-1", f.plugin.now().Add(-time.Hour))

	status, out := f.invokeAs(t, "user-1", "items.list", "ws-a", "", map[string]any{})
	assert.Equal(t, 502, status)
	assert.Contains(t, out["error"], "OAuth client")
	cred, found, _ := f.plugin.store().UserCredential(context.Background(), "ws-a", "user-1")
	require.True(t, found, "a setup problem must not sign every user out")
	assert.Equal(t, "rt_old", cred.RefreshToken)
}

func TestOAuthRefreshOutageKeepsTheCredential(t *testing.T) {
	f := oauthFixtureWithToken(t, reply(503, `{"error":"server_error"}`))
	connectOAuth(t, f, "user-1", f.plugin.now().Add(-time.Hour))

	status, _ := f.invokeAs(t, "user-1", "items.list", "ws-a", "", map[string]any{})
	assert.Equal(t, 502, status, "a Windshift outage is a gateway error, not an internal one")
	_, found, _ := f.plugin.store().UserCredential(context.Background(), "ws-a", "user-1")
	assert.True(t, found)
}

func TestOAuthCallbackExplainsAnOutageAndARejectedClient(t *testing.T) {
	outage := oauthFixtureWithToken(t, reply(500, `{"error":"server_error"}`))
	q := startOAuth(t, outage, "user-1")
	resp := outage.callback(t, http.MethodGet, url.Values{"code": {"c"}, "state": {q.Get("state")}}.Encode())
	assert.Equal(t, int32(502), resp.Status)
	assert.Contains(t, string(resp.Body), "could not be completed")

	rejected := oauthFixtureWithToken(t, reply(401, `{"error":"invalid_client"}`))
	q = startOAuth(t, rejected, "user-1")
	resp = rejected.callback(t, http.MethodGet, url.Values{"code": {"c"}, "state": {q.Get("state")}}.Encode())
	assert.Equal(t, int32(400), resp.Status)
	assert.Contains(t, string(resp.Body), "administrator")
}
