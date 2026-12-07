package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits on a browse view. They keep the generated QL small; real filters
// are far below them.
const (
	maxViewValues  = 50
	maxNameRunes   = 100
	maxSearchRunes = 200

	scopeConfigured = "configured"
	scopeAll        = "all"
)

// browseView is the item browser's filter and sort, as the UI sends it.
// The server turns it into Windshift QL, so no free-form QL ever reaches
// Windshift with the workspace's shared token.
type browseView struct {
	// Scope is "configured", "all", or a Windshift workspace id.
	Scope string `json:"scope"`
	// Assignee is "me", "unassigned", "anyone" or "user:<id>". "me" stays a
	// mode, not an id, so stored views keep working whoever "me" turns out
	// to be: the Windshift user the browsing Kandev user chose (meUserID),
	// or else the token's owner (#27).
	Assignee   string   `json:"assignee"`
	Types      []string `json:"types"`
	Statuses   []string `json:"statuses"`
	Priorities []string `json:"priorities"`
	// Sort is "updated", "created", "priority" or "due"; Order "asc" or "desc".
	Sort   string `json:"sort"`
	Order  string `json:"order"`
	Search string `json:"search"`
	// IncludeCompleted lists items whose status is in a completed category
	// too. Off by default, so views stored before it existed hide them (#41).
	// Statuses chosen explicitly win: a view that names its statuses lists
	// them whatever their category, so picking "Done" never comes back empty.
	IncludeCompleted bool `json:"include_completed"`

	// meUserID is the Windshift user "me" stands for, when the browsing
	// user chose one. Zero means the token's owner. It is not part of the
	// stored view.
	meUserID int
}

var sortFields = map[string]string{
	"updated": "updated_at", "created": "created_at", "priority": "priority", "due": "due_date",
}

// keyQuery matches an item key or key prefix such as "WEB-12" or "WEB-".
var keyQuery = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]*$`)

func isKeyQuery(s string) bool { return keyQuery.MatchString(s) }

// normalize fills in defaults, cleans the name lists and rejects values
// outside the whitelists.
func (v *browseView) normalize() error {
	v.Scope = strings.TrimSpace(v.Scope)
	switch v.Scope {
	case "":
		v.Scope = scopeConfigured
	case scopeConfigured, scopeAll:
	default:
		if id, err := strconv.Atoi(v.Scope); err != nil || id < 1 {
			return badRequest("unknown workspace scope")
		}
	}

	v.Assignee = strings.TrimSpace(v.Assignee)
	switch {
	case v.Assignee == "":
		v.Assignee = "me"
	case v.Assignee == "me", v.Assignee == "unassigned", v.Assignee == "anyone":
	case strings.HasPrefix(v.Assignee, "user:"):
		if id, err := strconv.Atoi(strings.TrimPrefix(v.Assignee, "user:")); err != nil || id < 1 {
			return badRequest("unknown assignee")
		}
	default:
		return badRequest("unknown assignee")
	}

	if v.Sort == "" {
		v.Sort = "updated"
	}
	if _, ok := sortFields[v.Sort]; !ok {
		return badRequest("unknown sort")
	}
	if v.Order == "" {
		v.Order = "desc"
	}
	if v.Order != "asc" && v.Order != "desc" {
		return badRequest("unknown sort order")
	}

	v.Search = strings.TrimSpace(v.Search)
	if utf8.RuneCountInString(v.Search) > maxSearchRunes {
		return badRequest("the search is too long")
	}

	var err error
	if v.Types, err = cleanNames(v.Types); err != nil {
		return err
	}
	if v.Statuses, err = cleanNames(v.Statuses); err != nil {
		return err
	}
	v.Priorities, err = cleanNames(v.Priorities)
	return err
}

// cleanNames trims names, cuts them to maxNameRunes, and drops empty and
// case-insensitive duplicate entries.
func cleanNames(names []string) ([]string, error) {
	if len(names) > maxViewValues {
		return nil, badRequest("too many filter values")
	}
	var out []string
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if utf8.RuneCountInString(name) > maxNameRunes {
			name = string([]rune(name)[:maxNameRunes])
		}
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out, nil
}

// ql builds the Windshift QL for a normalized view. Names are compared
// case-insensitively by Windshift, so one filter works across workspaces.
func (v browseView) ql() string {
	var clauses []string
	switch {
	case v.Assignee == "me" && v.meUserID > 0:
		clauses = append(clauses, "assignee = "+strconv.Itoa(v.meUserID))
	case v.Assignee == "me":
		clauses = append(clauses, "assignee = currentUser()")
	case v.Assignee == "unassigned":
		clauses = append(clauses, "assignee IS EMPTY")
	case strings.HasPrefix(v.Assignee, "user:"):
		clauses = append(clauses, "assignee = "+strings.TrimPrefix(v.Assignee, "user:"))
	}
	for _, f := range []struct {
		field  string
		values []string
	}{{"type", v.Types}, {"status", v.Statuses}, {"priority", v.Priorities}} {
		if len(f.values) == 0 {
			continue
		}
		quoted := make([]string, len(f.values))
		for i, value := range f.values {
			quoted[i] = qlString(value)
		}
		clauses = append(clauses, fmt.Sprintf("%s IN (%s)", f.field, strings.Join(quoted, ", ")))
	}
	if !v.IncludeCompleted && len(v.Statuses) == 0 {
		// statusCompleted is the status category's "completed" flag, so
		// custom done-like statuses are hidden too, not only "Done".
		clauses = append(clauses, "statusCompleted = false")
	}
	if isKeyQuery(v.Search) {
		clauses = append(clauses, keyPrefixQL(v.Search))
	}
	return strings.Join(clauses, " AND ")
}

// keyPrefixQL matches the keys that start with a key query, so WEB-12 finds
// WEB-12 and WEB-120. Windshift's QL has no "starts with" for keys (its "~"
// is limited to text fields), so it is a range: within the workspace, keys
// from "WEB-12" up to, not including, "WEB-13". Windshift stores workspace
// keys in upper case.
func keyPrefixQL(search string) string {
	query := strings.ToUpper(search)
	dash := strings.LastIndex(query, "-")
	workspaceKey, number := query[:dash], query[dash+1:]
	clause := "workspaceKey = " + qlString(workspaceKey)
	if number == "" {
		return clause
	}
	clause += " AND key >= " + qlString(query)
	// The upper bound bumps the last digit that isn't a 9 and drops what
	// follows: 12 -> 13, 19 -> 2, 129 -> 13. An all-9 number has none; no
	// key of the workspace sorts after it without starting with it.
	next := strings.TrimRight(number, "9")
	if next != "" {
		next = next[:len(next)-1] + string(next[len(next)-1]+1)
		clause += " AND key < " + qlString(workspaceKey+"-"+next)
	}
	return clause
}

// searchParam is the text search sent beside the QL. Key queries are
// matched through QL instead, because Windshift's search only matches a
// complete key.
func (v browseView) searchParam() string {
	if isKeyQuery(v.Search) {
		return ""
	}
	return v.Search
}

// sortParam is Windshift's sort parameter.
func (v browseView) sortParam() string {
	field := sortFields[v.Sort]
	if v.Order == "desc" {
		return "-" + field
	}
	return field
}

// workspaceID is the Windshift workspace to list, or 0 for all of them.
func (v browseView) workspaceID(configured int) int {
	switch v.Scope {
	case scopeAll:
		return 0
	case scopeConfigured, "":
		return configured
	}
	id, _ := strconv.Atoi(v.Scope)
	return id
}

// qlString quotes a QL string literal; Windshift unescapes backslashes.
func qlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
