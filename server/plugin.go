package main

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

// windshiftPlugin is the Kandev plugin backend. It reacts to task
// completion events and serves the authenticated actions its UI calls.
type windshiftPlugin struct {
	pluginsdk.UnimplementedPlugin
	newClient func(baseURL, token string) *WindshiftClient
	now       func() time.Time
	taskLocks taskLocks
	facets    facetCache
	// oauthMu guards each workspace's list of started sign-ins.
	oauthMu sync.Mutex
	// oauthLocks serializes OAuth refreshes per user and workspace.
	oauthLocks taskLocks
}

// taskLocks serializes work on one task. Closing and booking read the task
// ledger, call Windshift, then save the ledger; without the lock, two
// simultaneous requests (or a request and a completion event) would both
// see the same unbooked sessions and book them twice.
type taskLocks struct {
	mu    sync.Mutex
	locks map[string]*taskLock
}

type taskLock struct {
	sync.Mutex
	users int
}

// lock blocks until the task is free and returns its unlock function.
func (l *taskLocks) lock(taskID string) func() {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[string]*taskLock{}
	}
	tl := l.locks[taskID]
	if tl == nil {
		tl = &taskLock{}
		l.locks[taskID] = tl
	}
	tl.users++
	l.mu.Unlock()

	tl.Lock()
	return func() {
		tl.Unlock()
		l.mu.Lock()
		if tl.users--; tl.users == 0 {
			delete(l.locks, taskID)
		}
		l.mu.Unlock()
	}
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
	return &CompletionService{Store: p.store(), NewClient: p.newClient, Now: p.now, LockTask: p.taskLocks.lock, Credential: p.taskCredential}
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
	p.linkCompletedTask(ctx, e)
	return nil
}

// linkCompletedTask links a completed task to its item in Kandev if that has
// not happened yet. It never fails the event.
func (p *windshiftPlugin) linkCompletedTask(ctx context.Context, e *pluginsdk.Event) {
	if e.EventType != eventTaskStateChanged || payloadString(e.Payload, "new_state") != taskStateCompleted {
		return
	}
	taskID, workspaceID := payloadString(e.Payload, "task_id"), payloadString(e.Payload, "workspace_id")
	if workspaceID == "" {
		workspaceID = e.WorkspaceID
	}
	if taskID == "" || workspaceID == "" {
		return
	}
	if enabled, err := p.store().Enabled(ctx, workspaceID); err != nil || !enabled {
		return
	}
	p.ensureHostLink(ctx, workspaceID, taskID)
}
