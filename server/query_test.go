package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBrowseViewNormalizeDefaults(t *testing.T) {
	var v browseView
	require.NoError(t, v.normalize())
	assert.Equal(t, browseView{Scope: scopeConfigured, Assignee: "me", Sort: "updated", Order: "desc"}, v)
}

func TestBrowseViewNormalizeRejectsUnknownValues(t *testing.T) {
	for name, v := range map[string]browseView{
		"scope":       {Scope: "everything"},
		"scope zero":  {Scope: "0"},
		"assignee":    {Assignee: "boss"},
		"user id":     {Assignee: "user:abc"},
		"user zero":   {Assignee: "user:0"},
		"sort":        {Sort: "title"},
		"order":       {Order: "sideways"},
		"long list":   {Types: make([]string, maxViewValues+1)},
		"long search": {Search: strings.Repeat("x", maxSearchRunes+1)},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "long list" {
				for i := range v.Types {
					v.Types[i] = "Bug"
				}
			}
			err := v.normalize()
			require.Error(t, err)
			status, _ := classifyError(err)
			assert.Equal(t, 400, status)
		})
	}
}

func TestBrowseViewNormalizeCleansNames(t *testing.T) {
	v := browseView{Types: []string{" Bug ", "", "bug", "Story"}, Statuses: []string{strings.Repeat("é", maxNameRunes+5)}, Search: "  login  "}
	require.NoError(t, v.normalize())
	assert.Equal(t, []string{"Bug", "Story"}, v.Types, "trimmed, empty and case-insensitive duplicates dropped")
	assert.Equal(t, []string{strings.Repeat("é", maxNameRunes)}, v.Statuses, "names are cut to the rune limit")
	assert.Equal(t, "login", v.Search)
}

func TestBuildQL(t *testing.T) {
	cases := []struct {
		name string
		view browseView
		ql   string
	}{
		{"me", browseView{Assignee: "me"}, `assignee = currentUser() AND statusCompleted = false`},
		{"unassigned", browseView{Assignee: "unassigned"}, `assignee IS EMPTY AND statusCompleted = false`},
		{"anyone", browseView{Assignee: "anyone"}, `statusCompleted = false`},
		{"user", browseView{Assignee: "user:42"}, `assignee = 42 AND statusCompleted = false`},
		{"filters", browseView{Assignee: "anyone", Types: []string{"Bug", "Story"}, Statuses: []string{"To Do"}, Priorities: []string{"High"}},
			`type IN ("Bug", "Story") AND status IN ("To Do") AND priority IN ("High")`},
		{"escaping", browseView{Assignee: "anyone", Types: []string{`Say "hi" \ bye`}}, `type IN ("Say \"hi\" \\ bye") AND statusCompleted = false`},
		{"key search", browseView{Assignee: "me", Search: "web-12"},
			`assignee = currentUser() AND statusCompleted = false AND workspaceKey = "WEB" AND key >= "WEB-12" AND key < "WEB-13"`},
		{"key prefix", browseView{Assignee: "anyone", IncludeCompleted: true, Search: "WEB-"}, `workspaceKey = "WEB"`},
		{"key prefix ending in 9", browseView{Assignee: "anyone", IncludeCompleted: true, Search: "WEB-19"}, `workspaceKey = "WEB" AND key >= "WEB-19" AND key < "WEB-2"`},
		{"key prefix of nines", browseView{Assignee: "anyone", IncludeCompleted: true, Search: "WEB-99"}, `workspaceKey = "WEB" AND key >= "WEB-99"`},
		{"key prefix with zero", browseView{Assignee: "anyone", IncludeCompleted: true, Search: "WEB-10"}, `workspaceKey = "WEB" AND key >= "WEB-10" AND key < "WEB-11"`},
		{"text search is not QL", browseView{Assignee: "anyone", IncludeCompleted: true, Search: "fix login"}, ``},
		// Completed items (#41): hidden by default, unless the view asks for
		// them or names its statuses, whichever category those are in.
		{"default hides completed", browseView{}, `assignee = currentUser() AND statusCompleted = false`},
		{"show completed", browseView{IncludeCompleted: true}, `assignee = currentUser()`},
		{"chosen statuses win", browseView{Statuses: []string{"Done"}}, `assignee = currentUser() AND status IN ("Done")`},
		{"chosen statuses with completed shown", browseView{IncludeCompleted: true, Statuses: []string{"Done", "Open"}}, `assignee = currentUser() AND status IN ("Done", "Open")`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := c.view
			require.NoError(t, v.normalize())
			assert.Equal(t, c.ql, v.ql())
		})
	}
}

func TestBrowseViewSearchParam(t *testing.T) {
	assert.Equal(t, "", (browseView{Search: "WEB-12"}).searchParam(), "key queries go through QL")
	assert.Equal(t, "fix login", (browseView{Search: "fix login"}).searchParam())
}

func TestIsKeyQuery(t *testing.T) {
	for q, want := range map[string]bool{
		"WEB-12": true, "web-1": true, "WEB-": true, "A1_B-9": true,
		"WEB": false, "12-3": false, "fix-login": false, "WEB-12a": false, "WEB 12": false, "": false,
	} {
		assert.Equal(t, want, isKeyQuery(q), q)
	}
}

func TestSortParam(t *testing.T) {
	for _, c := range []struct{ sort, order, want string }{
		{"updated", "desc", "-updated_at"},
		{"updated", "asc", "updated_at"},
		{"created", "desc", "-created_at"},
		{"priority", "desc", "-priority"},
		{"due", "asc", "due_date"},
	} {
		v := browseView{Sort: c.sort, Order: c.order}
		require.NoError(t, v.normalize())
		assert.Equal(t, c.want, v.sortParam(), c.sort+" "+c.order)
	}
}

func TestBrowseViewWorkspaceID(t *testing.T) {
	v := browseView{}
	require.NoError(t, v.normalize())
	assert.Equal(t, 7, v.workspaceID(7), "configured")
	v.Scope = scopeAll
	assert.Equal(t, 0, v.workspaceID(7), "all workspaces")
	v.Scope = "9"
	require.NoError(t, v.normalize())
	assert.Equal(t, 9, v.workspaceID(7), "a chosen workspace")
}

func TestBuildQLResolvesMeToTheChosenWindshiftUser(t *testing.T) {
	v := browseView{Assignee: "me", Search: "WEB-"}
	require.NoError(t, v.normalize())
	v.meUserID = 42
	assert.Equal(t, `assignee = 42 AND statusCompleted = false AND workspaceKey = "WEB"`, v.ql())

	other := browseView{Assignee: "user:7"}
	require.NoError(t, other.normalize())
	other.meUserID = 42
	assert.Equal(t, `assignee = 7 AND statusCompleted = false`, other.ql(), "only Me follows the chosen user")
}
