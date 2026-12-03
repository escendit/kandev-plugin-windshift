package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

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
	case errors.Is(err, ErrNotConfigured), errors.Is(err, ErrOwnerNotConnected):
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

// ApplySourceIssueProviderWriteback performs one comment, transition or
// worklog that Kandev reserved. Kandev reports Unavailable and unknown codes
// from a write as an uncertain outcome it never resends, so every failure
// before the Windshift request uses a definite code instead.
func (p *windshiftPlugin) ApplySourceIssueProviderWriteback(ctx context.Context, req *pluginsdk.SourceIssueProviderWritebackRequest) (*pluginsdk.SourceIssueProviderWritebackResponse, error) {
	if err := validateWriteback(req); err != nil {
		return nil, err
	}
	taskID := req.GetContext().GetTaskId()
	if taskID != "" {
		// Serializes with the plugin's own close and book on this task.
		defer p.taskLocks.lock(taskID)()
	}
	tc, err := p.providerTask(ctx, req.GetContext(), req.GetSourceId())
	if err != nil {
		return nil, beforeSend(err)
	}
	store := p.store()
	if receipt, found, err := store.ProviderReceipt(ctx, taskID, req.GetOperationId()); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "reading earlier receipts failed; read the issue again")
	} else if found {
		return &pluginsdk.SourceIssueProviderWritebackResponse{ReceiptId: receipt}, nil
	}
	issue, err := observeIssue(ctx, tc)
	if err != nil {
		return nil, beforeSend(providerReadErr(err))
	}
	if issue.revision != req.GetExpectedRevision() {
		return nil, status.Error(codes.FailedPrecondition, "the Windshift item changed; read it again")
	}
	receipt, err := p.sendWriteback(ctx, issue, req)
	if err != nil {
		return nil, err
	}
	if err := store.SaveProviderReceipt(ctx, taskID, req.GetOperationId(), receipt); err != nil {
		// The write happened; Kandev records the receipt durably itself.
		log.Printf("windshift: saving the receipt of %s on task %s failed: %v", req.GetOperation(), taskID, err)
	}
	return &pluginsdk.SourceIssueProviderWritebackResponse{ReceiptId: receipt}, nil
}

// validateWriteback checks the request alone, before anything is read.
func validateWriteback(req *pluginsdk.SourceIssueProviderWritebackRequest) error {
	if req.GetOperationId() == "" {
		return status.Error(codes.InvalidArgument, "the request has no operation id")
	}
	if req.GetExpectedRevision() == "" {
		return status.Error(codes.FailedPrecondition, "the request has no expected revision")
	}
	switch req.GetOperation() {
	case sourceOpComment:
		if strings.TrimSpace(req.GetBody()) == "" {
			return status.Error(codes.InvalidArgument, "the comment is empty")
		}
	case sourceOpTransition:
		if id, err := strconv.Atoi(req.GetTargetId()); err != nil || id <= 0 {
			return status.Error(codes.InvalidArgument, "the target is not a Windshift status id")
		}
	case sourceOpWorklog:
		if req.GetDurationSeconds() <= 0 {
			return status.Error(codes.InvalidArgument, "the worklog has no duration")
		}
		if _, err := time.Parse(time.RFC3339Nano, req.GetStartedAt()); err != nil {
			return status.Error(codes.InvalidArgument, "the worklog start is not an RFC 3339 time")
		}
	default:
		return status.Error(codes.Unimplemented, "Windshift does not support this operation")
	}
	return nil
}

// beforeSend keeps a failure that happened before any Windshift write from
// being reported as uncertain: the caller only needs to read again.
func beforeSend(err error) error {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.Unknown, codes.Internal, codes.Canceled, codes.Aborted:
		return status.Error(codes.FailedPrecondition, status.Convert(err).Message())
	default:
		return err
	}
}

// sendWriteback performs the write and returns its receipt.
func (p *windshiftPlugin) sendWriteback(ctx context.Context, issue *providerIssue, req *pluginsdk.SourceIssueProviderWritebackRequest) (string, error) {
	tc := issue.tc
	itemID := tc.link.ItemID
	switch req.GetOperation() {
	case sourceOpComment:
		id, err := tc.client.Comment(ctx, itemID, strings.TrimSpace(req.GetBody()))
		if err != nil {
			return "", providerWriteErr(err)
		}
		if id > 0 {
			return fmt.Sprintf("comment:%d", id), nil
		}
		return "comment:" + shortOperationID(req.GetOperationId()), nil
	case sourceOpTransition:
		statusID, _ := strconv.Atoi(req.GetTargetId())
		if !slices.ContainsFunc(issue.transitions, func(o Transition) bool { return o.StatusID == statusID }) {
			return "", status.Error(codes.InvalidArgument, "that status is not reachable from Kandev")
		}
		if err := tc.client.Transition(ctx, itemID, statusID); err != nil {
			return "", providerWriteErr(err)
		}
		return fmt.Sprintf("transition:%d:%d:%s", itemID, statusID, shortOperationID(req.GetOperationId())), nil
	default:
		return p.sendWorklog(ctx, issue, req)
	}
}

// maxWorklogReceipt keeps the receipt id well inside Kandev's bound.
const maxWorklogReceipt = 200

// sendWorklog books the work as one Windshift worklog per local calendar
// day, in exact minutes (at least one).
func (p *windshiftPlugin) sendWorklog(ctx context.Context, issue *providerIssue, req *pluginsdk.SourceIssueProviderWritebackRequest) (string, error) {
	tc := issue.tc
	if issue.projectID == 0 {
		return "", status.Error(codes.Unimplemented, "the Windshift item has no time project")
	}
	loc, err := time.LoadLocation(tc.settings.Timezone)
	if err != nil {
		return "", status.Error(codes.FailedPrecondition, "the workspace timezone is invalid")
	}
	start, _ := time.Parse(time.RFC3339Nano, req.GetStartedAt())
	duration := time.Duration(max(req.GetDurationSeconds(), 60)) * time.Second
	entries := PlanWorklogs([]Interval{{Start: start, End: start.Add(duration)}}, loc, Rounding{})
	description := strings.TrimSpace(req.GetComment())
	if description == "" {
		description = p.completion().taskTitle(ctx, tc)
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		id, err := tc.client.CreateWorklog(ctx, worklogRequest(entry, issue.projectID, tc.link.ItemID, tc.settings.Timezone, description))
		if err != nil {
			if len(ids) > 0 {
				log.Printf("windshift: worklog on %s failed after creating %s: %v", tc.link.ItemKey, strings.Join(ids, ","), err)
				return "", status.Error(codes.Unknown, "only part of the worklog was booked: "+err.Error())
			}
			return "", providerWriteErr(err)
		}
		ids = append(ids, strconv.Itoa(id))
	}
	receipt := "worklog:" + strings.Join(ids, ",")
	if len(receipt) > maxWorklogReceipt {
		receipt = fmt.Sprintf("worklog:%s+%d", ids[0], len(ids)-1)
	}
	return receipt, nil
}

// providerWriteErr maps a failed Windshift write: definite rejections keep
// their meaning, everything else may have taken effect.
func providerWriteErr(err error) error {
	var api *APIError
	if errors.As(err, &api) {
		return status.Error(apiErrorCode(api, codes.Unknown), api.Error())
	}
	return status.Error(codes.Unknown, err.Error())
}

func shortOperationID(id string) string {
	if len(id) > 32 {
		return id[:32]
	}
	return id
}
