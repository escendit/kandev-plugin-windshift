package main

import (
	"context"
	"net/http"
	"strings"

	"github.com/kdlbs/kandev/pluginsdk"
)

// errSharedWorkspace answers per-user actions in a shared workspace.
var errSharedWorkspace error = &actionError{
	status:  http.StatusConflict,
	message: "this workspace uses a shared Windshift token; personal connections are not used here",
}

// myConnection describes the caller's own connection. It never carries a
// secret.
func (p *windshiftPlugin) myConnection(ctx context.Context, actx pluginsdk.VerifiedActionContext) (map[string]any, error) {
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"auth_mode": settings.Mode(), "configured": found, "connected": false}
	if !found || !settings.Mode().PerUser() {
		return out, nil
	}
	if settings.Mode() == AuthUserOAuth {
		ready, err := p.oauthReady(ctx, actx.WorkspaceID, settings)
		if err != nil {
			return nil, err
		}
		out["oauth_ready"] = ready
	}
	cred, ok, err := store.UserCredential(ctx, actx.WorkspaceID, actx.ActorID)
	if err != nil {
		return nil, err
	}
	if ok && cred.usableWith(settings) {
		out["connected"], out["kind"], out["name"] = true, cred.Kind, cred.WindshiftUserName
	}
	return out, nil
}

func (p *windshiftPlugin) meConnectionGet(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	return p.myConnection(ctx, actx)
}

type myTokenBody struct {
	Token string `json:"token"`
}

// meTokenSave checks the caller's personal API token against the saved
// Windshift URL and keeps it as their own credential.
func (p *windshiftPlugin) meTokenSave(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in myTokenBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		return nil, badRequest("enter your Windshift API token")
	}
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotConfigured
	}
	if settings.Mode() != AuthUserToken {
		if settings.Mode() == AuthShared {
			return nil, errSharedWorkspace
		}
		return nil, badRequest("this workspace connects through Windshift sign-in, not API tokens")
	}
	client := p.newClient(settings.BaseURL, token)
	if _, err := client.ListWorkspaces(ctx); err != nil {
		return nil, err
	}
	cred := UserCredential{Kind: credentialToken, BaseURL: settings.BaseURL, Token: token}
	// The name is only for display; users:read is optional.
	if u, err := client.CurrentUser(ctx); err == nil {
		cred.WindshiftUserID, cred.WindshiftUserName = u.ID, u.Name
	}
	if err := store.SaveUserCredential(ctx, actx.WorkspaceID, actx.ActorID, cred); err != nil {
		return nil, err
	}
	p.facets.forget(actx.WorkspaceID)
	return p.myConnection(ctx, actx)
}

// meDisconnect forgets the caller's own credential.
func (p *windshiftPlugin) meDisconnect(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	if err := p.store().DeleteUserCredential(ctx, actx.WorkspaceID, actx.ActorID); err != nil {
		return nil, err
	}
	p.facets.forget(actx.WorkspaceID)
	return p.myConnection(ctx, actx)
}

// callerBearer is the caller's own credential when it fits the settings
// being saved or used; empty otherwise.
func (p *windshiftPlugin) callerBearer(ctx context.Context, workspaceID, actorID string, settings WorkspaceSettings) (string, error) {
	cred, found, err := p.store().UserCredential(ctx, workspaceID, actorID)
	if err != nil || !found || !cred.usableWith(settings) {
		return "", err
	}
	return cred.bearer(), nil
}
