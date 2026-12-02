package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Host methods and workspace grants of Kandev's source-issue contract, as
// capability discovery reports them.
const (
	sourceIssueLinkMethod  = "LinkTaskSourceIssueExact"
	sourceIssueReadMethod  = "GetSourceIssueCapabilitiesExact"
	sourceIssuesWriteGrant = "host.v2.write:source_issues"
	sourceIssuesReadGrant  = "host.v2.read:source_issues"
)

// HostLink statuses.
const (
	hostLinkLinked          = "linked"
	hostLinkConflict        = "conflict"
	hostLinkNeedsPermission = "needs_permission"
	hostLinkUnavailable     = "unavailable"
	hostLinkError           = "error"
)

const (
	hostLinkOlderKandevReason = "Linking tasks to Windshift items in Kandev needs Kandev 0.106.0 or later."
	hostLinkPermissionReason  = "Allow the Windshift plugin to link tasks (" + sourceIssuesWriteGrant + ") and read them (" +
		sourceIssuesReadGrant + ") in this workspace's plugin permissions, so other Kandev features can use the linked item."
	hostLinkReadReason     = "Allow the Windshift plugin to read linked items (" + sourceIssuesReadGrant + ") in this workspace's plugin permissions, so other Kandev features can use them."
	hostLinkConflictReason = "Kandev already has a source issue for this task (another Windshift item, or a Jira or Linear issue) and keeps it. The Windshift panel still uses this link."
)

// HostLink records linking a task to its item in Kandev's source-issue
// contract. Kandev keeps the first link of a task for good, so a task
// re-linked to another item ends up in conflict there.
type HostLink struct {
	Status string `json:"status"`
	ItemID int    `json:"item_id"`
	Reason string `json:"reason,omitempty"`
}

// settled reports whether linking itemID needs no further attempt: it is
// linked, or Kandev keeps another link.
func (h *HostLink) settled(itemID int) bool {
	return h != nil && h.ItemID == itemID && (h.Status == hostLinkLinked || h.Status == hostLinkConflict)
}

// ensureHostLink links the task to its Windshift item in Kandev unless that
// is settled, records the outcome on the plugin's link and returns the link.
// It is best-effort: the plugin's own features never depend on it.
func (p *windshiftPlugin) ensureHostLink(ctx context.Context, workspaceID, taskID string) (TaskLink, bool) {
	defer p.taskLocks.lock(taskID)()
	store := p.store()
	link, found, err := store.Link(ctx, taskID)
	if err != nil || !found || link.HostLink.settled(link.ItemID) {
		return link, found && err == nil
	}
	// Kandev keeps a task's first link for good, so a stale link (another
	// Kandev workspace, or a Windshift instance or workspace no longer
	// configured) must never become it.
	settings, _, err := store.LoadSettings(ctx, workspaceID)
	if err != nil || !link.MatchesSettings(workspaceID, settings) {
		return link, true
	}
	outcome := p.linkInKandev(ctx, workspaceID, taskID, link)
	link.HostLink = &outcome
	if err := store.SaveLink(ctx, taskID, link); err != nil {
		log.Printf("windshift: saving the Kandev link of task %s: %v", taskID, err)
	}
	return link, true
}

func (p *windshiftPlugin) linkInKandev(ctx context.Context, workspaceID, taskID string, link TaskLink) HostLink {
	outcome := func(status, reason string) HostLink {
		return HostLink{Status: status, ItemID: link.ItemID, Reason: reason}
	}
	host := p.Host()
	links, ok := pluginsdk.HostSourceIssueLink(host)
	if !ok {
		return outcome(hostLinkUnavailable, hostLinkOlderKandevReason)
	}
	caps, op, err := capabilityOperation(ctx, host, workspaceID, sourceIssueLinkMethod)
	switch {
	case errors.Is(err, errNoCapabilityContext) || err == nil && op == nil:
		return outcome(hostLinkUnavailable, hostLinkOlderKandevReason)
	case err != nil:
		return outcome(hostLinkError, "Kandev could not report whether linking is allowed: "+err.Error())
	case !op.Supported:
		return outcome(hostLinkUnavailable, fmt.Sprintf("This Kandev server cannot link tasks to source issues (%s).", op.UnavailableReason))
	case !op.Authorized:
		return outcome(hostLinkNeedsPermission, hostLinkPermissionReason)
	}
	task, err := host.Tasks().Get(ctx, taskID)
	if err != nil {
		return outcome(hostLinkError, "reading the Kandev task failed: "+err.Error())
	}
	result, _, err := links.Link(ctx, pluginsdk.SourceIssueLinkCommand{
		RequestID:   "windshift-link-" + strconv.FormatInt(time.Now().UnixNano(), 36),
		WorkspaceID: workspaceID, TaskID: taskID,
		IdempotencyKey:              fmt.Sprintf("windshift-link-%s-%d", taskID, link.ItemID),
		ExpectedTaskResourceVersion: task.ResourceVersion,
		Provider:                    windshiftProviderID, SourceID: strconv.Itoa(link.ItemID), SourceURL: link.ItemURL,
		ApprovalRevision: caps.ApprovalRevision, ManifestDigest: caps.ManifestDigest,
	})
	switch {
	case status.Code(err) == codes.PermissionDenied:
		return outcome(hostLinkNeedsPermission, hostLinkPermissionReason)
	case status.Code(err) == codes.Unimplemented:
		return outcome(hostLinkUnavailable, hostLinkOlderKandevReason)
	case err != nil:
		return outcome(hostLinkError, "linking in Kandev failed: "+status.Convert(err).Message())
	case result == nil:
		return outcome(hostLinkError, "Kandev returned no link result")
	}
	switch result.Status {
	case pluginsdk.CommandApplied, pluginsdk.CommandAlreadyApplied:
		if _, read, err := capabilityOperation(ctx, host, workspaceID, sourceIssueReadMethod); err == nil && read != nil && !read.Authorized {
			return outcome(hostLinkLinked, hostLinkReadReason)
		}
		return outcome(hostLinkLinked, "")
	case pluginsdk.CommandConflict:
		return outcome(hostLinkConflict, hostLinkConflictReason)
	case pluginsdk.CommandDenied:
		return outcome(hostLinkNeedsPermission, hostLinkPermissionReason)
	case pluginsdk.CommandUnsupported:
		return outcome(hostLinkUnavailable, "This Kandev server does not accept Windshift as a source-issue provider ("+result.Reason+").")
	default:
		return outcome(hostLinkError, fmt.Sprintf("Kandev did not link the task (%s: %s).", result.Status, result.Reason))
	}
}

// errNoCapabilityContext means the Host predates capability discovery.
var errNoCapabilityContext = errors.New("the Kandev host has no capability discovery")

// capabilityHost is the part of pluginsdk.ExactHost needed to discover
// whether the Host serves and authorizes an exact method.
type capabilityHost interface {
	GetCapabilityContext(ctx context.Context, workspaceID string) (*pluginsdk.CapabilityContext, error)
}

// capabilityOperation reads the workspace's capability context and the
// entry for method, which is nil when the Host does not list it.
func capabilityOperation(ctx context.Context, host pluginsdk.Host, workspaceID, method string) (*pluginsdk.CapabilityContext, *pluginsdk.CapabilityOperation, error) {
	discovery, ok := host.(capabilityHost)
	if !ok {
		return nil, nil, errNoCapabilityContext
	}
	caps, err := discovery.GetCapabilityContext(ctx, workspaceID)
	if status.Code(err) == codes.Unimplemented {
		return nil, nil, errNoCapabilityContext
	}
	if err != nil {
		return nil, nil, err
	}
	for i := range caps.Operations {
		if caps.Operations[i].Method == method {
			return caps, &caps.Operations[i], nil
		}
	}
	return caps, nil, nil
}

// sourceIssuesStatus reports whether Kandev can link this workspace's tasks
// to Windshift items and use them as source issues, and why not.
type sourceIssuesStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

func sourceIssuesAvailability(ctx context.Context, host pluginsdk.Host, workspaceID string) sourceIssuesStatus {
	if _, ok := pluginsdk.HostSourceIssueLink(host); !ok {
		return sourceIssuesStatus{Reason: hostLinkOlderKandevReason}
	}
	_, write, err := capabilityOperation(ctx, host, workspaceID, sourceIssueLinkMethod)
	if err == nil && write == nil || errors.Is(err, errNoCapabilityContext) {
		return sourceIssuesStatus{Reason: hostLinkOlderKandevReason}
	}
	if err != nil {
		return sourceIssuesStatus{Reason: "Kandev could not report whether linking is allowed: " + err.Error()}
	}
	if !write.Supported {
		return sourceIssuesStatus{Reason: fmt.Sprintf("This Kandev server cannot link tasks to source issues (%s).", write.UnavailableReason)}
	}
	if !write.Authorized {
		return sourceIssuesStatus{Reason: hostLinkPermissionReason}
	}
	if _, read, err := capabilityOperation(ctx, host, workspaceID, sourceIssueReadMethod); err == nil && read != nil && !read.Authorized {
		return sourceIssuesStatus{Reason: hostLinkReadReason}
	}
	return sourceIssuesStatus{Available: true}
}
