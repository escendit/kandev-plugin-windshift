package main

import (
	"context"
	"fmt"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// sessionTurnsMethod is the Host method behind pluginsdk.HostSessionTurns,
	// as reported by capability discovery.
	sessionTurnsMethod = "ListSessionTurnsExact"
	// sessionTurnsGrant is the workspace grant that authorizes turn reads.
	sessionTurnsGrant = "host.v2.read:session_turns"
)

const olderKandevReason = "Agent turns need Kandev 0.106.0 or later."

// turnsStatus reports whether the Agent turns time source can be used in a
// workspace, and why not.
type turnsStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// err is set when discovery failed, so availability is unknown rather
	// than ruled out. Booking retries it like a turn read outage.
	err error
}

// capabilityHost is the part of pluginsdk.ExactHost needed to discover
// whether the Host serves and authorizes turn timing.
type capabilityHost interface {
	GetCapabilityContext(ctx context.Context, workspaceID string) (*pluginsdk.CapabilityContext, error)
}

// turnsAvailability checks that the Host has the turn timing reader, that it
// can serve it, and that the workspace granted it to this plugin.
func turnsAvailability(ctx context.Context, host pluginsdk.Host, workspaceID string) turnsStatus {
	if _, ok := pluginsdk.HostSessionTurns(host); !ok {
		return turnsStatus{Reason: olderKandevReason}
	}
	discovery, ok := host.(capabilityHost)
	if !ok {
		return turnsStatus{Reason: olderKandevReason}
	}
	capabilities, err := discovery.GetCapabilityContext(ctx, workspaceID)
	if status.Code(err) == codes.Unimplemented {
		return turnsStatus{Reason: olderKandevReason}
	}
	if err != nil {
		return turnsStatus{Reason: fmt.Sprintf("Kandev could not report whether turn timing is available: %v", err), err: err}
	}
	for _, op := range capabilities.Operations {
		if op.Method != sessionTurnsMethod {
			continue
		}
		switch {
		case !op.Supported:
			return turnsStatus{Reason: fmt.Sprintf("This Kandev server cannot provide turn timing (%s).", op.UnavailableReason)}
		case !op.Authorized:
			return turnsStatus{Reason: fmt.Sprintf("Allow the Windshift plugin to read session turn timing (%s) in this workspace's plugin permissions.", sessionTurnsGrant)}
		default:
			return turnsStatus{Available: true}
		}
	}
	return turnsStatus{Reason: olderKandevReason}
}

// turnPageLimit is the largest page the Host serves.
const turnPageLimit = 200

// unbookedTurnIntervals returns the task's agent turns that are not booked
// yet. Turns of sessions already booked through the Sessions source are
// skipped. A turn still running ends at openEnd, or is skipped when openEnd
// is zero. When the task has too many turns for one Host snapshot, turns are
// read one session at a time.
func (s *CompletionService) unbookedTurnIntervals(ctx context.Context, tc *taskContext, openEnd time.Time) ([]Interval, []bookedTurn, error) {
	reader, ok := pluginsdk.HostSessionTurns(s.Store.Host)
	if !ok {
		return nil, nil, status.Error(codes.Unimplemented, olderKandevReason)
	}
	query := pluginsdk.SessionTurnQuery{RequestID: "windshift-book-" + tc.taskID, WorkspaceID: tc.workspaceID, TaskID: tc.taskID}
	observed, err := listTurns(ctx, reader, query)
	if status.Code(err) == codes.ResourceExhausted {
		observed, err = s.listTurnsPerSession(ctx, reader, tc)
	}
	if err != nil {
		return nil, nil, err
	}
	var intervals []Interval
	var turns []bookedTurn
	for _, t := range observed {
		if tc.ledger.TurnBooked(t.TurnID) || tc.ledger.SessionBooked(t.SessionID) {
			continue
		}
		if iv, ok := turnInterval(t, openEnd); ok {
			intervals = append(intervals, iv)
			turns = append(turns, bookedTurn{TurnID: t.TurnID, SessionID: t.SessionID})
		}
	}
	return intervals, turns, nil
}

func (s *CompletionService) listTurnsPerSession(ctx context.Context, reader pluginsdk.SessionTurnReader, tc *taskContext) ([]pluginsdk.SessionTurnObservation, error) {
	sessions, err := s.taskSessions(ctx, tc.taskID)
	if err != nil {
		return nil, err
	}
	var all []pluginsdk.SessionTurnObservation
	for _, sess := range sessions {
		if tc.ledger.SessionBooked(sess.ID) {
			continue
		}
		query := pluginsdk.SessionTurnQuery{RequestID: "windshift-book-" + tc.taskID + "-" + sess.ID, WorkspaceID: tc.workspaceID, SessionID: sess.ID}
		turns, err := listTurns(ctx, reader, query)
		if err != nil {
			return nil, err
		}
		all = append(all, turns...)
	}
	return all, nil
}

// listTurns reads every page of one snapshot.
func listTurns(ctx context.Context, reader pluginsdk.SessionTurnReader, query pluginsdk.SessionTurnQuery) ([]pluginsdk.SessionTurnObservation, error) {
	query.Page = pluginsdk.ExactReadPage{Limit: turnPageLimit}
	var all []pluginsdk.SessionTurnObservation
	for {
		page, err := reader.ListSessionTurns(ctx, query)
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if !page.PageInfo.HasMore || page.PageInfo.NextCursor == "" {
			return all, nil
		}
		query.Page.Cursor = page.PageInfo.NextCursor
		query.Page.SnapshotVersion = page.PageInfo.SnapshotVersion
	}
}

// turnInterval is a turn's running time. A turn still running uses openEnd,
// or is skipped when openEnd is zero.
func turnInterval(t pluginsdk.SessionTurnObservation, openEnd time.Time) (Interval, bool) {
	return spanInterval(t.StartedAt, t.CompletedAt, openEnd)
}

// turnsUnavailable reports whether a turn read failed because this host or
// workspace cannot serve turn timing, rather than a transient failure.
func turnsUnavailable(err error) bool {
	switch status.Code(err) {
	case codes.Unimplemented, codes.PermissionDenied:
		return true
	}
	return false
}

// turnOutageRetries matches Kandev's event redelivery (3 retries after the
// first delivery), so auto-booking falls back to sessions only on the last
// delivery of a completion event.
const turnOutageRetries = 3

// turnsOutage reports whether a turn read failed because turn timing is
// temporarily down. Such reads are retried before booking falls back.
func turnsOutage(err error) bool { return status.Code(err) == codes.Unavailable }
