package main

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOAuthCodeExchangeAndRefresh(t *testing.T) {
	client, calls := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"POST /api/oauth/token": reply(200, `{"access_token":"crw_access","token_type":"Bearer","expires_in":3600,"refresh_token":"rt_1","scope":"items:read"}`),
	})
	tokens, err := client.ExchangeOAuthCode(context.Background(), OAuthClient{ID: "kandev", Secret: "s3cret"}, "code-1", "https://kandev/cb", "verifier-1")
	require.NoError(t, err)
	assert.Equal(t, OAuthTokens{AccessToken: "crw_access", TokenType: "Bearer", ExpiresIn: 3600, RefreshToken: "rt_1", Scope: "items:read"}, *tokens)
	call := (*calls)[0]
	assert.Equal(t, "", call.Auth, "the token endpoint takes client credentials in the body, not a bearer token")
	assert.Equal(t, map[string]any{
		"grant_type": "authorization_code", "code": "code-1", "redirect_uri": "https://kandev/cb",
		"client_id": "kandev", "client_secret": "s3cret", "code_verifier": "verifier-1",
	}, call.Body)

	_, err = client.RefreshOAuth(context.Background(), OAuthClient{ID: "kandev", Secret: "s3cret"}, "rt_1")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"grant_type": "refresh_token", "refresh_token": "rt_1", "client_id": "kandev", "client_secret": "s3cret"}, (*calls)[1].Body)
}

func TestOAuthErrorsAreTyped(t *testing.T) {
	client, _ := fakeWindshift(t, map[string]func(http.ResponseWriter){
		"POST /api/oauth/token": reply(400, `{"error":"invalid_grant","error_description":"refresh_token has been revoked"}`),
	})
	_, err := client.RefreshOAuth(context.Background(), OAuthClient{ID: "kandev"}, "rt_old")
	var oe *OAuthError
	require.True(t, errors.As(err, &oe))
	assert.Equal(t, "invalid_grant", oe.Code)
	assert.True(t, oe.InvalidGrant())
	assert.NotContains(t, err.Error(), "rt_old")
}

func TestOAuthUserinfoAcceptsAnEnvelope(t *testing.T) {
	for name, body := range map[string]string{
		"bare":     `{"sub":"31","name":"Ada's Kandev agent","username":"ada-kandev"}`,
		"envelope": `{"data":{"sub":"31","name":"Ada's Kandev agent","username":"ada-kandev"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client, calls := fakeWindshift(t, map[string]func(http.ResponseWriter){"GET /api/oauth/userinfo": reply(200, body)})
			user, err := client.OAuthUserinfo(context.Background())
			require.NoError(t, err)
			assert.Equal(t, "Ada's Kandev agent", user.Name)
			assert.Equal(t, "Bearer crw_test", (*calls)[0].Auth)
		})
	}
}
