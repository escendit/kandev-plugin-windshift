package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

const (
	// maxSCMLinks bounds the links one draft carries; the newest are kept.
	maxSCMLinks = 50
	// maxSCMTitleRunes and maxSCMExternalIDRunes bound the free-text fields.
	maxSCMTitleRunes      = 200
	maxSCMExternalIDRunes = 255
)

// scmLinkView is the allowlisted part of a Windshift SCM link the UI uses to
// prefill Kandev's create-task dialog: which repository, which branch, and
// the pull requests and commits to mention in the description.
type scmLinkView struct {
	LinkType       string `json:"link_type"`
	ExternalID     string `json:"external_id"`
	ExternalURL    string `json:"external_url"`
	Title          string `json:"title"`
	State          string `json:"state"`
	RepositoryName string `json:"repository_name"`
	RepositoryURL  string `json:"repository_url"`
	ProviderType   string `json:"provider_type"`
	UpdatedAt      string `json:"updated_at"`
}

var scmLinkTypes = map[string]bool{"branch": true, "pull_request": true, "commit": true}

// itemSCMLinks reads an item's SCM links for a draft. The links only improve
// the prefill, so any failure (Windshift 0.9.6 and older have no such route)
// yields an empty list instead of failing the draft. Call it only for an item
// that already passed the configured-workspace check.
func (p *windshiftPlugin) itemSCMLinks(ctx context.Context, actx pluginsdk.VerifiedActionContext, itemID int) []scmLinkView {
	views := []scmLinkView{}
	client, _, err := p.clientFor(ctx, actx)
	if err != nil {
		return views
	}
	links, err := client.ListSCMLinks(ctx, itemID)
	if err != nil {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
			log.Printf("windshift: read SCM links of item %d: %v", itemID, err)
		}
		return views
	}
	return scmLinkViews(links)
}

// scmLinkViews keeps known link types, newest first, with safe URLs and
// bounded text.
func scmLinkViews(links []SCMLink) []scmLinkView {
	views := make([]scmLinkView, 0, len(links))
	for _, l := range links {
		linkType := strings.TrimSpace(l.LinkType)
		externalID := truncateRunes(strings.TrimSpace(l.ExternalID), maxSCMExternalIDRunes)
		if !scmLinkTypes[linkType] || externalID == "" {
			continue
		}
		views = append(views, scmLinkView{
			LinkType:       linkType,
			ExternalID:     externalID,
			ExternalURL:    safeExternalURL(l.ExternalURL),
			Title:          truncateRunes(strings.TrimSpace(l.Title), maxSCMTitleRunes),
			State:          strings.ToLower(strings.TrimSpace(l.State)),
			RepositoryName: truncateRunes(strings.TrimSpace(l.RepositoryName), maxSCMExternalIDRunes),
			RepositoryURL:  safeExternalURL(l.RepositoryURL),
			ProviderType:   strings.ToLower(strings.TrimSpace(l.ProviderType)),
			UpdatedAt:      strings.TrimSpace(l.UpdatedAt),
		})
	}
	sort.SliceStable(views, func(i, j int) bool { return scmTime(views[i].UpdatedAt).After(scmTime(views[j].UpdatedAt)) })
	if len(views) > maxSCMLinks {
		views = views[:maxSCMLinks]
	}
	return views
}

// scmTime parses an RFC 3339 timestamp; unparsable ones sort last.
func scmTime(raw string) time.Time {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}
	}
	return t
}

// safeExternalURL keeps an absolute http(s) URL without credentials, query
// or fragment. Windshift already strips these; this guards the UI anyway.
func safeExternalURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}
