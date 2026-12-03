package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

const (
	// oauthCallbackKey is the manifest webhook Windshift redirects to.
	oauthCallbackKey = "oauth-callback"
	// oauthStateTTL bounds how long a started sign-in can be finished.
	oauthStateTTL = 10 * time.Minute
	// oauthRefreshSkew refreshes access tokens this long before they expire.
	oauthRefreshSkew = 2 * time.Minute
	// maxPendingOAuth bounds the sign-ins kept per workspace.
	maxPendingOAuth = 50
	oauthPendingKey = "oauth_pending"
)

// oauthScopes are requested at sign-in: the plugin's token scopes.
var oauthScopes = []string{"items:read", "items:write", "workspaces:read", "time:read", "time:write", "users:read"}

func oauthClientSecretKey(workspaceID string) string {
	return "workspace." + workspaceID + ".oauth_client_secret"
}

// OAuthClientSecret reads the workspace's OAuth client secret.
func (s Store) OAuthClientSecret(ctx context.Context, workspaceID string) (string, error) {
	secret, found, err := s.Host.GetSecret(ctx, oauthClientSecretKey(workspaceID))
	if err != nil || !found {
		return "", err
	}
	return secret, nil
}

// oauthReady reports whether users can sign in.
func (p *windshiftPlugin) oauthReady(ctx context.Context, workspaceID string, settings WorkspaceSettings) (bool, error) {
	if settings.Mode() != AuthUserOAuth || settings.OAuthClientID == "" || settings.OAuthRedirectURI == "" {
		return false, nil
	}
	secret, err := p.store().OAuthClientSecret(ctx, workspaceID)
	return secret != "", err
}

// oauthPending lists started sign-ins of a workspace, in Host state.
type oauthPending struct {
	Entries []oauthPendingEntry `json:"entries"`
}

// oauthPendingEntry is one started sign-in. StateHash is the SHA-256 of the
// random part of the state, so the stored value cannot finish a sign-in.
type oauthPendingEntry struct {
	StateHash   string `json:"state_hash"`
	ActorID     string `json:"actor_id"`
	Verifier    string `json:"verifier"`
	BaseURL     string `json:"base_url"`
	RedirectURI string `json:"redirect_uri"`
	ExpiresAt   string `json:"expires_at"`
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashState(random string) string {
	sum := sha256.Sum256([]byte(random))
	return hex.EncodeToString(sum[:])
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// meOAuthStart begins the caller's Windshift sign-in and returns the URL to
// open. The state carries the workspace id so the callback finds it.
func (p *windshiftPlugin) meOAuthStart(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotConfigured
	}
	if settings.Mode() != AuthUserOAuth {
		return nil, &actionError{status: http.StatusConflict, message: "this workspace does not use Windshift sign-in"}
	}
	ready, err := p.oauthReady(ctx, actx.WorkspaceID, settings)
	if err != nil {
		return nil, err
	}
	if !ready {
		return nil, &actionError{status: http.StatusConflict, message: "ask a Kandev administrator to finish the Windshift sign-in setup"}
	}
	random, err := randomToken()
	if err != nil {
		return nil, err
	}
	verifier, err := randomToken()
	if err != nil {
		return nil, err
	}
	entry := oauthPendingEntry{
		StateHash: hashState(random), ActorID: actx.ActorID, Verifier: verifier,
		BaseURL: settings.BaseURL, RedirectURI: settings.OAuthRedirectURI,
		ExpiresAt: p.now().Add(oauthStateTTL).UTC().Format(time.RFC3339),
	}
	p.oauthMu.Lock()
	err = p.updatePending(ctx, actx.WorkspaceID, func(list *oauthPending) { list.Entries = append(list.Entries, entry) })
	p.oauthMu.Unlock()
	if err != nil {
		return nil, err
	}
	q := url.Values{
		"response_type": {"code"}, "client_id": {settings.OAuthClientID}, "redirect_uri": {settings.OAuthRedirectURI},
		"scope": {strings.Join(oauthScopes, " ")}, "state": {actx.WorkspaceID + "." + random},
		"code_challenge": {pkceChallenge(verifier)}, "code_challenge_method": {"S256"},
	}
	return map[string]any{"authorize_url": settings.BaseURL + "/oauth/authorize?" + q.Encode()}, nil
}

// updatePending edits the workspace's started sign-ins, dropping expired
// ones and the oldest beyond maxPendingOAuth. Callers hold oauthMu. Nothing
// is written when nothing changed: the public callback reaches this with any
// workspace id, and must not create or rewrite state for it.
func (p *windshiftPlugin) updatePending(ctx context.Context, workspaceID string, edit func(*oauthPending)) error {
	store := p.store()
	var list oauthPending
	if _, err := store.get(ctx, stateScopeWorkspace, workspaceID, oauthPendingKey, &list); err != nil {
		return err
	}
	before := slices.Clone(list.Entries)
	edit(&list)
	now := p.now()
	kept := list.Entries[:0]
	for _, e := range list.Entries {
		if exp, err := time.Parse(time.RFC3339, e.ExpiresAt); err == nil && now.Before(exp) {
			kept = append(kept, e)
		}
	}
	if n := len(kept) - maxPendingOAuth; n > 0 {
		kept = kept[n:]
	}
	if slices.Equal(kept, before) {
		return nil
	}
	list.Entries = kept
	return store.put(ctx, stateScopeWorkspace, workspaceID, oauthPendingKey, list)
}

// takePending removes and returns the started sign-in for a state, if it is
// known and not expired. A state works once.
func (p *windshiftPlugin) takePending(ctx context.Context, workspaceID, random string) (oauthPendingEntry, bool, error) {
	p.oauthMu.Lock()
	defer p.oauthMu.Unlock()
	hash := hashState(random)
	var found oauthPendingEntry
	var ok bool
	err := p.updatePending(ctx, workspaceID, func(list *oauthPending) {
		for i, e := range list.Entries {
			if e.StateHash == hash {
				found, ok = e, true
				list.Entries = append(list.Entries[:i], list.Entries[i+1:]...)
				return
			}
		}
	})
	// updatePending already dropped it when it had expired.
	if ok {
		if exp, perr := time.Parse(time.RFC3339, found.ExpiresAt); perr != nil || !p.now().Before(exp) {
			ok = false
		}
	}
	return found, ok, err
}

// HandleWebhook serves the OAuth callback Windshift redirects the browser
// to. It answers with a fixed page and never echoes query values.
func (p *windshiftPlugin) HandleWebhook(ctx context.Context, req *pluginsdk.WebhookRequest) (*pluginsdk.WebhookResponse, error) {
	if req.WebhookKey != oauthCallbackKey {
		return &pluginsdk.WebhookResponse{Status: http.StatusNotFound}, nil
	}
	if req.Method != http.MethodGet {
		return callbackPage(http.StatusMethodNotAllowed, "This address only accepts the Windshift sign-in redirect."), nil
	}
	if p.Host() == nil {
		return callbackPage(http.StatusServiceUnavailable, "Kandev is still starting. Try again in a moment."), nil
	}
	if err := p.finishOAuth(ctx, req.Query); err != nil {
		var fail *callbackFailure
		if errors.As(err, &fail) {
			return callbackPage(http.StatusBadRequest, fail.message), nil
		}
		log.Printf("windshift: oauth callback: %v", err)
		return callbackPage(http.StatusBadGateway, "Windshift sign-in could not be completed. Start again from Kandev."), nil
	}
	return callbackPage(http.StatusOK, "Your Windshift account is connected. You can close this tab and return to Kandev."), nil
}

// callbackFailure is a sign-in the user has to start again.
type callbackFailure struct{ message string }

func (f *callbackFailure) Error() string { return f.message }

var errSignInExpired = &callbackFailure{"This sign-in link expired or was already used. Start again from Kandev."}

func (p *windshiftPlugin) finishOAuth(ctx context.Context, rawQuery string) error {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return errSignInExpired
	}
	state := q.Get("state")
	dot := strings.LastIndex(state, ".")
	if dot <= 0 || dot == len(state)-1 {
		return errSignInExpired
	}
	workspaceID, random := state[:dot], state[dot+1:]
	entry, ok, err := p.takePending(ctx, workspaceID, random)
	if err != nil {
		return err
	}
	if !ok {
		return errSignInExpired
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		return &callbackFailure{"Windshift did not grant access. Start again from Kandev if you want to connect."}
	}
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, workspaceID)
	if err != nil {
		return err
	}
	// The setup must still be the one the sign-in started with.
	if !found || settings.Mode() != AuthUserOAuth || settings.BaseURL != entry.BaseURL || settings.OAuthRedirectURI != entry.RedirectURI {
		return &callbackFailure{"The Windshift sign-in settings changed. Start again from Kandev."}
	}
	secret, err := store.OAuthClientSecret(ctx, workspaceID)
	if err != nil {
		return err
	}
	tokens, err := p.newClient(settings.BaseURL, "").ExchangeOAuthCode(ctx, OAuthClient{ID: settings.OAuthClientID, Secret: secret}, q.Get("code"), entry.RedirectURI, entry.Verifier)
	var oe *OAuthError
	if errors.As(err, &oe) && oe.InvalidClient() {
		log.Printf("windshift: oauth code exchange: %v", err)
		return &callbackFailure{"Windshift did not accept Kandev's OAuth client. Ask a Kandev administrator to check the client id and secret."}
	}
	if errors.As(err, &oe) && oe.Status < http.StatusInternalServerError {
		log.Printf("windshift: oauth code exchange: %v", err)
		return &callbackFailure{"Windshift refused the sign-in. Start again from Kandev."}
	}
	if err != nil {
		return err
	}
	cred := p.oauthCredential(settings.BaseURL, tokens, UserCredential{})
	// The name is for display only: it is the agent Windshift issued the
	// token to.
	if user, err := p.newClient(settings.BaseURL, tokens.AccessToken).OAuthUserinfo(ctx); err == nil {
		cred.WindshiftUserName = user.Name
	}
	if err := store.SaveUserCredential(ctx, workspaceID, entry.ActorID, cred); err != nil {
		return err
	}
	p.facets.forget(workspaceID)
	return nil
}

// oauthCredential builds a stored credential from a token answer, keeping
// what the answer leaves out from prev.
func (p *windshiftPlugin) oauthCredential(baseURL string, tokens *OAuthTokens, prev UserCredential) UserCredential {
	cred := prev
	cred.Kind, cred.BaseURL, cred.AccessToken = credentialOAuth, baseURL, tokens.AccessToken
	if tokens.RefreshToken != "" {
		cred.RefreshToken = tokens.RefreshToken
	}
	cred.ExpiresAt = ""
	if tokens.ExpiresIn > 0 {
		cred.ExpiresAt = p.now().Add(time.Duration(tokens.ExpiresIn) * time.Second).UTC().Format(time.RFC3339)
	}
	return cred
}

// expiresSoon reports whether an OAuth access token needs refreshing.
func (p *windshiftPlugin) expiresSoon(cred UserCredential) bool {
	if cred.Kind != credentialOAuth || cred.ExpiresAt == "" {
		return false
	}
	exp, err := time.Parse(time.RFC3339, cred.ExpiresAt)
	return err != nil || !p.now().Add(oauthRefreshSkew).Before(exp)
}

// refreshOAuth refreshes an actor's OAuth credential. One refresh runs per
// user and workspace at a time, and it re-reads the credential first: a
// second refresh with the same rotating refresh token would make Windshift
// revoke the whole token family. A refused refresh forgets the credential.
func (p *windshiftPlugin) refreshOAuth(ctx context.Context, workspaceID, actorID string, settings WorkspaceSettings) (UserCredential, bool, error) {
	defer p.oauthLocks.lock(workspaceID + "|" + actorKey(actorID))()
	store := p.store()
	cred, found, err := store.UserCredential(ctx, workspaceID, actorID)
	if err != nil || !found || !cred.usableWith(settings) {
		return UserCredential{}, false, err
	}
	if !p.expiresSoon(cred) {
		return cred, true, nil
	}
	if cred.RefreshToken == "" {
		return UserCredential{}, false, store.DeleteUserCredential(ctx, workspaceID, actorID)
	}
	secret, err := store.OAuthClientSecret(ctx, workspaceID)
	if err != nil {
		return UserCredential{}, false, err
	}
	tokens, err := p.newClient(settings.BaseURL, "").RefreshOAuth(ctx, OAuthClient{ID: settings.OAuthClientID, Secret: secret}, cred.RefreshToken)
	var oe *OAuthError
	if errors.As(err, &oe) && oe.InvalidGrant() {
		log.Printf("windshift: oauth refresh refused; the user has to sign in again: %v", err)
		return UserCredential{}, false, store.DeleteUserCredential(ctx, workspaceID, actorID)
	}
	if errors.As(err, &oe) && oe.InvalidClient() {
		// The workspace's client id or secret is wrong (rotated in
		// Windshift, say). The user's grant is still good: keep it so it
		// works again once an administrator fixes the setup.
		log.Printf("windshift: oauth refresh: %v", err)
		return UserCredential{}, false, errOAuthClientRejected
	}
	if err != nil {
		return UserCredential{}, false, err
	}
	next := p.oauthCredential(settings.BaseURL, tokens, cred)
	if err := store.SaveUserCredential(ctx, workspaceID, actorID, next); err != nil {
		return UserCredential{}, false, err
	}
	next.V = credentialVersion
	return next, true, nil
}

// callbackPage is the fixed page the browser sees after signing in.
func callbackPage(status int, message string) *pluginsdk.WebhookResponse {
	body := "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Windshift sign-in</title></head>" +
		"<body style=\"font-family:system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem\"><h1>Windshift sign-in</h1><p>" +
		message + "</p></body></html>"
	return &pluginsdk.WebhookResponse{
		Status: int32(status),
		Headers: map[string]string{
			"Content-Type":            "text/html; charset=utf-8",
			"Content-Security-Policy": "default-src 'none'",
			"Cache-Control":           "no-store",
			"Referrer-Policy":         "no-referrer",
			"X-Content-Type-Options":  "nosniff",
		},
		Body: []byte(body),
	}
}
