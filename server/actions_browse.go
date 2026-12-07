package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

const (
	// facetTTL bounds how stale the browser's filter choices can get.
	facetTTL = 5 * time.Minute
	// maxFacetWorkspaces and facetConcurrency bound the lookups made for
	// "All workspaces".
	maxFacetWorkspaces = 25
	facetConcurrency   = 4
)

// facetCache keeps Windshift lookups for the item browser's filters. Keys
// start with the Kandev workspace id, whose token made the lookup, so one
// workspace's token never answers for another.
type facetCache struct {
	mu      sync.Mutex
	entries map[string]facetEntry
}

type facetEntry struct {
	at    time.Time
	value any
}

func (c *facetCache) get(key string, now time.Time) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.Sub(e.at) >= facetTTL || now.Before(e.at) {
		return nil, false
	}
	return e.value, true
}

func (c *facetCache) put(key string, now time.Time, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]facetEntry{}
	}
	c.entries[key] = facetEntry{at: now, value: value}
}

// forget drops every entry of one Kandev workspace.
func (c *facetCache) forget(workspaceID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.entries {
		if strings.HasPrefix(key, workspaceID+"|") {
			delete(c.entries, key)
		}
	}
}

// cachedLookup returns a cached value or loads and caches it. Failures are
// not cached.
func cachedLookup[T any](p *windshiftPlugin, key string, load func() (T, error)) (T, error) {
	if v, ok := p.facets.get(key, p.now()); ok {
		return v.(T), nil
	}
	v, err := load()
	if err != nil {
		return v, err
	}
	p.facets.put(key, p.now(), v)
	return v, nil
}

type facetsBody struct {
	Scope string `json:"scope"`
}

type facetValue struct {
	Name  string `json:"name"`
	Icon  string `json:"icon,omitempty"`
	Color string `json:"color"`
	// Done marks a status in a completed category.
	Done  bool `json:"done,omitempty"`
	order int
}

type workspaceFacets struct {
	types, priorities []CatalogEntry
	statuses          []Status
}

// itemsFacets returns what the item browser's filters offer: workspaces,
// item types, statuses, priorities and assignable users. Types, statuses
// and priorities are merged by name across workspaces, matching how the
// list filters them.
func (p *windshiftPlugin) itemsFacets(ctx context.Context, actx pluginsdk.VerifiedActionContext, body []byte) (any, error) {
	var in facetsBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	view := browseView{Scope: in.Scope}
	if err := view.normalize(); err != nil {
		return nil, err
	}
	client, cred, err := p.clientFor(ctx, actx)
	if err != nil {
		return nil, err
	}
	settings := cred.settings
	prefix := fmt.Sprintf("%s|%s|", actx.WorkspaceID, settings.BaseURL)
	if cred.perUser {
		// Each user's own credential may see different workspaces and users.
		prefix += actorKey(cred.actorID) + "|"
	}

	workspaces, err := cachedLookup(p, prefix+"workspaces", func() ([]Workspace, error) { return client.ListWorkspaces(ctx) })
	if err != nil {
		return nil, err
	}
	targets := []int{view.workspaceID(settings.WindshiftWorkspaceID)}
	if targets[0] == 0 {
		targets = targets[:0]
		for _, w := range workspaces {
			if len(targets) == maxFacetWorkspaces {
				break
			}
			targets = append(targets, w.ID)
		}
	}
	perWorkspace, err := p.loadWorkspaceFacets(ctx, client, prefix, targets, view.Scope == scopeAll)
	if err != nil {
		return nil, err
	}

	var types, priorities, statuses []facetValue
	for _, wf := range perWorkspace {
		for _, t := range wf.types {
			types = append(types, facetValue{Name: t.Name, Icon: t.Icon, Color: t.Color, order: t.SortOrder})
		}
		for _, pr := range wf.priorities {
			priorities = append(priorities, facetValue{Name: pr.Name, Icon: pr.Icon, Color: pr.Color, order: pr.SortOrder})
		}
		for _, s := range wf.statuses {
			statuses = append(statuses, facetValue{Name: s.Name, Color: s.Color, Done: s.Done})
		}
	}

	// Users come from one workspace: the chosen one, or the configured one
	// for "All workspaces". users:read is optional; without it the picker
	// offers only Me, Unassigned and Anyone.
	usersWorkspace := view.workspaceID(settings.WindshiftWorkspaceID)
	if usersWorkspace == 0 {
		usersWorkspace = settings.WindshiftWorkspaceID
	}
	usersAvailable := true
	users, err := cachedLookup(p, fmt.Sprintf("%susers|%d", prefix, usersWorkspace), func() ([]User, error) {
		return client.ListAssignableUsers(ctx, usersWorkspace)
	})
	if err != nil {
		if !isAuthError(err) {
			return nil, err
		}
		usersAvailable, users = false, nil
	}
	userViews := make([]assigneeView, 0, len(users))
	for _, u := range users {
		userViews = append(userViews, assigneeView{ID: u.ID, Name: u.Name, AvatarURL: safeAvatarURL(settings.BaseURL, u.AvatarURL)})
	}
	var me map[string]any
	if usersAvailable {
		if u, err := cachedLookup(p, prefix+"me", func() (*User, error) { return client.CurrentUser(ctx) }); err == nil {
			me = map[string]any{"id": u.ID, "name": u.Name}
		}
	}

	return map[string]any{
		"workspaces": nonNil(workspaces), "configured_workspace_id": settings.WindshiftWorkspaceID,
		"types": mergeFacets(types, true), "priorities": mergeFacets(priorities, true), "statuses": doneLast(mergeFacets(statuses, false)),
		"users": userViews, "users_available": usersAvailable, "me": me,
		"base_url": settings.BaseURL, "auth_mode": settings.Mode(),
	}, nil
}

// loadWorkspaceFacets reads types, priorities and statuses of each
// workspace, a few at a time. With lenient set ("All workspaces"), a
// workspace that fails is skipped instead of failing the whole answer.
func (p *windshiftPlugin) loadWorkspaceFacets(ctx context.Context, client *WindshiftClient, prefix string, ids []int, lenient bool) ([]workspaceFacets, error) {
	results := make([]workspaceFacets, len(ids))
	errs := make([]error, len(ids))
	sem := make(chan struct{}, facetConcurrency)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i], errs[i] = cachedLookup(p, fmt.Sprintf("%scatalog|%d", prefix, id), func() (workspaceFacets, error) {
				var wf workspaceFacets
				var err error
				if wf.types, err = client.ListItemTypes(ctx, id); err != nil {
					return wf, err
				}
				if wf.priorities, err = client.ListPriorities(ctx, id); err != nil {
					return wf, err
				}
				wf.statuses, err = client.ListStatuses(ctx, id)
				return wf, err
			})
		}()
	}
	wg.Wait()
	var loaded []workspaceFacets
	for i, err := range errs {
		if err != nil {
			if !lenient {
				return nil, err
			}
			continue
		}
		loaded = append(loaded, results[i])
	}
	if len(loaded) == 0 && len(ids) > 0 {
		return nil, errors.Join(errs...)
	}
	return loaded, nil
}

// mergeFacets keeps the first entry of each case-insensitive name and,
// when sorted is set, orders them by Windshift's sort order.
func mergeFacets(values []facetValue, sorted bool) []facetValue {
	out := []facetValue{}
	seen := map[string]bool{}
	for _, v := range values {
		key := strings.ToLower(strings.TrimSpace(v.Name))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	if sorted {
		sort.SliceStable(out, func(i, j int) bool { return out[i].order < out[j].order })
	}
	return out
}

// doneLast moves statuses in a completed category behind the open ones,
// keeping Windshift's order within each group. A name that is done in one
// workspace and open in another keeps its first workspace's flag; the list
// itself filters each item by its own status category.
func doneLast(statuses []facetValue) []facetValue {
	sort.SliceStable(statuses, func(i, j int) bool { return !statuses[i].Done && statuses[j].Done })
	return statuses
}

func isAuthError(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.IsAuth()
}
