package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/kdlbs/kandev/pluginsdk"
	"github.com/stretchr/testify/require"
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
