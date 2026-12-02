package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeHost implements the Host methods the plugin uses. Unused methods come
// from the embedded nil interface and panic if called.
type fakeHost struct {
	pluginsdk.Host
	mu       sync.Mutex // the plugin may serve concurrent actions
	t        *testing.T
	state    map[string]map[string]any
	secrets  map[string]string
	tasks    map[string]*pluginsdk.Task
	sessions []pluginsdk.Session
	created  []pluginsdk.CreateTaskInput

	turnSupport turnSupport
}

func newFakeHost(t *testing.T) *fakeHost {
	return &fakeHost{t: t, state: map[string]map[string]any{}, secrets: map[string]string{}, tasks: map[string]*pluginsdk.Task{}}
}

func stateKey(scope, scopeID, key string) string { return scope + "/" + scopeID + "/" + key }

// roundTrip mimics the protobuf Struct wire encoding: numbers become float64.
func roundTrip(t *testing.T, value map[string]any) map[string]any {
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func (h *fakeHost) GetState(_ context.Context, scope, scopeID, key string) (map[string]any, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.state[stateKey(scope, scopeID, key)]
	return v, ok, nil
}

func (h *fakeHost) SetState(_ context.Context, scope, scopeID, key string, value map[string]any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state[stateKey(scope, scopeID, key)] = roundTrip(h.t, value)
	return nil
}

func (h *fakeHost) DeleteState(_ context.Context, scope, scopeID, key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.state, stateKey(scope, scopeID, key))
	return nil
}

func (h *fakeHost) GetSecret(_ context.Context, key string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.secrets[key]
	return v, ok, nil
}

func (h *fakeHost) SetSecret(_ context.Context, key, value string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.secrets[key] = value
	return nil
}

func (h *fakeHost) DeleteSecret(_ context.Context, key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.secrets, key)
	return nil
}

func (h *fakeHost) Tasks() pluginsdk.TaskReader       { return fakeTasks{h} }
func (h *fakeHost) Sessions() pluginsdk.SessionReader { return fakeSessions{h} }

type fakeTasks struct{ h *fakeHost }

func (f fakeTasks) List(context.Context, pluginsdk.TaskFilter, pluginsdk.Page) ([]pluginsdk.Task, *pluginsdk.PageInfo, error) {
	return nil, nil, errors.New("not used")
}

func (f fakeTasks) Get(_ context.Context, id string) (*pluginsdk.Task, error) {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	task, ok := f.h.tasks[id]
	if !ok {
		return nil, errors.New("task not found")
	}
	return task, nil
}

func (f fakeTasks) Create(_ context.Context, in pluginsdk.CreateTaskInput) (*pluginsdk.Task, error) {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	f.h.created = append(f.h.created, in)
	task := &pluginsdk.Task{ID: "created-" + in.Title, WorkspaceID: in.WorkspaceID, Title: in.Title, Metadata: in.Metadata}
	f.h.tasks[task.ID] = task
	return task, nil
}

func (f fakeTasks) Update(context.Context, pluginsdk.UpdateTaskInput) (*pluginsdk.Task, error) {
	return nil, errors.New("not used")
}

type fakeSessions struct{ h *fakeHost }

func (f fakeSessions) List(_ context.Context, filter pluginsdk.SessionFilter, page pluginsdk.Page) ([]pluginsdk.Session, *pluginsdk.PageInfo, error) {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	var out []pluginsdk.Session
	for _, s := range f.h.sessions {
		for _, id := range filter.TaskIDs {
			if s.TaskID == id {
				out = append(out, s)
			}
		}
	}
	return out, &pluginsdk.PageInfo{}, nil
}

func (f fakeTasks) Move(context.Context, pluginsdk.MoveTaskInput) (*pluginsdk.MoveTaskOutcome, error) {
	return nil, errors.New("not used")
}

func (f fakeSessions) CodeStats(context.Context, pluginsdk.SessionFilter, pluginsdk.Page) ([]pluginsdk.SessionCodeStats, *pluginsdk.PageInfo, error) {
	return nil, nil, errors.New("not used")
}

// fakeTurn is an agent turn of one task.
type fakeTurn struct {
	TaskID string
	pluginsdk.SessionTurnObservation
}

// turnSupport configures the fake host's session turn timing. The zero value
// is a Kandev host without turn timing.
type turnSupport struct {
	enabled    bool // the host exposes the reader and capability discovery
	supported  bool // discovery reports the operation as supported
	authorized bool // the workspace granted host.v2.read:session_turns
	reason     string
	capErr     error // GetCapabilityContext fails
	listErr    error // every ListSessionTurns call fails
	taskErr    error // task-selector queries fail (session queries succeed)
	pageSize   int   // items per page; zero returns everything at once
	turns      []fakeTurn
	queries    []pluginsdk.SessionTurnQuery
}

func (h *fakeHost) SessionTurns() pluginsdk.SessionTurnReader {
	if !h.turnSupport.enabled {
		return nil
	}
	return fakeTurnReader{h}
}

func (h *fakeHost) GetCapabilityContext(_ context.Context, workspaceID string) (*pluginsdk.CapabilityContext, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ts := h.turnSupport
	if !ts.enabled {
		return nil, status.Error(codes.Unimplemented, "unknown method GetCapabilityContext")
	}
	if ts.capErr != nil {
		return nil, ts.capErr
	}
	return &pluginsdk.CapabilityContext{WorkspaceID: workspaceID, Operations: []pluginsdk.CapabilityOperation{
		{Method: "ListTasksExact", Supported: true, Authorized: true},
		{Method: sessionTurnsMethod, CapabilityID: sessionTurnsGrant, Supported: ts.supported, Authorized: ts.authorized, UnavailableReason: ts.reason},
	}}, nil
}

type fakeTurnReader struct{ h *fakeHost }

func (f fakeTurnReader) ListSessionTurns(_ context.Context, q pluginsdk.SessionTurnQuery) (pluginsdk.SessionTurnPage, error) {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	ts := &f.h.turnSupport
	ts.queries = append(ts.queries, q)
	if ts.listErr != nil {
		return pluginsdk.SessionTurnPage{}, ts.listErr
	}
	if q.TaskID != "" && ts.taskErr != nil {
		return pluginsdk.SessionTurnPage{}, ts.taskErr
	}
	if (q.TaskID == "") == (q.SessionID == "") {
		return pluginsdk.SessionTurnPage{}, status.Error(codes.InvalidArgument, "exactly one selector")
	}
	var all []pluginsdk.SessionTurnObservation
	for _, t := range ts.turns {
		if q.TaskID != "" && t.TaskID == q.TaskID || q.SessionID != "" && t.SessionID == q.SessionID {
			all = append(all, t.SessionTurnObservation)
		}
	}
	start := 0
	if q.Page.Cursor != "" {
		if q.Page.SnapshotVersion != "snap-1" {
			return pluginsdk.SessionTurnPage{}, status.Error(codes.FailedPrecondition, "snapshot mismatch")
		}
		n, err := strconv.Atoi(q.Page.Cursor)
		if err != nil {
			return pluginsdk.SessionTurnPage{}, status.Error(codes.InvalidArgument, "bad cursor")
		}
		start = n
	}
	end := len(all)
	if ts.pageSize > 0 && start+ts.pageSize < end {
		end = start + ts.pageSize
	}
	info := pluginsdk.ExactReadPageInfo{SnapshotVersion: "snap-1"}
	if end < len(all) {
		info.HasMore = true
		info.NextCursor = strconv.Itoa(end)
	}
	return pluginsdk.SessionTurnPage{Items: all[start:end], PageInfo: info}, nil
}

func turn(id, taskID, sessionID, start, end string) fakeTurn {
	t := fakeTurn{TaskID: taskID, SessionTurnObservation: pluginsdk.SessionTurnObservation{TurnID: id, SessionID: sessionID, StartedAt: start}}
	if end != "" {
		t.CompletedAt = &end
	}
	return t
}
