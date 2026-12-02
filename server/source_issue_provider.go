package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/kdlbs/kandev/pluginsdk"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// windshiftProviderID is the source-issue provider this plugin owns; it
// matches manifest.yaml's source_issue_providers.
const windshiftProviderID = "windshift"

// Source-issue operations, as Kandev names them.
const (
	sourceOpComment    = "comment"
	sourceOpTransition = "transition"
	sourceOpWorklog    = "worklog"
)

var _ pluginsdk.SourceIssueProviderPlugin = (*windshiftPlugin)(nil)

// providerIssue is one observation of a task's linked item, as Kandev's
// source-issue contract sees it.
type providerIssue struct {
	tc          *taskContext
	item        *Item
	current     string
	transitions []Transition // usable targets: not the current status, no required fields
	projectID   int          // time project for worklogs; zero means none
	revision    string
}

// GetSourceIssueProviderCapabilities describes the task's linked item to
// Kandev. The workspace and task come only from the Host-supplied context.
func (p *windshiftPlugin) GetSourceIssueProviderCapabilities(ctx context.Context, req *pluginsdk.SourceIssueProviderCapabilitiesRequest) (*pluginsdk.SourceIssueProviderCapabilitiesResponse, error) {
	tc, err := p.providerTask(ctx, req.GetContext(), req.GetSourceId())
	if err != nil {
		return nil, err
	}
	issue, err := observeIssue(ctx, tc)
	if err != nil {
		return nil, providerReadErr(err)
	}
	return issue.response(req.GetSourceId()), nil
}

// providerTask checks that the workspace uses Windshift and that the task is
// still linked to sourceID, then loads what acting on it needs.
func (p *windshiftPlugin) providerTask(ctx context.Context, pctx *pluginsdk.SourceIssueProviderContext, sourceID string) (*taskContext, error) {
	workspaceID, taskID := pctx.GetWorkspaceId(), pctx.GetTaskId()
	if workspaceID == "" || taskID == "" {
		return nil, status.Error(codes.InvalidArgument, "the request has no workspace or task")
	}
	if id := pctx.GetProviderId(); id != "" && id != windshiftProviderID {
		return nil, status.Error(codes.InvalidArgument, "unknown source-issue provider")
	}
	itemID, err := strconv.Atoi(sourceID)
	if err != nil || itemID <= 0 {
		return nil, status.Error(codes.InvalidArgument, "the source id is not a Windshift item id")
	}
	enabled, err := p.store().Enabled(ctx, workspaceID)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "reading the workspace settings failed")
	}
	if !enabled {
		return nil, status.Error(codes.PermissionDenied, ErrNotEnabled.Error())
	}
	tc, err := p.completion().load(ctx, workspaceID, taskID)
	switch {
	case errors.Is(err, ErrNotConfigured):
		return nil, status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, ErrNotLinked):
		return nil, status.Error(codes.FailedPrecondition, "the task is no longer linked to this Windshift item")
	case err != nil:
		return nil, status.Error(codes.Unavailable, "reading the task link failed")
	}
	if tc.link.ItemID != itemID {
		return nil, status.Error(codes.FailedPrecondition, "the task is linked to another Windshift item now")
	}
	return tc, nil
}

// observeIssue reads the item and its transitions and computes the revision
// Kandev passes back before a write.
func observeIssue(ctx context.Context, tc *taskContext) (*providerIssue, error) {
	item, err := tc.client.GetItem(ctx, tc.link.ItemID)
	if err != nil {
		return nil, err
	}
	if item.WorkspaceID != tc.link.WindshiftWorkspaceID {
		return nil, &APIError{Status: http.StatusNotFound, Message: "the item is no longer in the configured Windshift workspace"}
	}
	transitions, err := tc.client.AvailableTransitions(ctx, tc.link.ItemID)
	if err != nil {
		return nil, err
	}
	issue := &providerIssue{tc: tc, item: item, current: transitions.Current, projectID: resolveTimeProject(tc.link, item, tc.settings)}
	for _, o := range transitions.Options {
		if o.Name != transitions.Current && !o.RequiresFields {
			issue.transitions = append(issue.transitions, o)
		}
	}
	issue.revision = issue.computeRevision()
	return issue, nil
}

// computeRevision fingerprints everything a write depends on. Windshift's
// updated_at moves with every change to the item; the status, transitions
// and time project are included for instances that do not report it.
func (i *providerIssue) computeRevision() string {
	ids := make([]int, 0, len(i.transitions))
	for _, o := range i.transitions {
		ids = append(ids, o.StatusID)
	}
	sort.Ints(ids)
	fingerprint := fmt.Sprintf("%d\n%s\n%s\n%s\n%d\n%v", i.item.ID, i.item.UpdatedAt, i.item.StatusName, i.current, i.projectID, ids)
	sum := sha256.Sum256([]byte(fingerprint))
	return hex.EncodeToString(sum[:16])
}

func (i *providerIssue) operations() []string {
	ops := []string{sourceOpComment, sourceOpTransition}
	if i.projectID > 0 {
		ops = append(ops, sourceOpWorklog)
	}
	return ops
}

func (i *providerIssue) response(sourceID string) *pluginsdk.SourceIssueProviderCapabilitiesResponse {
	statusName := i.item.StatusName
	if statusName == "" {
		statusName = i.current
	}
	title := i.item.Title
	if title == "" {
		title = i.tc.link.ItemTitle
	}
	resp := &pluginsdk.SourceIssueProviderCapabilitiesResponse{
		SourceId: sourceID, Identifier: i.item.Key, Title: title, StatusName: statusName,
		Url:        itemWebURL(i.tc.settings.BaseURL, i.item.WorkspaceID, i.item.ID),
		Operations: i.operations(), Revision: i.revision,
	}
	for _, o := range i.transitions {
		resp.Transitions = append(resp.Transitions, &pluginsdk.SourceIssueProviderTransition{TargetId: strconv.Itoa(o.StatusID), TargetName: o.Name})
	}
	return resp
}

// providerReadErr turns a Windshift failure into the gRPC code Kandev maps
// to a source-issue outcome.
func providerReadErr(err error) error {
	var api *APIError
	if errors.As(err, &api) {
		return status.Error(apiErrorCode(api, codes.Unavailable), api.Error())
	}
	return status.Error(codes.Unavailable, strings.TrimSpace("reading Windshift failed: "+err.Error()))
}

// apiErrorCode maps definite Windshift answers; anything else gets fallback.
func apiErrorCode(api *APIError, fallback codes.Code) codes.Code {
	switch {
	case api.IsAuth():
		return codes.PermissionDenied
	case api.Status == http.StatusNotFound:
		return codes.NotFound
	case api.Status == http.StatusTooManyRequests:
		return codes.ResourceExhausted
	case api.Status == http.StatusConflict:
		return codes.FailedPrecondition
	case api.Status == http.StatusBadRequest, api.Status == http.StatusUnprocessableEntity:
		return codes.InvalidArgument
	default:
		return fallback
	}
}

func (p *windshiftPlugin) ApplySourceIssueProviderWriteback(ctx context.Context, req *pluginsdk.SourceIssueProviderWritebackRequest) (*pluginsdk.SourceIssueProviderWritebackResponse, error) {
	return nil, status.Error(codes.Unimplemented, "todo")
}
