package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

// TimeSource selects how a task's agent time is measured.
type TimeSource string

const (
	// TimeSourceSessions sums agent session start-to-end spans.
	TimeSourceSessions TimeSource = "sessions"
	// TimeSourceTurns sums agent turn durations, leaving out the gaps between
	// turns. It needs Kandev 0.106.0 or later and the workspace grant
	// host.v2.read:session_turns; without them booking uses sessions.
	TimeSourceTurns TimeSource = "turns"
)

const (
	stateScopeWorkspace = "workspace"
	stateScopeTask      = "task"
	settingsKey         = "settings"
	enabledKey          = "enabled"
	linkKey             = "windshift_link"
	ledgerKey           = "windshift_ledger"
	receiptsKey         = "provider_receipts"
	maxProcessedEvents  = 50
	maxCompletedSteps   = 200
)

var allowedIncrements = []int{5, 10, 15, 30, 60}

// AuthMode says whose Windshift credentials the plugin uses in a workspace.
type AuthMode string

const (
	// AuthShared uses one workspace token for everyone (the default).
	AuthShared AuthMode = "shared"
	// AuthUserToken uses each user's own Windshift API token.
	AuthUserToken AuthMode = "user_token"
	// AuthUserOAuth uses each user's Windshift OAuth sign-in.
	AuthUserOAuth AuthMode = "user_oauth"
)

// PerUser reports whether users bring their own Windshift credentials. The
// workspace token is then an optional service token for background work.
func (m AuthMode) PerUser() bool { return m == AuthUserToken || m == AuthUserOAuth }

// WorkspaceSettings is one Kandev workspace's Windshift configuration. The
// API token is stored separately as a plugin secret.
type WorkspaceSettings struct {
	BaseURL                string       `json:"base_url"`
	WindshiftWorkspaceID   int          `json:"windshift_workspace_id"`
	WindshiftWorkspaceName string       `json:"windshift_workspace_name"`
	AutoClose              bool         `json:"auto_close"`
	CloseStatusID          int          `json:"close_status_id"`
	CommentOnClose         bool         `json:"comment_on_close"`
	AutoBookTime           bool         `json:"auto_book_time"`
	TimeSource             TimeSource   `json:"time_source"`
	RoundingEnabled        bool         `json:"rounding_enabled"`
	RoundingIncrement      int          `json:"rounding_increment"`
	RoundingMode           RoundingMode `json:"rounding_mode"`
	DefaultTimeProjectID   int          `json:"default_time_project_id"`
	Timezone               string       `json:"timezone"`
	// AuthMode is empty in settings saved before modes existed; Mode()
	// reads it as shared.
	AuthMode AuthMode `json:"auth_mode,omitempty"`
	// OAuthClientID and OAuthRedirectURI describe the OAuth client a
	// Windshift administrator registered for Kandev (user_oauth mode). The
	// client secret is a plugin secret.
	OAuthClientID    string `json:"oauth_client_id,omitempty"`
	OAuthRedirectURI string `json:"oauth_redirect_uri,omitempty"`
}

// Mode returns the workspace's auth mode.
func (s WorkspaceSettings) Mode() AuthMode {
	if s.AuthMode == "" {
		return AuthShared
	}
	return s.AuthMode
}

// DefaultSettings returns the settings a new workspace starts with.
func DefaultSettings() WorkspaceSettings {
	return WorkspaceSettings{
		CommentOnClose:    true,
		TimeSource:        TimeSourceSessions,
		RoundingEnabled:   true,
		RoundingIncrement: 30,
		RoundingMode:      RoundUp,
		Timezone:          "UTC",
	}
}

// Validate checks settings before they are saved.
func (s WorkspaceSettings) Validate() error {
	if err := validateBaseURL(s.BaseURL); err != nil {
		return err
	}
	if s.WindshiftWorkspaceID <= 0 {
		return errors.New("choose a Windshift workspace")
	}
	switch s.Mode() {
	case AuthShared, AuthUserToken:
	case AuthUserOAuth:
		if strings.TrimSpace(s.OAuthClientID) == "" {
			return errors.New("enter the OAuth client id from Windshift")
		}
		if err := validateRedirectURI(s.OAuthRedirectURI); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown connection mode %q", s.AuthMode)
	}
	switch s.TimeSource {
	case TimeSourceSessions, TimeSourceTurns:
	default:
		return fmt.Errorf("unknown time source %q", s.TimeSource)
	}
	if !slices.Contains(allowedIncrements, s.RoundingIncrement) {
		return fmt.Errorf("rounding increment must be one of %v minutes", allowedIncrements)
	}
	if s.RoundingMode != RoundUp && s.RoundingMode != RoundNearest {
		return fmt.Errorf("rounding direction must be %q or %q", RoundUp, RoundNearest)
	}
	// "Local" would mean the plugin server's zone, not the user's.
	if _, err := time.LoadLocation(s.Timezone); err != nil || s.Timezone == "" || s.Timezone == "Local" {
		return fmt.Errorf("unknown timezone %q", s.Timezone)
	}
	return nil
}

// validateRedirectURI checks the OAuth callback address Kandev showed the
// administrator: an absolute https URL (http only on localhost).
func validateRedirectURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("the OAuth redirect URI must be the absolute address shown in the settings")
	}
	host := u.Hostname()
	local := host == "localhost" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return errors.New("the OAuth redirect URI must use https")
	}
	return nil
}

func validateBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("enter the Windshift URL, for example https://windshift.example.com")
	}
	// A bare "?" or "#" parses as empty but would end up in every API URL.
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") || u.User != nil {
		return errors.New("the Windshift URL must be the instance origin without a path")
	}
	host := u.Hostname()
	local := host == "localhost" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return errors.New("the Windshift URL must use https")
	}
	return nil
}

// Rounding returns the rounding rule these settings describe.
func (s WorkspaceSettings) Rounding() Rounding {
	return Rounding{Enabled: s.RoundingEnabled, IncrementMinutes: s.RoundingIncrement, Mode: s.RoundingMode}
}

// TaskLink connects a Kandev task to a Windshift item. BaseURL and
// WindshiftWorkspaceID record where the item lives: item IDs are only
// meaningful on the instance they came from.
type TaskLink struct {
	WorkspaceID          string `json:"workspace_id"`
	BaseURL              string `json:"base_url"`
	WindshiftWorkspaceID int    `json:"windshift_workspace_id"`
	ItemID               int    `json:"item_id"`
	ItemKey              string `json:"item_key"`
	ItemTitle            string `json:"item_title"`
	// LinkedBy is the host-verified Kandev actor who linked the task. With
	// per-user credentials, background work acts as this user.
	LinkedBy      string `json:"linked_by,omitempty"`
	ItemURL       string `json:"item_url"`
	TimeProjectID int    `json:"time_project_id"`
	// HostLink is the outcome of linking the task to the item in Kandev's
	// source-issue contract; nil until it was tried.
	HostLink *HostLink `json:"host_link,omitempty"`
}

// MatchesSettings reports whether the link still points into the Kandev
// workspace's configured Windshift instance and workspace. After the
// connection is changed, an old item ID could name a different item.
func (l TaskLink) MatchesSettings(workspaceID string, s WorkspaceSettings) bool {
	return l.WorkspaceID == workspaceID && l.BaseURL == s.BaseURL && l.WindshiftWorkspaceID == s.WindshiftWorkspaceID
}

// Ledger records what was already done for a task, so duplicate event
// deliveries and reopened tasks never close or book twice.
type Ledger struct {
	ProcessedEvents []string `json:"processed_events"`
	BookedSessions  []string `json:"booked_sessions"`
	// BookedTurns lists agent turns booked by the Agent turns time source,
	// and TurnSessions the sessions they belong to. Sessions mode skips
	// those sessions so switching sources never books time twice.
	BookedTurns  []string `json:"booked_turns,omitempty"`
	TurnSessions []string `json:"turn_sessions,omitempty"`
	// TurnOutages counts failed turn reads per booking (event id or
	// "manual-book") while turn timing is temporarily down.
	TurnOutages    map[string]int `json:"turn_outages,omitempty"`
	WorklogIDs     []int          `json:"worklog_ids"`
	CompletedSteps []string       `json:"completed_steps"`
	// Skipped says why automatic close and booking did nothing, for the
	// task panel. Cleared by the next close or booking that runs.
	Skipped string `json:"skipped,omitempty"`
}

// skippedOwnerNotConnected is the task panel note when per-user automation
// found nobody to act as.
const skippedOwnerNotConnected = "Automatic close and booking were skipped: the task's owner has not connected Windshift and no service token is set. Close or book it here once you are connected."

// MarkStep records a finished side effect, keeping only recent steps.
func (l *Ledger) MarkStep(key string) {
	if slices.Contains(l.CompletedSteps, key) {
		return
	}
	l.CompletedSteps = append(l.CompletedSteps, key)
	if extra := len(l.CompletedSteps) - maxCompletedSteps; extra > 0 {
		l.CompletedSteps = l.CompletedSteps[extra:]
	}
}

// Processed reports whether an event id was already handled.
func (l *Ledger) Processed(eventID string) bool { return slices.Contains(l.ProcessedEvents, eventID) }

// MarkProcessed remembers an event id, keeping only the most recent ones.
func (l *Ledger) MarkProcessed(eventID string) {
	if l.Processed(eventID) {
		return
	}
	l.ProcessedEvents = append(l.ProcessedEvents, eventID)
	if extra := len(l.ProcessedEvents) - maxProcessedEvents; extra > 0 {
		l.ProcessedEvents = l.ProcessedEvents[extra:]
	}
}

// SessionBooked reports whether a session's time was already booked.
func (l *Ledger) SessionBooked(sessionID string) bool {
	return slices.Contains(l.BookedSessions, sessionID)
}

// MarkSessionsBooked records booked sessions.
func (l *Ledger) MarkSessionsBooked(sessionIDs []string) {
	for _, id := range sessionIDs {
		if !l.SessionBooked(id) {
			l.BookedSessions = append(l.BookedSessions, id)
		}
	}
}

// bookedTurn is one agent turn and the session it ran in.
type bookedTurn struct{ TurnID, SessionID string }

// TurnBooked reports whether an agent turn's time was already booked.
func (l *Ledger) TurnBooked(turnID string) bool { return slices.Contains(l.BookedTurns, turnID) }

// SessionHasBookedTurns reports whether any of a session's turns were booked.
func (l *Ledger) SessionHasBookedTurns(sessionID string) bool {
	return slices.Contains(l.TurnSessions, sessionID)
}

// MarkTurnsBooked records booked turns and their sessions.
func (l *Ledger) MarkTurnsBooked(turns []bookedTurn) {
	for _, t := range turns {
		if !l.TurnBooked(t.TurnID) {
			l.BookedTurns = append(l.BookedTurns, t.TurnID)
		}
		if !l.SessionHasBookedTurns(t.SessionID) {
			l.TurnSessions = append(l.TurnSessions, t.SessionID)
		}
	}
}

// Store persists plugin data through the Kandev Host: settings per
// workspace in Host state, tokens as plugin secrets, links and ledgers per
// task in Host state.
type Store struct {
	Host pluginsdk.Host
}

func tokenSecretKey(workspaceID string) string { return "workspace." + workspaceID + ".token" }

func requireID(kind, id string) error {
	if id == "" {
		return fmt.Errorf("a Kandev %s id is required", kind)
	}
	return nil
}

func (s Store) put(ctx context.Context, scope, scopeID, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	return s.Host.SetState(ctx, scope, scopeID, key, m)
}

func (s Store) get(ctx context.Context, scope, scopeID, key string, out any) (bool, error) {
	m, found, err := s.Host.GetState(ctx, scope, scopeID, key)
	if err != nil || !found {
		return false, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, out)
}

// SaveSettings stores a workspace's settings.
func (s Store) SaveSettings(ctx context.Context, workspaceID string, settings WorkspaceSettings) error {
	if err := requireID("workspace", workspaceID); err != nil {
		return err
	}
	return s.put(ctx, stateScopeWorkspace, workspaceID, settingsKey, settings)
}

// LoadSettings reads a workspace's settings.
func (s Store) LoadSettings(ctx context.Context, workspaceID string) (WorkspaceSettings, bool, error) {
	settings := DefaultSettings()
	if err := requireID("workspace", workspaceID); err != nil {
		return settings, false, err
	}
	found, err := s.get(ctx, stateScopeWorkspace, workspaceID, settingsKey, &settings)
	return settings, found, err
}

// SaveToken stores a workspace's Windshift API token in the plugin vault.
func (s Store) SaveToken(ctx context.Context, workspaceID, token string) error {
	if err := requireID("workspace", workspaceID); err != nil {
		return err
	}
	return s.Host.SetSecret(ctx, tokenSecretKey(workspaceID), token)
}

// Token reads a workspace's token; empty when none is stored.
func (s Store) Token(ctx context.Context, workspaceID string) (string, error) {
	if err := requireID("workspace", workspaceID); err != nil {
		return "", err
	}
	token, found, err := s.Host.GetSecret(ctx, tokenSecretKey(workspaceID))
	if err != nil || !found {
		return "", err
	}
	return token, nil
}

// ErrNotEnabled means Windshift is turned off for the workspace.
var ErrNotEnabled = errors.New("Windshift is not enabled for this workspace")

// enabledFlag is the stored per-workspace on/off value.
type enabledFlag struct {
	Enabled bool `json:"enabled"`
}

// Enabled reports whether Windshift is turned on for a workspace. A stored
// flag wins. Without one, a workspace that already has a working connection
// (settings and a token, saved before the toggle existed) counts as on so
// upgrading does not silently stop it; every other workspace is off.
func (s Store) Enabled(ctx context.Context, workspaceID string) (bool, error) {
	if err := requireID("workspace", workspaceID); err != nil {
		return false, err
	}
	var flag enabledFlag
	found, err := s.get(ctx, stateScopeWorkspace, workspaceID, enabledKey, &flag)
	if err != nil || found {
		return flag.Enabled, err
	}
	settings, configured, err := s.LoadSettings(ctx, workspaceID)
	if err != nil || !configured {
		return false, err
	}
	if settings.Mode().PerUser() {
		// Users bring their own credentials; no workspace token is needed.
		return true, nil
	}
	token, err := s.Token(ctx, workspaceID)
	return token != "", err
}

// SetEnabled stores a workspace's on/off flag. Settings and the token are
// left untouched, so turning Windshift back on restores them.
func (s Store) SetEnabled(ctx context.Context, workspaceID string, enabled bool) error {
	if err := requireID("workspace", workspaceID); err != nil {
		return err
	}
	return s.put(ctx, stateScopeWorkspace, workspaceID, enabledKey, enabledFlag{Enabled: enabled})
}

// storeDefaultEnabled stores the workspace's derived on/off value when no
// flag is stored yet, and leaves a stored flag alone.
func (s Store) storeDefaultEnabled(ctx context.Context, workspaceID string) error {
	if err := requireID("workspace", workspaceID); err != nil {
		return err
	}
	var flag enabledFlag
	found, err := s.get(ctx, stateScopeWorkspace, workspaceID, enabledKey, &flag)
	if err != nil || found {
		return err
	}
	enabled, err := s.Enabled(ctx, workspaceID)
	if err != nil {
		return err
	}
	return s.SetEnabled(ctx, workspaceID, enabled)
}

// Disconnect removes a workspace's settings and token. The on/off flag is
// kept. Only a workspace without a stored flag (on by the configured
// default) gets one first, so it stays on while it is reconnected. A stored
// flag is never rewritten: an admin turning Windshift off at the same time
// must not be undone. The host has no compare-and-set, so a workspace that
// has no flag yet can still race; any toggle stores a flag, which closes it.
func (s Store) Disconnect(ctx context.Context, workspaceID string) error {
	if err := s.storeDefaultEnabled(ctx, workspaceID); err != nil {
		return err
	}
	if err := s.Host.DeleteSecret(ctx, tokenSecretKey(workspaceID)); err != nil {
		return err
	}
	if err := s.Host.DeleteSecret(ctx, oauthClientSecretKey(workspaceID)); err != nil {
		return err
	}
	return s.Host.DeleteState(ctx, stateScopeWorkspace, workspaceID, settingsKey)
}

// Link reads a task's Windshift link.
func (s Store) Link(ctx context.Context, taskID string) (TaskLink, bool, error) {
	var link TaskLink
	if err := requireID("task", taskID); err != nil {
		return link, false, err
	}
	found, err := s.get(ctx, stateScopeTask, taskID, linkKey, &link)
	return link, found, err
}

// SaveLink stores a task's Windshift link.
func (s Store) SaveLink(ctx context.Context, taskID string, link TaskLink) error {
	if err := requireID("task", taskID); err != nil {
		return err
	}
	return s.put(ctx, stateScopeTask, taskID, linkKey, link)
}

// DeleteLink removes a task's Windshift link. The Windshift item is unchanged.
func (s Store) DeleteLink(ctx context.Context, taskID string) error {
	if err := requireID("task", taskID); err != nil {
		return err
	}
	return s.Host.DeleteState(ctx, stateScopeTask, taskID, linkKey)
}

// Ledger reads a task's ledger; empty when none exists.
func (s Store) Ledger(ctx context.Context, taskID string) (Ledger, error) {
	var ledger Ledger
	if err := requireID("task", taskID); err != nil {
		return ledger, err
	}
	_, err := s.get(ctx, stateScopeTask, taskID, ledgerKey, &ledger)
	return ledger, err
}

// SaveLedger stores a task's ledger.
func (s Store) SaveLedger(ctx context.Context, taskID string, ledger Ledger) error {
	if err := requireID("task", taskID); err != nil {
		return err
	}
	return s.put(ctx, stateScopeTask, taskID, ledgerKey, ledger)
}

// UnmarkStepsWithPrefix forgets the steps whose key starts with prefix, so
// the next run with one of those keys repeats it. It reports whether any
// step was forgotten.
func (l *Ledger) UnmarkStepsWithPrefix(prefix string) bool {
	n := len(l.CompletedSteps)
	l.CompletedSteps = slices.DeleteFunc(l.CompletedSteps, func(k string) bool { return strings.HasPrefix(k, prefix) })
	return len(l.CompletedSteps) != n
}

// maxProviderReceipts bounds the receipts kept per task. Kandev stores its
// own durable receipt and never resends after an uncertain outcome, so these
// only answer close retries of the same operation.
const maxProviderReceipts = 200

// providerReceipts maps Kandev source-issue operation ids to the receipt a
// write returned, oldest first.
type providerReceipts struct {
	Entries []providerReceipt `json:"entries"`
}

type providerReceipt struct {
	OperationID string `json:"operation_id"`
	ReceiptID   string `json:"receipt_id"`
}

// ProviderReceipt returns the receipt of an operation already applied.
func (s Store) ProviderReceipt(ctx context.Context, taskID, operationID string) (string, bool, error) {
	if err := requireID("task", taskID); err != nil {
		return "", false, err
	}
	var receipts providerReceipts
	if _, err := s.get(ctx, stateScopeTask, taskID, receiptsKey, &receipts); err != nil {
		return "", false, err
	}
	for _, r := range receipts.Entries {
		if r.OperationID == operationID {
			return r.ReceiptID, true, nil
		}
	}
	return "", false, nil
}

// SaveProviderReceipt records an applied operation, dropping the oldest
// receipts beyond maxProviderReceipts.
func (s Store) SaveProviderReceipt(ctx context.Context, taskID, operationID, receiptID string) error {
	if err := requireID("task", taskID); err != nil {
		return err
	}
	var receipts providerReceipts
	if _, err := s.get(ctx, stateScopeTask, taskID, receiptsKey, &receipts); err != nil {
		return err
	}
	receipts.Entries = append(receipts.Entries, providerReceipt{OperationID: operationID, ReceiptID: receiptID})
	if n := len(receipts.Entries) - maxProviderReceipts; n > 0 {
		receipts.Entries = receipts.Entries[n:]
	}
	return s.put(ctx, stateScopeTask, taskID, receiptsKey, receipts)
}
