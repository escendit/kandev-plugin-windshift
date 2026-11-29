package main

import (
	"context"
	"log"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

// windshiftPlugin is the Kandev plugin backend. It reacts to task
// completion events and serves the authenticated actions its UI calls.
type windshiftPlugin struct {
	pluginsdk.UnimplementedPlugin
	newClient func(baseURL, token string) *WindshiftClient
	now       func() time.Time
}

var (
	_ pluginsdk.Plugin        = (*windshiftPlugin)(nil)
	_ pluginsdk.ActionHandler = (*windshiftPlugin)(nil)
)

func newWindshiftPlugin() *windshiftPlugin {
	return &windshiftPlugin{
		newClient: func(baseURL, token string) *WindshiftClient { return NewWindshiftClient(baseURL, token, nil) },
		now:       time.Now,
	}
}

func (p *windshiftPlugin) store() Store { return Store{Host: p.Host()} }

func (p *windshiftPlugin) completion() *CompletionService {
	return &CompletionService{Store: p.store(), NewClient: p.newClient, Now: p.now}
}

// OnEvent handles task.state_changed deliveries. A returned error asks
// Kandev to redeliver; the completion ledger makes redelivery safe.
func (p *windshiftPlugin) OnEvent(ctx context.Context, e *pluginsdk.Event) error {
	if p.Host() == nil {
		return nil
	}
	if err := p.completion().HandleEvent(ctx, e); err != nil {
		log.Printf("windshift: event %s (%s): %v", e.EventID, e.EventType, err)
		return err
	}
	return nil
}
