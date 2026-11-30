package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

const metadataItemIDKey = "windshift_item_id"

// itemView is an item as the UI shows it.
type itemView struct {
	ID         int    `json:"id"`
	Key        string `json:"key"`
	Title      string `json:"title"`
	StatusName string `json:"status_name"`
	Done       bool   `json:"done"`
	URL        string `json:"url"`
}

type itemsListBody struct {
	Search string `json:"search"`
	Page   int    `json:"page"`
}

func (p *windshiftPlugin) itemsList(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in itemsListBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	client, settings, err := p.workspaceClient(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if in.Page < 1 {
		in.Page = 1
	}
	page, err := client.ListItems(ctx, ItemQuery{WorkspaceID: settings.WindshiftWorkspaceID, Search: in.Search, Page: in.Page, PageSize: itemsPageSize})
	if err != nil {
		return nil, err
	}
	items := make([]itemView, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, itemView{
			ID: it.ID, Key: it.Key, Title: it.Title, StatusName: it.StatusName, Done: it.Done,
			URL: itemWebURL(settings.BaseURL, it.WorkspaceID, it.ID),
		})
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

func (p *windshiftPlugin) linkFor(ctx context.Context, workspaceID string, itemID int) (TaskLink, *Item, error) {
	client, settings, err := p.workspaceClient(ctx, workspaceID)
	if err != nil {
		return TaskLink{}, nil, err
	}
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
	}, item, nil
}

// itemsImport creates a Kandev task from a Windshift item and links it.
func (p *windshiftPlugin) itemsImport(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in itemRefBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	if err := in.validate(); err != nil {
		return nil, err
	}
	link, item, err := p.linkFor(ctx, actx.WorkspaceID, in.ItemID)
	if err != nil {
		return nil, err
	}
	description := strings.TrimSpace(item.Description)
	if description != "" {
		description += "\n\n"
	}
	description += fmt.Sprintf("Windshift: [%s](%s)", link.ItemKey, link.ItemURL)
	task, err := p.Host().Tasks().Create(ctx, pluginsdk.CreateTaskInput{
		WorkspaceID: actx.WorkspaceID,
		Title:       fmt.Sprintf("%s: %s", link.ItemKey, link.ItemTitle),
		Description: description,
		Metadata:    map[string]any{metadataItemIDKey: link.ItemID},
	})
	if err != nil {
		return nil, fmt.Errorf("creating the Kandev task: %w", err)
	}
	if err := p.store().SaveLink(ctx, task.ID, link); err != nil {
		return nil, err
	}
	return map[string]any{"task_id": task.ID, "link": link}, nil
}

func (p *windshiftPlugin) taskGet(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	store := p.store()
	link, found, err := store.Link(ctx, actx.TaskID)
	if err != nil {
		return nil, err
	}
	settings, _, err := store.LoadSettings(ctx, actx.WorkspaceID)
	if err != nil {
		return nil, err
	}
	// workspace_id is the task's own workspace, verified by Kandev; the task
	// panel lists items from it rather than from the active workspace.
	if !found || !link.MatchesSettings(actx.WorkspaceID, settings) {
		return map[string]any{"link": nil, "workspace_id": actx.WorkspaceID}, nil
	}
	ledger, err := store.Ledger(ctx, actx.TaskID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"link": link, "workspace_id": actx.WorkspaceID,
		"booked_sessions": len(ledger.BookedSessions), "worklogs": len(ledger.WorklogIDs),
	}, nil
}

func (p *windshiftPlugin) taskLink(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in itemRefBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	if err := in.validate(); err != nil {
		return nil, err
	}
	link, _, err := p.linkFor(ctx, actx.WorkspaceID, in.ItemID)
	if err != nil {
		return nil, err
	}
	if err := p.store().SaveLink(ctx, actx.TaskID, link); err != nil {
		return nil, err
	}
	return map[string]any{"link": link}, nil
}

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
}

func (p *windshiftPlugin) taskTransitions(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	tc, err := p.completion().load(ctx, actx.WorkspaceID, actx.TaskID)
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
		options = append(options, transitionView{StatusID: o.StatusID, Name: o.Name, IsDone: isDoneStatus(o), RequiresFields: o.RequiresFields})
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
	tc, err := svc.load(ctx, actx.WorkspaceID, actx.TaskID)
	if err != nil {
		return nil, err
	}
	stepPrefix := fmt.Sprintf("manual-close:%d", p.now().UnixNano())
	if err := svc.closeItem(ctx, tc, in.StatusID, in.Comment, stepPrefix); err != nil {
		return nil, err
	}
	return map[string]any{"closed": true, "item_key": tc.link.ItemKey}, nil
}

func (p *windshiftPlugin) taskBook(ctx context.Context, actx pluginsdk.VerifiedActionContext, _ []byte) (any, error) {
	svc := p.completion()
	defer svc.lockTask(actx.TaskID)()
	tc, err := svc.load(ctx, actx.WorkspaceID, actx.TaskID)
	if err != nil {
		return nil, err
	}
	// Sessions still running are left for a later booking, so their time is
	// not cut off at "now" and then lost.
	result, err := svc.bookTime(ctx, tc, time.Time{}, "manual-book")
	if err != nil {
		return nil, err
	}
	if result.Entries == nil {
		result.Entries = []WorklogEntry{}
	}
	return result, nil
}
