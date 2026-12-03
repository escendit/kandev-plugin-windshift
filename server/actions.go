package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

const (
	healthKey     = "health"
	itemsPageSize = 50
	// liveStatusTimeout bounds the extra Windshift read when the task panel
	// opens, so a slow instance cannot hold up the panel.
	liveStatusTimeout = 5 * time.Second
)

// actionError is a safe, user-facing failure with an HTTP status.
type actionError struct {
	status  int
	message string
}

func (e *actionError) Error() string { return e.message }

func badRequest(format string, args ...any) error {
	return &actionError{status: http.StatusBadRequest, message: fmt.Sprintf(format, args...)}
}

type actionFunc func(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error)

func (p *windshiftPlugin) actions() map[string]actionFunc {
	return map[string]actionFunc{
		"settings.get":            p.settingsGet,
		"settings.save":           p.settingsSave,
		"settings.check":          p.settingsCheck,
		"settings.disconnect":     p.settingsDisconnect,
		"settings.enabled":        p.settingsEnabled,
		"settings.enable":         p.settingsEnable,
		"windshift.workspaces":    p.windshiftWorkspaces,
		"windshift.statuses":      p.windshiftStatuses,
		"windshift.time_projects": p.windshiftTimeProjects,
		"items.list":              p.itemsList,
		"items.draft":             p.itemsDraft,
		"items.facets":            p.itemsFacets,
		"task.get":                p.taskGet,
		"task.link":               p.taskLink,
		"task.unlink":             p.taskUnlink,
		"task.transitions":        p.taskTransitions,
		"task.close":              p.taskClose,
		"task.book":               p.taskBook,
		"me.connection.get":       p.meConnectionGet,
		"me.token.save":           p.meTokenSave,
		"me.disconnect":           p.meDisconnect,
		"me.oauth.start":          p.meOAuthStart,
	}
}

// HandleAction serves the manifest's declared actions. Kandev has already
// authenticated the caller and verified the workspace and task selectors.
func (p *windshiftPlugin) HandleAction(ctx context.Context, req *pluginsdk.PluginActionRequest) (*pluginsdk.PluginActionResponse, error) {
	fn, ok := p.actions()[req.ActionKey]
	if !ok {
		return jsonResponse(http.StatusNotFound, map[string]string{"error": "unknown action"}), nil
	}
	if p.Host() == nil {
		return jsonResponse(http.StatusServiceUnavailable, map[string]string{"error": "plugin host is not ready"}), nil
	}
	if req.Context.WorkspaceID == "" {
		return jsonResponse(http.StatusBadRequest, map[string]string{"error": "a workspace is required"}), nil
	}
	if strings.HasPrefix(req.ActionKey, "task.") && req.Context.TaskID == "" {
		return jsonResponse(http.StatusBadRequest, map[string]string{"error": "a task is required"}), nil
	}
	result, err := p.gate(ctx, req.ActionKey, req.Context)
	if err == nil && result == nil {
		result, err = fn(ctx, req.Context, req.Body)
	}
	if err != nil {
		status, message := classifyError(err)
		return jsonResponse(status, map[string]string{"error": message}), nil
	}
	return jsonResponse(http.StatusOK, result), nil
}

// gate refuses Windshift work in a workspace where it is turned off. It
// returns a non-nil result when the action is answered without running:
// task.get gets a quiet "not enabled" reply so an open task panel can render
// nothing. Settings and the Windshift workspace picker are never gated, so the
// connection can be prepared and the toggle flipped while disabled.
func (p *windshiftPlugin) gate(ctx context.Context, key string, actx pluginsdk.VerifiedActionContext) (any, error) {
	gated := strings.HasPrefix(key, "items.") || strings.HasPrefix(key, "task.") ||
		key == "windshift.statuses" || key == "windshift.time_projects"
	if !gated {
		return nil, nil
	}
	enabled, err := p.store().Enabled(ctx, actx.WorkspaceID)
	switch {
	case err != nil:
		return nil, err
	case enabled:
		return nil, nil
	case key == "task.get":
		return map[string]any{"enabled": false, "link": nil, "workspace_id": actx.WorkspaceID}, nil
	default:
		return nil, ErrNotEnabled
	}
}

func classifyError(err error) (int, string) {
	var ae *actionError
	var api *APIError
	var oauth *OAuthError
	switch {
	case errors.As(err, &ae):
		return ae.status, ae.message
	case errors.Is(err, ErrNotLinked), errors.Is(err, ErrNotConfigured), errors.Is(err, ErrNotEnabled):
		return http.StatusConflict, err.Error()
	case errors.As(err, &api) && api.IsAuth():
		return http.StatusBadGateway, fmt.Sprintf("Windshift rejected the API token (HTTP %d). Check the token and its scopes.", api.Status)
	case errors.As(err, &api), errors.As(err, &oauth):
		return http.StatusBadGateway, err.Error()
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "the request timed out"
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

func jsonResponse(status int, v any) *pluginsdk.PluginActionResponse {
	raw, err := json.Marshal(v)
	if err != nil {
		status, raw = http.StatusInternalServerError, []byte(`{"error":"could not encode the response"}`)
	}
	return &pluginsdk.PluginActionResponse{
		Status: status, Body: raw,
		Headers: map[string]string{"Content-Type": "application/json", "Cache-Control": "no-store"},
	}
}

func decode(body []byte, out any) error {
	if len(body) == 0 || string(body) == "null" {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return badRequest("invalid request body")
	}
	return nil
}

// ---------- Settings ----------

type health struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	CheckedAt string `json:"checked_at"`
}

func (p *windshiftPlugin) settingsGet(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	token, err := store.Token(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	var h *health
	var stored health
	if ok, err := store.get(ctx, stateScopeWorkspace, actx.WorkspaceID, healthKey, &stored); err == nil && ok {
		h = &stored
	}
	enabled, err := store.Enabled(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	clientSecret, err := store.OAuthClientSecret(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	turns := turnsAvailability(ctx, p.Host(), actx.WorkspaceID)
	// A workspace that never saved settings starts on Agent turns once the
	// host can serve them; a saved choice is never changed.
	if !found && turns.Available {
		settings.TimeSource = TimeSourceTurns
	}
	return map[string]any{
		"configured": found && (token != "" || settings.Mode().PerUser()), "token_set": token != "", "enabled": enabled,
		"settings": settings, "health": h, "turns": turns, "oauth_secret_set": clientSecret != "",
		"source_issues": sourceIssuesAvailability(ctx, p.Host(), actx.WorkspaceID),
	}, nil
}

func (p *windshiftPlugin) settingsEnabled(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	enabled, err := p.store().Enabled(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"enabled": enabled}, nil
}

type enableBody struct {
	Enabled *bool `json:"enabled"`
}

// settingsEnable turns Windshift on or off for the workspace. Settings and
// the token are kept either way.
func (p *windshiftPlugin) settingsEnable(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in enableBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	if in.Enabled == nil {
		return nil, badRequest("enabled must be true or false")
	}
	if err := p.store().SetEnabled(ctx, actx.WorkspaceID, *in.Enabled); err != nil {
		return nil, err
	}
	return p.settingsGet(ctx, actx, nil)
}

type saveSettingsBody struct {
	Settings WorkspaceSettings `json:"settings"`
	Token    string            `json:"token"`
	// RemoveServiceToken drops the workspace token in a per-user
	// workspace; the connection is then checked with the caller's own.
	RemoveServiceToken bool `json:"remove_service_token"`
	// OAuthClientSecret is write-only; blank keeps the stored one for the
	// same Windshift URL.
	OAuthClientSecret string `json:"oauth_client_secret"`
}

func (p *windshiftPlugin) settingsSave(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	in := saveSettingsBody{Settings: DefaultSettings()}
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	in.Settings.BaseURL = strings.TrimRight(strings.TrimSpace(in.Settings.BaseURL), "/")
	if err := in.Settings.Validate(); err != nil {
		return nil, badRequest("%s", err.Error())
	}
	store := p.store()
	in.Settings.OAuthClientID = strings.TrimSpace(in.Settings.OAuthClientID)
	clientSecret, err := p.resolveClientSecret(ctx, actx.WorkspaceID, in)
	if err != nil {
		return nil, err
	}
	token, probe, err := p.saveCredentials(ctx, actx, in)
	if err != nil {
		return nil, err
	}
	if _, err := p.newClient(in.Settings.BaseURL, probe).ListWorkspaces(ctx); err != nil {
		return nil, err
	}
	if token != "" {
		err = store.SaveToken(ctx, actx.WorkspaceID, token)
	} else {
		// Per-user only: no service token was entered, or it was removed,
		// or the stored one belongs to another URL.
		err = store.Host.DeleteSecret(ctx, tokenSecretKey(actx.WorkspaceID))
	}
	if err != nil {
		return nil, err
	}
	if clientSecret != "" {
		err = store.Host.SetSecret(ctx, oauthClientSecretKey(actx.WorkspaceID), clientSecret)
	} else {
		err = store.Host.DeleteSecret(ctx, oauthClientSecretKey(actx.WorkspaceID))
	}
	if err != nil {
		return nil, err
	}
	if err := store.SaveSettings(ctx, actx.WorkspaceID, in.Settings); err != nil {
		return nil, err
	}
	p.facets.forget(actx.WorkspaceID)
	p.recordHealth(ctx, actx.WorkspaceID, nil)
	return p.settingsGet(ctx, actx, nil)
}

func (p *windshiftPlugin) settingsCheck(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	client, _, err := p.adminClient(ctx, actx)
	if err != nil {
		return nil, err
	}
	_, probeErr := client.ListWorkspaces(ctx)
	h := p.recordHealth(ctx, actx.WorkspaceID, probeErr)
	return map[string]any{"health": h}, nil
}

func (p *windshiftPlugin) recordHealth(ctx context.Context, workspaceID string, probeErr error) health {
	h := health{OK: probeErr == nil, Message: "Connected", CheckedAt: p.now().UTC().Format(time.RFC3339)}
	if probeErr != nil {
		_, h.Message = classifyError(probeErr)
	}
	_ = p.store().put(ctx, stateScopeWorkspace, workspaceID, healthKey, h)
	return h
}

func (p *windshiftPlugin) settingsDisconnect(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	store := p.store()
	if err := store.Disconnect(ctx, actx.WorkspaceID); err != nil {
		return nil, err
	}
	p.facets.forget(actx.WorkspaceID)
	_ = store.Host.DeleteState(ctx, stateScopeWorkspace, actx.WorkspaceID, healthKey)
	return map[string]any{"configured": false}, nil
}

// resolveClientSecret returns the OAuth client secret to keep: the entered
// one, or the stored one for the same Windshift URL. Only OAuth mode keeps
// one.
func (p *windshiftPlugin) resolveClientSecret(ctx context.Context, workspaceID string, in saveSettingsBody) (string, error) {
	if in.Settings.Mode() != AuthUserOAuth {
		return "", nil
	}
	if secret := strings.TrimSpace(in.OAuthClientSecret); secret != "" {
		return secret, nil
	}
	store := p.store()
	saved, found, err := store.LoadSettings(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	secret, err := store.OAuthClientSecret(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	if secret == "" || !found || saved.BaseURL != in.Settings.BaseURL {
		return "", badRequest("enter the OAuth client secret from Windshift")
	}
	return secret, nil
}

// saveCredentials picks the workspace token to keep (empty: none) and the
// token to check the connection with. Shared workspaces need a token. In a
// per-user workspace the token is an optional service token; without one
// the caller's own credential for the new URL checks the connection.
func (p *windshiftPlugin) saveCredentials(ctx context.Context, actx pluginsdk.VerifiedActionContext, in saveSettingsBody) (token, probe string, err error) {
	if !in.Settings.Mode().PerUser() {
		token, err = p.resolveToken(ctx, actx.WorkspaceID, in.Settings.BaseURL, in.Token)
		return token, token, err
	}
	if in.RemoveServiceToken {
		in.Token = ""
	} else {
		token, err = p.resolveToken(ctx, actx.WorkspaceID, in.Settings.BaseURL, in.Token)
		var ae *actionError
		if errors.As(err, &ae) {
			token, err = "", nil
		}
		if err != nil {
			return "", "", err
		}
	}
	if token != "" {
		return token, token, nil
	}
	probe, err = p.callerBearer(ctx, actx.WorkspaceID, actx.ActorID, in.Settings)
	if err == nil && probe == "" {
		err = badRequest("enter a service token, or connect your own Windshift account for this URL first, so the connection can be checked")
	}
	return "", probe, err
}

// resolveToken returns the entered token, or the stored one when the field
// is blank. The stored token is only reused for the URL it was saved with,
// so changing the URL can never send it to a different host.
func (p *windshiftPlugin) resolveToken(ctx context.Context, workspaceID, baseURL, entered string) (string, error) {
	if token := strings.TrimSpace(entered); token != "" {
		return token, nil
	}
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	token, err := store.Token(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", badRequest("enter a Windshift API token")
	}
	if !found || settings.BaseURL != baseURL {
		return "", badRequest("enter the API token again: the stored token is only used with the saved Windshift URL")
	}
	return token, nil
}

// clientFor builds a client for a user's interactive action: the shared
// token, or in a per-user workspace the caller's own credential.
func (p *windshiftPlugin) clientFor(ctx context.Context, actx pluginsdk.VerifiedActionContext) (*WindshiftClient, credential, error) {
	cred, err := p.actorCredential(ctx, actx.WorkspaceID, actx.ActorID)
	if err != nil {
		return nil, cred, err
	}
	return p.newClient(cred.settings.BaseURL, cred.token), cred, nil
}

// adminClient builds a client for the settings page's checks and pickers:
// the workspace token (shared, or the service token), else in a per-user
// workspace the caller's own credential.
func (p *windshiftPlugin) adminClient(ctx context.Context, actx pluginsdk.VerifiedActionContext) (*WindshiftClient, WorkspaceSettings, error) {
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, settings, err
	}
	if !found {
		return nil, settings, ErrNotConfigured
	}
	cred, ok, err := store.workspaceCredential(ctx, actx.WorkspaceID, settings)
	if err == nil && !ok && settings.Mode().PerUser() {
		cred, ok, err = p.freshUserCredential(ctx, actx.WorkspaceID, actx.ActorID, settings)
		if err == nil && !ok {
			err = ErrConnectRequired
		}
	}
	if err == nil && !ok {
		err = ErrNotConfigured
	}
	if err != nil {
		return nil, settings, err
	}
	return p.newClient(settings.BaseURL, cred.token), settings, nil
}

// ---------- Windshift lookups ----------

type credentialsBody struct {
	BaseURL string `json:"base_url"`
	Token   string `json:"token"`
}

// windshiftWorkspaces lists Windshift workspaces, using credentials from the
// settings form when given so the picker works before the first save.
func (p *windshiftPlugin) windshiftWorkspaces(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in credentialsBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	settings, _, err := p.store().LoadSettings(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if base == "" {
		base = settings.BaseURL
	}
	if err := validateBaseURL(base); err != nil {
		return nil, badRequest("%s", err.Error())
	}
	token, err := p.resolveToken(ctx, actx.WorkspaceID, base, in.Token)
	var ae *actionError
	if errors.As(err, &ae) && settings.Mode().PerUser() && base == settings.BaseURL {
		// Per-user workspaces may have no service token: use the caller's
		// own credential for the saved URL.
		if mine, mineErr := p.callerBearer(ctx, actx.WorkspaceID, actx.ActorID, settings); mineErr != nil {
			return nil, mineErr
		} else if mine != "" {
			token, err = mine, nil
		}
	}
	if err != nil {
		return nil, err
	}
	workspaces, err := p.newClient(base, token).ListWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspaces": nonNil(workspaces)}, nil
}

func (p *windshiftPlugin) windshiftStatuses(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	client, settings, err := p.adminClient(ctx, actx)
	if err != nil {
		return nil, err
	}
	statuses, err := client.ListStatuses(ctx, settings.WindshiftWorkspaceID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"statuses": nonNil(statuses)}, nil
}

func (p *windshiftPlugin) windshiftTimeProjects(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	client, settings, err := p.adminClient(ctx, actx)
	if err != nil {
		return nil, err
	}
	projects, err := client.ListTimeProjects(ctx, settings.WindshiftWorkspaceID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"time_projects": nonNil(projects)}, nil
}

func nonNil[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}
