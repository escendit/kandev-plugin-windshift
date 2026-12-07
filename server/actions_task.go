package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kdlbs/kandev/pluginsdk"
)

// maxTaskTitleRunes is Kandev's limit on task title length. The plugin SDK
// does not expose it, so it is mirrored here.
const maxTaskTitleRunes = 60

// taskTitle builds the Kandev task title "<KEY>: <title>" and shortens it to
// maxTaskTitleRunes characters (runes, not bytes) when needed. It keeps the
// key prefix and cuts the item title at a word boundary, ending with "…".
// An empty title yields the key alone. The second result reports whether
// the item title was shortened.
func taskTitle(key, title string) (string, bool) {
	title = strings.TrimSpace(title)
	if title == "" {
		return truncateRunes(key, maxTaskTitleRunes), false
	}
	full := fmt.Sprintf("%s: %s", key, title)
	if utf8.RuneCountInString(full) <= maxTaskTitleRunes {
		return full, false
	}
	prefix := key + ": "
	budget := maxTaskTitleRunes - utf8.RuneCountInString(prefix) - 1 // room for "…"
	if budget < 1 {
		// The key alone is too long to keep whole; cut the full string.
		return truncateRunes(full, maxTaskTitleRunes-1) + "…", true
	}
	return prefix + truncateAtWord(title, budget) + "…", true
}

// truncateAtWord returns at most limit runes of s, cut at the last space
// when there is one, with trailing spaces and punctuation removed.
func truncateAtWord(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	cut := runes[:limit]
	// Only back off to a space when the next rune doesn't already start one.
	if !unicode.IsSpace(runes[limit]) {
		for i := len(cut) - 1; i > 0; i-- {
			if unicode.IsSpace(cut[i]) {
				cut = cut[:i]
				break
			}
		}
	}
	return strings.TrimRightFunc(string(cut), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r)
	})
}

func truncateRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}

// itemView is an item as the UI shows it.
type itemView struct {
	ID    int    `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
	itemStatusView
	URL string `json:"url"`

	TypeName      string        `json:"type_name"`
	TypeIcon      string        `json:"type_icon"`
	TypeColor     string        `json:"type_color"`
	PriorityIcon  string        `json:"priority_icon"`
	Assignee      *assigneeView `json:"assignee"`
	Labels        []Label       `json:"labels"`
	CreatedAt     string        `json:"created_at"`
	UpdatedAt     string        `json:"updated_at"`
	DueDate       string        `json:"due_date"`
	WorkspaceKey  string        `json:"workspace_key"`
	WorkspaceName string        `json:"workspace_name"`
	// Importable reports whether the item is in the configured Windshift
	// workspace; only those can start or be linked to a task.
	Importable bool `json:"importable"`
}

type assigneeView struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

// itemStatusView is an item's status and priority with colors already
// normalized to #rrggbb or "".
type itemStatusView struct {
	StatusName    string `json:"status_name"`
	StatusColor   string `json:"status_color"`
	PriorityName  string `json:"priority_name"`
	PriorityColor string `json:"priority_color"`
	Done          bool   `json:"done"`
}

func statusViewOf(it Item) itemStatusView {
	return itemStatusView{
		StatusName: it.StatusName, StatusColor: it.StatusColor,
		PriorityName: it.PriorityName, PriorityColor: it.PriorityColor, Done: it.Done,
	}
}

func itemViewOf(it Item, settings WorkspaceSettings) itemView {
	view := itemView{
		ID: it.ID, Key: it.Key, Title: it.Title, itemStatusView: statusViewOf(it),
		URL:      itemWebURL(settings.BaseURL, it.WorkspaceID, it.ID),
		TypeName: it.TypeName, TypeIcon: it.TypeIcon, TypeColor: it.TypeColor, PriorityIcon: it.PriorityIcon,
		Labels:    nonNil(it.Labels),
		CreatedAt: it.CreatedAt, UpdatedAt: it.UpdatedAt, DueDate: it.DueDate,
		WorkspaceKey: it.WorkspaceKey, WorkspaceName: it.WorkspaceName,
		Importable: it.WorkspaceID == settings.WindshiftWorkspaceID,
	}
	if it.AssigneeID > 0 {
		view.Assignee = &assigneeView{ID: it.AssigneeID, Name: it.AssigneeName, AvatarURL: safeAvatarURL(settings.BaseURL, it.AssigneeAvatar)}
	}
	return view
}

// safeAvatarURL resolves an avatar path against the Windshift instance and
// keeps it only when it stays on that instance's origin, so the UI never
// loads images from (or leaks the page to) another host.
func safeAvatarURL(baseURL, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	base, err := url.Parse(strings.TrimRight(baseURL, "/") + "/")
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") {
		return ""
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	if resolved.Scheme != base.Scheme || resolved.Host != base.Host {
		return ""
	}
	return resolved.String()
}

type itemsListBody struct {
	// Search is the pre-view body of an older UI; View replaces it.
	Search string      `json:"search"`
	Page   int         `json:"page"`
	View   *browseView `json:"view"`
	// MeUserID is the Windshift user the browsing Kandev user chose to be
	// "Me" (#27); zero or missing means the token's owner. It grants
	// nothing new: any user may already filter by "user:<id>".
	MeUserID int `json:"me_user_id"`
	// MeBaseURL is the Windshift URL the choice was made for. A choice made
	// for another URL names a user of another instance and is ignored.
	MeBaseURL string `json:"me_base_url"`
}

func (p *windshiftPlugin) itemsList(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in itemsListBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	// An older UI sends no view; it listed every assignee and every item,
	// completed ones included.
	view := browseView{Assignee: "anyone", IncludeCompleted: true, Search: in.Search}
	if in.View != nil {
		view = *in.View
	}
	if err := view.normalize(); err != nil {
		return nil, err
	}
	if in.MeUserID < 0 {
		return nil, badRequest("unknown Windshift user")
	}
	client, cred, err := p.clientFor(ctx, actx)
	if err != nil {
		return nil, err
	}
	settings := cred.settings
	switch {
	case cred.perUser && settings.Mode() == AuthUserToken:
		// The user's own token: currentUser() is the user, so a choice
		// made for a shared token does not apply.
	case in.MeBaseURL == "" || in.MeBaseURL == settings.BaseURL:
		// Shared token, or OAuth, whose currentUser() is the agent
		// Windshift issued the token to: the user's choice applies.
		view.meUserID = in.MeUserID
	}
	if in.Page < 1 {
		in.Page = 1
	}
	page, err := client.ListItems(ctx, ItemQuery{
		WorkspaceID: view.workspaceID(settings.WindshiftWorkspaceID), Search: view.searchParam(),
		QL: view.ql(), Sort: view.sortParam(), Page: in.Page, PageSize: itemsPageSize,
	})
	if err != nil {
		return nil, err
	}
	items := make([]itemView, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, itemViewOf(it, settings))
	}
	totalPages := page.TotalPages
	if totalPages < 1 {
		totalPages = 1
	}
	return map[string]any{"items": items, "page": in.Page, "total_pages": totalPages, "total_items": page.TotalItems}, nil
}

type itemRefBody struct {
	ItemID int `json:"item_id"`
}

func (b itemRefBody) validate() error {
	if b.ItemID <= 0 {
		return badRequest("choose a Windshift item")
	}
	return nil
}

func (p *windshiftPlugin) linkFor(ctx context.Context, actx pluginsdk.VerifiedActionContext, itemID int) (TaskLink, *Item, error) {
	client, cred, err := p.clientFor(ctx, actx)
	if err != nil {
		return TaskLink{}, nil, err
	}
	workspaceID, settings := actx.WorkspaceID, cred.settings
	item, err := client.GetItem(ctx, itemID)
	if err != nil {
		return TaskLink{}, nil, err
	}
	// The token may see other Windshift workspaces; keep links within the
	// one this Kandev workspace is configured for.
	if item.WorkspaceID != settings.WindshiftWorkspaceID {
		return TaskLink{}, nil, badRequest("that item is not in the configured Windshift workspace")
	}
	return TaskLink{
		WorkspaceID: workspaceID, BaseURL: settings.BaseURL, WindshiftWorkspaceID: settings.WindshiftWorkspaceID,
		ItemID: item.ID, ItemKey: item.Key, ItemTitle: item.Title,
		ItemURL: itemWebURL(settings.BaseURL, item.WorkspaceID, item.ID), TimeProjectID: item.TimeProjectID,
		LinkedBy: actx.ActorID,
	}, item, nil
}

// itemDraft is what the UI needs to prefill Kandev's create-task dialog for
// an item. TaskTitle is already shortened to Kandev's limit; Title stays
// whole so the prompt can carry it.
type itemDraft struct {
	ItemID         int    `json:"item_id"`
	WorkspaceID    int    `json:"windshift_workspace_id"`
	Key            string `json:"key"`
	Title          string `json:"title"`
	URL            string `json:"url"`
	Description    string `json:"description"`
	TypeName       string `json:"type_name"`
	TaskTitle      string `json:"task_title"`
	TitleShortened bool   `json:"title_shortened"`
	// SCMLinks is the item's Development section. It is empty, never
	// missing, when Windshift has none or cannot serve them.
	SCMLinks []scmLinkView `json:"scm_links"`
}

// itemsDraft reads one item of the configured Windshift workspace for the
// "+ Task" menu. It creates nothing: the user confirms Kandev's own dialog,
// and the UI links the new task through task.link.
func (p *windshiftPlugin) itemsDraft(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in itemRefBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	if err := in.validate(); err != nil {
		return nil, err
	}
	link, item, err := p.linkFor(ctx, actx, in.ItemID)
	if err != nil {
		return nil, err
	}
	title, shortened := taskTitle(link.ItemKey, link.ItemTitle)
	return itemDraft{
		ItemID: link.ItemID, WorkspaceID: link.WindshiftWorkspaceID, Key: link.ItemKey, Title: strings.TrimSpace(link.ItemTitle), URL: link.ItemURL,
		Description: strings.TrimSpace(item.Description), TypeName: item.TypeName,
		TaskTitle: title, TitleShortened: shortened,
		SCMLinks: p.itemSCMLinks(ctx, actx, link.ItemID),
	}, nil
}

func (p *windshiftPlugin) taskGet(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	store := p.store()
	link, found, err := store.Link(ctx, actx.TaskID)
	if err != nil {
		return nil, err
	}
	if found && !link.HostLink.settled(link.ItemID) {
		// Tasks linked before the Kandev link existed get it here.
		if linked, ok := p.ensureHostLink(ctx, actx.WorkspaceID, actx.TaskID); ok {
			link = linked
		}
	}
	settings, _, err := store.LoadSettings(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	// workspace_id is the task's own workspace, verified by Kandev; the task
	// panel lists items from it rather than from the active workspace.
	if !found || !link.MatchesSettings(actx.WorkspaceID, settings) {
		return map[string]any{"enabled": true, "link": nil, "workspace_id": actx.WorkspaceID}, nil
	}
	ledger, err := store.Ledger(ctx, actx.TaskID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"enabled": true, "link": link, "workspace_id": actx.WorkspaceID, "item": p.liveItemStatus(ctx, actx, link.ItemID),
		"booked_sessions": len(ledger.BookedSessions), "booked_turns": len(ledger.BookedTurns), "worklogs": len(ledger.WorklogIDs),
		"time_source": settings.TimeSource,
	}
	if ledger.Skipped != "" {
		out["skipped"] = ledger.Skipped
	}
	// The panel warns when Agent turns is chosen but booking would use
	// sessions.
	if settings.TimeSource == TimeSourceTurns {
		out["turns"] = turnsAvailability(ctx, p.Host(), actx.WorkspaceID)
	}
	return out, nil
}

// liveItemStatus reads the linked item's current status for the task panel.
// It is only decoration: any failure returns nil so the panel still loads.
func (p *windshiftPlugin) liveItemStatus(ctx context.Context, actx pluginsdk.VerifiedActionContext, itemID int) *itemStatusView {
	ctx, cancel := context.WithTimeout(ctx, liveStatusTimeout)
	defer cancel()
	client, _, err := p.clientFor(ctx, actx)
	if err != nil {
		return nil
	}
	item, err := client.GetItem(ctx, itemID)
	if err != nil {
		return nil
	}
	view := statusViewOf(*item)
	return &view
}

func (p *windshiftPlugin) taskLink(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in itemRefBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	if err := in.validate(); err != nil {
		return nil, err
	}
	link, _, err := p.linkFor(ctx, actx, in.ItemID)
	if err != nil {
		return nil, err
	}
	if existing, found, err := p.store().Link(ctx, actx.TaskID); err == nil && found {
		// Kandev keeps the task's first link, so its outcome carries over
		// when the same item is linked again.
		link.HostLink = existing.HostLink
	}
	if err := p.store().SaveLink(ctx, actx.TaskID, link); err != nil {
		return nil, err
	}
	if linked, found := p.ensureHostLink(ctx, actx.WorkspaceID, actx.TaskID); found {
		link = linked
	}
	return map[string]any{"link": link}, nil
}

// taskUnlink removes the plugin's link. A link in Kandev's source-issue
// contract cannot be removed; the provider refuses it from now on because
// the task is no longer linked here.
func (p *windshiftPlugin) taskUnlink(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	if err := p.store().DeleteLink(ctx, actx.TaskID); err != nil {
		return nil, err
	}
	return map[string]any{"link": nil}, nil
}

type transitionView struct {
	StatusID       int    `json:"status_id"`
	Name           string `json:"name"`
	IsDone         bool   `json:"is_done"`
	RequiresFields bool   `json:"requires_fields"`
	Color          string `json:"color"`
}

func (p *windshiftPlugin) taskTransitions(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	tc, err := p.completion().loadAs(ctx, actx.WorkspaceID, actx.TaskID, actx.ActorID)
	if err != nil {
		return nil, err
	}
	transitions, err := tc.client.AvailableTransitions(ctx, tc.link.ItemID)
	if err != nil {
		return nil, err
	}
	options := []transitionView{}
	for _, o := range transitions.Options {
		if o.Name == transitions.Current {
			continue
		}
		options = append(options, transitionView{StatusID: o.StatusID, Name: o.Name, IsDone: isDoneStatus(o), RequiresFields: o.RequiresFields, Color: o.Color})
	}
	return map[string]any{"current": transitions.Current, "options": options}, nil
}

type closeBody struct {
	StatusID int    `json:"status_id"`
	Comment  string `json:"comment"`
}

func (p *windshiftPlugin) taskClose(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in closeBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	svc := p.completion()
	defer svc.lockTask(actx.TaskID)()
	tc, err := svc.loadAs(ctx, actx.WorkspaceID, actx.TaskID, actx.ActorID)
	if err != nil {
		return nil, err
	}
	if err := svc.closeItem(ctx, tc, in.StatusID, in.Comment, manualCloseKeys(tc.link.ItemID, in.Comment)); err != nil {
		return nil, err
	}
	if err := svc.clearSkipped(ctx, tc); err != nil {
		return nil, err
	}
	return map[string]any{"closed": true, "item_key": tc.link.ItemKey}, nil
}

func (p *windshiftPlugin) taskBook(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	svc := p.completion()
	defer svc.lockTask(actx.TaskID)()
	tc, err := svc.loadAs(ctx, actx.WorkspaceID, actx.TaskID, actx.ActorID)
	if err != nil {
		return nil, err
	}
	// Sessions still running are left for a later booking, so their time is
	// not cut off at "now" and then lost.
	result, err := svc.bookTime(ctx, tc, time.Time{}, "manual-book")
	if err != nil {
		return nil, err
	}
	if err := svc.clearSkipped(ctx, tc); err != nil {
		return nil, err
	}
	if result.Entries == nil {
		result.Entries = []WorklogEntry{}
	}
	return result, nil
}
