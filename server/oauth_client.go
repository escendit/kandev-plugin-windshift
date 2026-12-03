package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// oauthPrefix is where Windshift serves OAuth; it is not part of REST v2.
const oauthPrefix = "/api/oauth"

// OAuthClient is the OAuth client a Windshift administrator registered for
// Kandev.
type OAuthClient struct {
	ID     string
	Secret string
}

// OAuthTokens is a token endpoint answer (RFC 6749 section 5.1).
type OAuthTokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// OAuthUser is what Windshift's userinfo returns. With an OAuth token this
// is the per-user agent Windshift issued the token to, not the human.
type OAuthUser struct {
	Sub      string `json:"sub"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

// OAuthError is a token endpoint error (RFC 6749 section 5.2).
type OAuthError struct {
	Status      int
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *OAuthError) Error() string {
	msg := fmt.Sprintf("windshift oauth: HTTP %d %s", e.Status, e.Code)
	if e.Description != "" {
		msg += ": " + e.Description
	}
	return msg
}

// InvalidGrant reports whether the code or refresh token is no longer
// usable, so the user has to sign in again.
func (e *OAuthError) InvalidGrant() bool { return e.Code == "invalid_grant" }

// InvalidClient reports whether Windshift refused the client id or secret:
// a setup problem, not the user's grant.
func (e *OAuthError) InvalidClient() bool {
	return e.Code == "invalid_client" || e.Status == http.StatusUnauthorized
}

// errOAuthClientRejected answers actions while Windshift refuses the
// workspace's OAuth client.
var errOAuthClientRejected error = &actionError{
	status:  http.StatusBadGateway,
	message: "Windshift did not accept Kandev's OAuth client. Ask a Kandev administrator to check the client id and secret.",
}

// ExchangeOAuthCode trades an authorization code and its PKCE verifier for
// tokens.
func (c *WindshiftClient) ExchangeOAuthCode(ctx context.Context, client OAuthClient, code, redirectURI, verifier string) (*OAuthTokens, error) {
	return c.oauthToken(ctx, map[string]string{
		"grant_type": "authorization_code", "code": code, "redirect_uri": redirectURI,
		"client_id": client.ID, "client_secret": client.Secret, "code_verifier": verifier,
	})
}

// RefreshOAuth trades a refresh token for new tokens. Windshift rotates
// refresh tokens and revokes the whole family when one is replayed, so a
// refresh token must only ever be sent once.
func (c *WindshiftClient) RefreshOAuth(ctx context.Context, client OAuthClient, refreshToken string) (*OAuthTokens, error) {
	return c.oauthToken(ctx, map[string]string{
		"grant_type": "refresh_token", "refresh_token": refreshToken,
		"client_id": client.ID, "client_secret": client.Secret,
	})
}

// oauthToken posts to the token endpoint. Client credentials go in the JSON
// body, never in the URL, and no bearer token is sent.
func (c *WindshiftClient) oauthToken(ctx context.Context, params map[string]string) (*OAuthTokens, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("windshift oauth: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+oauthPrefix+"/token", bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("windshift oauth: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	body, status, err := c.send(req)
	if err != nil {
		return nil, err
	}
	if status < 200 || status > 299 {
		oe := &OAuthError{Status: status}
		_ = json.Unmarshal(body, oe)
		if len(oe.Description) > 300 {
			oe.Description = oe.Description[:300]
		}
		return nil, oe
	}
	var tokens OAuthTokens
	if err := decodeMaybeEnveloped(body, &tokens, func() bool { return tokens.AccessToken != "" }); err != nil {
		return nil, fmt.Errorf("windshift oauth: decode token response: %w", err)
	}
	if tokens.AccessToken == "" {
		return nil, fmt.Errorf("windshift oauth: the token response has no access token")
	}
	return &tokens, nil
}

// OAuthUserinfo reads who the client's token belongs to.
func (c *WindshiftClient) OAuthUserinfo(ctx context.Context) (*OAuthUser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+oauthPrefix+"/userinfo", nil)
	if err != nil {
		return nil, fmt.Errorf("windshift oauth: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	body, status, err := c.send(req)
	if err != nil {
		return nil, err
	}
	if status < 200 || status > 299 {
		return nil, parseAPIError(status, body)
	}
	var user OAuthUser
	if err := decodeMaybeEnveloped(body, &user, func() bool { return user.Sub != "" }); err != nil {
		return nil, fmt.Errorf("windshift oauth: decode userinfo: %w", err)
	}
	return &user, nil
}

func (c *WindshiftClient) send(req *http.Request) ([]byte, int, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("windshift oauth: %s %s: %w", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return nil, 0, fmt.Errorf("windshift oauth: read response: %w", err)
	}
	return body, resp.StatusCode, nil
}

// decodeMaybeEnveloped decodes a bare object, or one wrapped in Windshift's
// {"data": …} envelope when the bare decode left it empty.
func decodeMaybeEnveloped(raw []byte, out any, filled func() bool) error {
	if err := json.Unmarshal(raw, out); err != nil {
		return err
	}
	if filled() {
		return nil
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) == nil && len(envelope.Data) > 0 {
		return json.Unmarshal(envelope.Data, out)
	}
	return nil
}
