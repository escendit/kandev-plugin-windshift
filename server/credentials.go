package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
)

const (
	credentialVersion = 1
	credentialToken   = "token"
	credentialOAuth   = "oauth"
)

// UserCredential is one Kandev user's own Windshift credential in one
// workspace, stored as a plugin secret. BaseURL binds it to the instance it
// was made for: it is never sent anywhere else.
type UserCredential struct {
	V       int    `json:"v"`
	Kind    string `json:"kind"`
	BaseURL string `json:"base_url"`
	// Token is a personal API token (Kind "token").
	Token string `json:"token,omitempty"`
	// AccessToken, RefreshToken and ExpiresAt come from Windshift OAuth
	// (Kind "oauth"). ExpiresAt is RFC 3339.
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	// WindshiftUserID and WindshiftUserName identify the Windshift user the
	// credential belongs to, when known.
	WindshiftUserID   int    `json:"ws_user_id,omitempty"`
	WindshiftUserName string `json:"ws_user_name,omitempty"`
}

// credentialKindFor is the credential kind a mode uses.
func credentialKindFor(mode AuthMode) string {
	switch mode {
	case AuthUserToken:
		return credentialToken
	case AuthUserOAuth:
		return credentialOAuth
	}
	return ""
}

// usableWith reports whether the credential may be used with the settings:
// same Windshift URL, the mode's kind, and a secret to send.
func (c UserCredential) usableWith(s WorkspaceSettings) bool {
	if c.V != credentialVersion || c.BaseURL != s.BaseURL || c.Kind == "" || c.Kind != credentialKindFor(s.Mode()) {
		return false
	}
	return c.bearer() != ""
}

// bearer is the token sent to Windshift.
func (c UserCredential) bearer() string {
	if c.Kind == credentialOAuth {
		return c.AccessToken
	}
	return c.Token
}

// actorKey turns a Kandev actor id into an opaque, key-safe name.
func actorKey(actorID string) string {
	sum := sha256.Sum256([]byte(actorID))
	return hex.EncodeToString(sum[:])
}

func userCredentialKey(workspaceID, actorID string) string {
	return "workspace." + workspaceID + ".user." + actorKey(actorID) + ".cred"
}

// SaveUserCredential stores a user's credential for a workspace.
func (s Store) SaveUserCredential(ctx context.Context, workspaceID, actorID string, cred UserCredential) error {
	if err := requireID("workspace", workspaceID); err != nil {
		return err
	}
	if err := requireID("user", actorID); err != nil {
		return err
	}
	cred.V = credentialVersion
	raw, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	return s.Host.SetSecret(ctx, userCredentialKey(workspaceID, actorID), string(raw))
}

// UserCredential reads a user's credential for a workspace. An unreadable
// stored value counts as missing.
func (s Store) UserCredential(ctx context.Context, workspaceID, actorID string) (UserCredential, bool, error) {
	var cred UserCredential
	if workspaceID == "" || actorID == "" {
		return cred, false, nil
	}
	raw, found, err := s.Host.GetSecret(ctx, userCredentialKey(workspaceID, actorID))
	if err != nil || !found {
		return cred, false, err
	}
	if json.Unmarshal([]byte(raw), &cred) != nil {
		return UserCredential{}, false, nil
	}
	return cred, true, nil
}

// DeleteUserCredential removes a user's credential for a workspace.
func (s Store) DeleteUserCredential(ctx context.Context, workspaceID, actorID string) error {
	if workspaceID == "" || actorID == "" {
		return nil
	}
	return s.Host.DeleteSecret(ctx, userCredentialKey(workspaceID, actorID))
}

// ErrConnectRequired means a per-user workspace needs the caller's own
// Windshift credential, and they have none (or it no longer fits).
var ErrConnectRequired error = &actionError{
	status:  http.StatusConflict,
	message: "Connect your Windshift account under Settings > Integrations > Windshift > Your Windshift connection.",
}

// ErrOwnerNotConnected means background work in a per-user workspace found
// neither the task owner's credential nor a service token.
var ErrOwnerNotConnected = errors.New("the task's owner has not connected Windshift and no service token is set")

// credential is the resolved Windshift token for one request.
type credential struct {
	settings WorkspaceSettings
	token    string
	// perUser is set when the token is a user's own, not the workspace's.
	perUser bool
	// actorID is the Kandev user whose credential it is, when perUser.
	actorID string
	// meUserID is the Windshift user "Me" stands for when currentUser()
	// would not name the human (OAuth tokens belong to an agent); zero
	// otherwise.
	meUserID int
}

// workspaceCredential is the workspace token: the shared token, or the
// service token in a per-user workspace.
func (s Store) workspaceCredential(ctx context.Context, workspaceID string, settings WorkspaceSettings) (credential, bool, error) {
	token, err := s.Token(ctx, workspaceID)
	if err != nil || token == "" {
		return credential{}, false, err
	}
	return credential{settings: settings, token: token}, true, nil
}

// userCredential is an actor's own credential when it fits the settings.
func (s Store) userCredential(ctx context.Context, workspaceID, actorID string, settings WorkspaceSettings) (credential, bool, error) {
	cred, found, err := s.UserCredential(ctx, workspaceID, actorID)
	if err != nil || !found || !cred.usableWith(settings) {
		return credential{}, false, err
	}
	c := credential{settings: settings, token: cred.bearer(), perUser: true, actorID: actorID}
	if cred.Kind == credentialOAuth {
		c.meUserID = cred.WindshiftUserID
	}
	return c, true, nil
}

// actorCredential resolves the credential for a user's interactive action:
// the shared token, or in a per-user workspace the user's own credential.
// Browsing never falls back to the service token.
func (p *windshiftPlugin) actorCredential(ctx context.Context, workspaceID, actorID string) (credential, error) {
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, workspaceID)
	if err != nil {
		return credential{}, err
	}
	if !found {
		return credential{}, ErrNotConfigured
	}
	if !settings.Mode().PerUser() {
		c, ok, err := store.workspaceCredential(ctx, workspaceID, settings)
		if err == nil && !ok {
			err = ErrNotConfigured
		}
		return c, err
	}
	c, ok, err := p.freshUserCredential(ctx, workspaceID, actorID, settings)
	if err == nil && !ok {
		err = ErrConnectRequired
	}
	return c, err
}

// backgroundCredential resolves the credential for work no user started:
// completion automation and Kandev's source-issue calls. In a per-user
// workspace it is the task owner's (who linked it, else who created it),
// then the service token.
func (p *windshiftPlugin) backgroundCredential(ctx context.Context, workspaceID, taskID string, link TaskLink) (credential, error) {
	store := p.store()
	settings, found, err := store.LoadSettings(ctx, workspaceID)
	if err != nil {
		return credential{}, err
	}
	if !found {
		return credential{}, ErrNotConfigured
	}
	if settings.Mode().PerUser() {
		for _, owner := range p.taskOwners(ctx, taskID, link) {
			c, ok, err := p.freshUserCredential(ctx, workspaceID, owner, settings)
			if err != nil {
				return credential{}, err
			}
			if ok {
				return c, nil
			}
		}
	}
	c, ok, err := store.workspaceCredential(ctx, workspaceID, settings)
	switch {
	case err != nil:
		return credential{}, err
	case ok:
		return c, nil
	case settings.Mode().PerUser():
		return credential{}, ErrOwnerNotConnected
	default:
		return credential{}, ErrNotConfigured
	}
}

// taskOwners lists who a task's background work may act as, in order.
func (p *windshiftPlugin) taskOwners(ctx context.Context, taskID string, link TaskLink) []string {
	var owners []string
	if link.LinkedBy != "" {
		owners = append(owners, link.LinkedBy)
	}
	if taskID != "" {
		if task, err := p.Host().Tasks().Get(ctx, taskID); err == nil && task.CreatedBy != "" && task.CreatedBy != link.LinkedBy {
			owners = append(owners, task.CreatedBy)
		}
	}
	return owners
}

// freshUserCredential returns an actor's usable credential.
func (p *windshiftPlugin) freshUserCredential(ctx context.Context, workspaceID, actorID string, settings WorkspaceSettings) (credential, bool, error) {
	return p.store().userCredential(ctx, workspaceID, actorID, settings)
}

// taskCredential resolves the credential for work on a linked task: the
// actor's for an interactive action, the background order otherwise.
func (p *windshiftPlugin) taskCredential(ctx context.Context, workspaceID, taskID string, link TaskLink, actorID string) (credential, error) {
	if actorID != "" {
		return p.actorCredential(ctx, workspaceID, actorID)
	}
	return p.backgroundCredential(ctx, workspaceID, taskID, link)
}
