package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	apiPrefix       = "/rest/api/v2"
	maxResponseBody = 4 << 20
)

// WindshiftClient calls the Windshift REST v2 API with a bearer token.
type WindshiftClient struct {
	base  string
	token string
	http  *http.Client
}

// NewWindshiftClient builds a client for one instance. A nil http.Client
// uses a client with a bounded timeout.
func NewWindshiftClient(baseURL, token string, hc *http.Client) *WindshiftClient {
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	return &WindshiftClient{base: strings.TrimRight(baseURL, "/"), token: token, http: hc}
}

func (c *WindshiftClient) url(path string) string { return c.base + apiPrefix + path }

// itemWebURL is an item's page under a Windshift instance origin.
func itemWebURL(baseURL string, workspaceID, itemID int) string {
	return fmt.Sprintf("%s/workspaces/%d/items/%d", strings.TrimRight(baseURL, "/"), workspaceID, itemID)
}

// APIError is a non-2xx Windshift response. It never contains the token.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("windshift: HTTP %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("windshift: HTTP %d", e.Status)
}

// IsAuth reports whether the token was rejected or lacks permission.
func (e *APIError) IsAuth() bool {
	return e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden
}

func (c *WindshiftClient) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	target := c.url(path)
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("windshift: encode request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return fmt.Errorf("windshift: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("windshift: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return fmt.Errorf("windshift: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return parseAPIError(resp.StatusCode, raw)
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("windshift: decode %s response: %w", path, err)
	}
	return nil
}

func parseAPIError(status int, raw []byte) error {
	apiErr := &APIError{Status: status}
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		var structured struct{ Code, Message string }
		if json.Unmarshal(envelope.Error, &structured) == nil {
			apiErr.Code, apiErr.Message = structured.Code, structured.Message
		} else {
			_ = json.Unmarshal(envelope.Error, &apiErr.Code)
		}
		if apiErr.Message == "" {
			apiErr.Message = envelope.Message
		}
	}
	if len(apiErr.Message) > 300 {
		apiErr.Message = apiErr.Message[:300]
	}
	return apiErr
}

type pagination struct {
	Page       int `json:"page"`
	PageSize   int `json:"page_size"`
	TotalItems int `json:"total_items"`
	TotalPages int `json:"total_pages"`
}

// Item is the subset of a Windshift work item the plugin uses.
type Item struct {
	ID            int
	WorkspaceID   int
	TimeProjectID int
	Key           string
	Title         string
	Description   string
	StatusName    string
	StatusColor   string
	PriorityName  string
	PriorityColor string
	Done          bool

	WorkspaceKey   string
	WorkspaceName  string
	TypeName       string
	TypeIcon       string
	TypeColor      string
	PriorityIcon   string
	AssigneeID     int
	AssigneeName   string
	AssigneeAvatar string
	Labels         []Label
	CreatedAt      string
	UpdatedAt      string
	DueDate        string
}

// Label is an item label. Color is normalized to #rrggbb or "".
type Label struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type rawItem struct {
	ID            int  `json:"id"`
	WorkspaceID   int  `json:"workspace_id"`
	TimeProjectID *int `json:"time_project_id"`
	// EffectiveProjectID is the time project after inheritance; items
	// that inherit theirs have only this one.
	EffectiveProjectID *int    `json:"effective_project_id"`
	Key                string  `json:"key"`
	Title              string  `json:"title"`
	Description        string  `json:"description"`
	StatusName         string  `json:"status_name"`
	StatusColor        string  `json:"status_color"`
	PriorityName       string  `json:"priority_name"`
	PriorityColor      string  `json:"priority_color"`
	CompletedAt        *string `json:"completed_at"`

	WorkspaceKey   string  `json:"workspace_key"`
	WorkspaceName  string  `json:"workspace_name"`
	TypeName       string  `json:"item_type_name"`
	TypeIcon       string  `json:"item_type_icon"`
	TypeColor      string  `json:"item_type_color"`
	PriorityIcon   string  `json:"priority_icon"`
	AssigneeID     *int    `json:"assignee_id"`
	AssigneeName   string  `json:"assignee_name"`
	AssigneeAvatar string  `json:"assignee_avatar"`
	Labels         []Label `json:"labels"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	DueDate        *string `json:"due_date"`
}

func (r rawItem) item() Item {
	it := Item{
		ID: r.ID, WorkspaceID: r.WorkspaceID, Key: r.Key, Title: r.Title, Description: r.Description,
		StatusName: r.StatusName, Done: r.CompletedAt != nil,
		StatusColor: normalizeColor(r.StatusColor), PriorityName: r.PriorityName, PriorityColor: normalizeColor(r.PriorityColor),
		WorkspaceKey: r.WorkspaceKey, WorkspaceName: r.WorkspaceName,
		TypeName: r.TypeName, TypeIcon: r.TypeIcon, TypeColor: normalizeColor(r.TypeColor), PriorityIcon: r.PriorityIcon,
		AssigneeName: r.AssigneeName, AssigneeAvatar: r.AssigneeAvatar,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.AssigneeID != nil {
		it.AssigneeID = *r.AssigneeID
	}
	if r.DueDate != nil {
		it.DueDate = *r.DueDate
	}
	for _, l := range r.Labels {
		it.Labels = append(it.Labels, Label{ID: l.ID, Name: l.Name, Color: normalizeColor(l.Color)})
	}
	if r.TimeProjectID != nil && *r.TimeProjectID > 0 {
		it.TimeProjectID = *r.TimeProjectID
	} else if r.EffectiveProjectID != nil {
		it.TimeProjectID = *r.EffectiveProjectID
	}
	return it
}

// ItemQuery filters the item list. A zero WorkspaceID lists every
// workspace the token can see. QL is ANDed with the other filters; an empty
// Sort means newest-updated first.
type ItemQuery struct {
	WorkspaceID int
	Search      string
	QL          string
	Sort        string
	Page        int
	PageSize    int
}

// ItemPage is one page of items.
type ItemPage struct {
	Items      []Item
	TotalPages int
	TotalItems int
}

// ListItems returns one page of items, newest-updated first unless q.Sort
// says otherwise.
func (c *WindshiftClient) ListItems(ctx context.Context, q ItemQuery) (*ItemPage, error) {
	sort := q.Sort
	if sort == "" {
		sort = "-updated_at"
	}
	query := url.Values{"sort": {sort}}
	if ql := strings.TrimSpace(q.QL); ql != "" {
		query.Set("ql", ql)
	}
	if q.WorkspaceID > 0 {
		query.Set("workspace_id", strconv.Itoa(q.WorkspaceID))
	}
	if q.Page > 0 {
		query.Set("page", strconv.Itoa(q.Page))
	}
	if q.PageSize > 0 {
		query.Set("page_size", strconv.Itoa(q.PageSize))
	}
	if s := strings.TrimSpace(q.Search); s != "" {
		query.Set("search", s)
	}
	var out struct {
		Data       []rawItem  `json:"data"`
		Pagination pagination `json:"pagination"`
	}
	if err := c.do(ctx, http.MethodGet, "/items", query, nil, &out); err != nil {
		return nil, err
	}
	page := &ItemPage{TotalPages: out.Pagination.TotalPages, TotalItems: out.Pagination.TotalItems}
	for _, r := range out.Data {
		page.Items = append(page.Items, r.item())
	}
	return page, nil
}

// GetItem reads one item.
func (c *WindshiftClient) GetItem(ctx context.Context, itemID int) (*Item, error) {
	var out struct {
		Data rawItem `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/items/%d", itemID), nil, nil, &out); err != nil {
		return nil, err
	}
	it := out.Data.item()
	return &it, nil
}

// Transition is one status an item may move to. StatusID is the value for
// Transition's to_status_id.
type Transition struct {
	StatusID       int
	Name           string
	BuiltinKey     string
	Value          string
	RequiresFields bool
	Color          string
}

// Transitions lists the statuses allowed from the item's current status.
type Transitions struct {
	Current string
	Options []Transition
}

// AvailableTransitions lists allowed target statuses, including the current one.
func (c *WindshiftClient) AvailableTransitions(ctx context.Context, itemID int) (*Transitions, error) {
	var out struct {
		Data struct {
			Current string `json:"current_status"`
			Options []struct {
				ID         int    `json:"id"`
				Name       string `json:"name"`
				BuiltinKey string `json:"builtin_key"`
				Value      string `json:"value"`
				Color      string `json:"category_color"`
				Screen     *struct {
					RequiredFieldCount int `json:"required_field_count"`
				} `json:"screen"`
			} `json:"available_transitions"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/items/%d/available-transitions", itemID), nil, nil, &out); err != nil {
		return nil, err
	}
	result := &Transitions{Current: out.Data.Current}
	for _, o := range out.Data.Options {
		result.Options = append(result.Options, Transition{
			StatusID: o.ID, Name: o.Name, BuiltinKey: o.BuiltinKey, Value: o.Value,
			RequiresFields: o.Screen != nil && o.Screen.RequiredFieldCount > 0,
			Color:          normalizeColor(o.Color),
		})
	}
	return result, nil
}

// Transition moves an item to a status.
func (c *WindshiftClient) Transition(ctx context.Context, itemID, statusID int) error {
	body := map[string]any{"to_status_id": statusID, "fields": map[string]any{}}
	return c.do(ctx, http.MethodPost, fmt.Sprintf("/items/%d/transition", itemID), nil, body, nil)
}

// Comment posts a public comment on an item and returns its id, which is
// zero when Windshift does not report one.
func (c *WindshiftClient) Comment(ctx context.Context, itemID int, content string) (int, error) {
	body := map[string]any{"content": content, "is_private": false}
	var out struct {
		Data struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, fmt.Sprintf("/items/%d/comments", itemID), nil, body, &out); err != nil {
		return 0, err
	}
	return out.Data.ID, nil
}

// WorklogRequest is one time entry. Times are local HH:MM in Timezone.
type WorklogRequest struct {
	ProjectID       int
	ItemID          int
	Date            string
	StartTime       string
	EndTime         string
	DurationMinutes int
	Timezone        string
	Description     string
}

// CreateWorklog books a time entry and returns its id.
func (c *WindshiftClient) CreateWorklog(ctx context.Context, r WorklogRequest) (int, error) {
	body := map[string]any{
		"project_id": r.ProjectID, "item_id": r.ItemID, "date": r.Date,
		"start_time": r.StartTime, "end_time": r.EndTime, "duration": "",
		"duration_minutes": r.DurationMinutes, "timezone": r.Timezone, "description": r.Description,
	}
	var out struct {
		Data struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, "/time/worklogs", nil, body, &out); err != nil {
		return 0, err
	}
	return out.Data.ID, nil
}

// Workspace is a Windshift workspace.
type Workspace struct {
	ID   int    `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

// ListWorkspaces returns active, non-template workspaces visible to the token.
func (c *WindshiftClient) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	var out struct {
		Data []struct {
			ID         int    `json:"id"`
			Key        string `json:"key"`
			Name       string `json:"name"`
			Active     bool   `json:"active"`
			IsTemplate bool   `json:"is_template"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/workspaces", url.Values{"page_size": {"200"}}, nil, &out); err != nil {
		return nil, err
	}
	var result []Workspace
	for _, w := range out.Data {
		if w.Active && !w.IsTemplate {
			result = append(result, Workspace{ID: w.ID, Key: w.Key, Name: w.Name})
		}
	}
	return result, nil
}

// TimeProject is a Windshift time-tracking project.
type TimeProject struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// ListTimeProjects returns active time projects of a workspace.
func (c *WindshiftClient) ListTimeProjects(ctx context.Context, workspaceID int) ([]TimeProject, error) {
	var out struct {
		Data []struct {
			ID     int    `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/workspaces/%d/time-projects", workspaceID), nil, nil, &out); err != nil {
		return nil, err
	}
	var result []TimeProject
	for _, p := range out.Data {
		if p.Status == "" || p.Status == "Active" {
			result = append(result, TimeProject{ID: p.ID, Name: p.Name})
		}
	}
	return result, nil
}

// Status is a workspace status. Color is its category color, normalized;
// Done is set when its category counts as completed.
type Status struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	BuiltinKey string `json:"builtin_key"`
	Color      string `json:"color"`
	Done       bool   `json:"done,omitempty"`
}

// ListStatuses returns a workspace's statuses.
func (c *WindshiftClient) ListStatuses(ctx context.Context, workspaceID int) ([]Status, error) {
	var out struct {
		Data []struct {
			ID         int    `json:"id"`
			Name       string `json:"name"`
			BuiltinKey string `json:"builtin_key"`
			Category   *struct {
				Color       string `json:"color"`
				IsCompleted bool   `json:"is_completed"`
			} `json:"category"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/workspaces/%d/statuses", workspaceID), nil, nil, &out); err != nil {
		return nil, err
	}
	result := make([]Status, 0, len(out.Data))
	for _, s := range out.Data {
		st := Status{ID: s.ID, Name: s.Name, BuiltinKey: s.BuiltinKey}
		if s.Category != nil {
			st.Color = normalizeColor(s.Category.Color)
			st.Done = s.Category.IsCompleted
		}
		result = append(result, st)
	}
	return result, nil
}

// CatalogEntry is an item type or priority. Icon is a Lucide icon name;
// Color is normalized to #rrggbb or "".
type CatalogEntry struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Icon      string `json:"icon"`
	Color     string `json:"color"`
	SortOrder int    `json:"sort_order"`
}

func (c *WindshiftClient) listCatalog(ctx context.Context, path string) ([]CatalogEntry, error) {
	var out struct {
		Data []CatalogEntry `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	for i := range out.Data {
		out.Data[i].Color = normalizeColor(out.Data[i].Color)
	}
	return out.Data, nil
}

// ListItemTypes returns the item types available in a workspace.
func (c *WindshiftClient) ListItemTypes(ctx context.Context, workspaceID int) ([]CatalogEntry, error) {
	return c.listCatalog(ctx, fmt.Sprintf("/workspaces/%d/item-types", workspaceID))
}

// ListPriorities returns the priorities available in a workspace.
func (c *WindshiftClient) ListPriorities(ctx context.Context, workspaceID int) ([]CatalogEntry, error) {
	return c.listCatalog(ctx, fmt.Sprintf("/workspaces/%d/priorities", workspaceID))
}

// User is a Windshift user as the assignee picker shows it. AvatarURL is
// exactly what Windshift returned, often a path relative to the instance.
type User struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

type rawUser struct {
	ID        int     `json:"id"`
	Username  string  `json:"username"`
	FullName  string  `json:"full_name"`
	AvatarURL *string `json:"avatar_url"`
}

func (r rawUser) user() User {
	u := User{ID: r.ID, Name: strings.TrimSpace(r.FullName)}
	if u.Name == "" {
		u.Name = r.Username
	}
	if r.AvatarURL != nil {
		u.AvatarURL = *r.AvatarURL
	}
	return u
}

// ListAssignableUsers returns the users that can be assigned items in a
// workspace. It needs the users:read scope.
func (c *WindshiftClient) ListAssignableUsers(ctx context.Context, workspaceID int) ([]User, error) {
	var out struct {
		Data []rawUser `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/workspaces/%d/assignable-users", workspaceID), nil, nil, &out); err != nil {
		return nil, err
	}
	result := make([]User, 0, len(out.Data))
	for _, r := range out.Data {
		result = append(result, r.user())
	}
	return result, nil
}

// CurrentUser returns the token's owner. It needs the users:read scope.
func (c *WindshiftClient) CurrentUser(ctx context.Context) (*User, error) {
	var out struct {
		Data rawUser `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/users/me", nil, nil, &out); err != nil {
		return nil, err
	}
	u := out.Data.user()
	return &u, nil
}

// SCMLink is one entry of an item's Development section: a branch, pull
// request or commit Windshift detected for the item. ExternalID is the
// branch name, the pull request number or the commit SHA. Windshift added
// the route after 0.9.6; older instances answer 404.
type SCMLink struct {
	ID                    int    `json:"id"`
	ItemID                int    `json:"item_id"`
	WorkspaceRepositoryID int    `json:"workspace_repository_id"`
	LinkType              string `json:"link_type"`
	ExternalID            string `json:"external_id"`
	ExternalURL           string `json:"external_url"`
	Title                 string `json:"title"`
	State                 string `json:"state"`
	RepositoryName        string `json:"repository_name"`
	RepositoryURL         string `json:"repository_url"`
	ProviderType          string `json:"provider_type"`
	CreatedAt             string `json:"created_at"`
	UpdatedAt             string `json:"updated_at"`
}

// ListSCMLinks reads an item's SCM links.
func (c *WindshiftClient) ListSCMLinks(ctx context.Context, itemID int) ([]SCMLink, error) {
	var out struct {
		Data []SCMLink `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/items/%d/scm-links", itemID), nil, nil, &out); err != nil {
		return nil, err
	}
	return nonNil(out.Data), nil
}
