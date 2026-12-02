package main

import (
	"context"
	"fmt"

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
		return turnsStatus{Reason: fmt.Sprintf("Kandev could not report whether turn timing is available: %v", err)}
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
