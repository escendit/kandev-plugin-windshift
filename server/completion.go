package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
)

const (
	eventTaskStateChanged = "task.state_changed"
	taskStateCompleted    = "COMPLETED"
	sessionPageLimit      = 100
)

var doneStatusKeys = []string{"done", "closed", "resolved", "completed", "complete"}

// CompletionService closes linked Windshift items and books agent time.
type CompletionService struct {
	Store     Store
	NewClient func(baseURL, token string) *WindshiftClient
	Now       func() time.Time
	// LockTask, when set, serializes work on one task; see taskLocks.
	LockTask func(taskID string) (unlock func())
}

// lockTask holds the task's lock if one is configured.
func (s *CompletionService) lockTask(taskID string) func() {
	if s.LockTask == nil {
		return func() {}
	}
	return s.LockTask(taskID)
}

// taskContext is everything needed to act on one linked task.
type taskContext struct {
	workspaceID string
	taskID      string
	settings    WorkspaceSettings
	client      *WindshiftClient
	link        TaskLink
	ledger      Ledger
}

// ErrNotLinked means the task has no usable Windshift link in its workspace.
var ErrNotLinked = errors.New("this task is not linked to a Windshift item")

// ErrNotConfigured means the workspace has no Windshift connection.
var ErrNotConfigured = errors.New("Windshift is not configured for this workspace")

func (s *CompletionService) load(ctx context.Context, workspaceID, taskID string) (*taskContext, error) {
	link, found, err := s.Store.Link(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !found || link.WorkspaceID != workspaceID {
		return nil, ErrNotLinked
	}
	settings, found, err := s.Store.LoadSettings(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	token, err := s.Store.Token(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if !found || token == "" {
		return nil, ErrNotConfigured
	}
	if !link.MatchesSettings(workspaceID, settings) {
		return nil, ErrNotLinked
	}
	ledger, err := s.Store.Ledger(ctx, taskID)
	if err != nil {
		return nil, err
	}
	return &taskContext{
		workspaceID: workspaceID, taskID: taskID, settings: settings,
		client: s.NewClient(settings.BaseURL, token), link: link, ledger: ledger,
	}, nil
}

// HandleEvent reacts to a task reaching COMPLETED. Returning an error asks
// Kandev to redeliver the same event; completed steps are skipped then.
func (s *CompletionService) HandleEvent(ctx context.Context, e *pluginsdk.Event) error {
	if e.EventType != eventTaskStateChanged || payloadString(e.Payload, "new_state") != taskStateCompleted {
		return nil
	}
	taskID := payloadString(e.Payload, "task_id")
	workspaceID := payloadString(e.Payload, "workspace_id")
	if workspaceID == "" {
		workspaceID = e.WorkspaceID
	}
	if taskID == "" || workspaceID == "" {
		return nil
	}
	// A workspace with Windshift turned off gets no automation. Nothing is
	// recorded, so the event is simply dropped rather than retried.
	if enabled, err := s.Store.Enabled(ctx, workspaceID); err != nil || !enabled {
		return err
	}
	defer s.lockTask(taskID)()
	tc, err := s.load(ctx, workspaceID, taskID)
	if errors.Is(err, ErrNotLinked) || errors.Is(err, ErrNotConfigured) {
		return nil
	}
	if err != nil {
		return err
	}
	if tc.ledger.Processed(e.EventID) || !tc.settings.AutoClose && !tc.settings.AutoBookTime {
		return nil
	}
	if err := s.completeTask(ctx, tc, e); err != nil {
		return err
	}
	tc.ledger.MarkProcessed(e.EventID)
	return s.Store.SaveLedger(ctx, taskID, tc.ledger)
}

func (s *CompletionService) completeTask(ctx context.Context, tc *taskContext, e *pluginsdk.Event) error {
	if tc.settings.AutoClose {
		comment := ""
		if tc.settings.CommentOnClose {
			comment = s.completionComment(ctx, tc.taskID)
		}
		if err := s.closeItem(ctx, tc, tc.settings.CloseStatusID, comment, eventCloseKeys(e.EventID)); err != nil {
			return err
		}
	}
	if tc.settings.AutoBookTime {
		end := s.Now()
		if parsed, err := time.Parse(time.RFC3339Nano, e.OccurredAt); err == nil {
			end = parsed
		}
		if _, err := s.bookTime(ctx, tc, end, e.EventID); err != nil {
			return err
		}
	}
	return nil
}

func (s *CompletionService) completionComment(ctx context.Context, taskID string) string {
	title := taskID
	if task, err := s.Store.Host.Tasks().Get(ctx, taskID); err == nil && task.Title != "" {
		title = task.Title
	}
	return fmt.Sprintf("Completed in Kandev: %q.", title)
}

// step runs fn once per key: keys already in the ledger are skipped, and a
// completed step is saved before the next one starts.
func (s *CompletionService) step(ctx context.Context, tc *taskContext, key string, fn func() error) error {
	if slices.Contains(tc.ledger.CompletedSteps, key) {
		return nil
	}
	if err := fn(); err != nil {
		return err
	}
	tc.ledger.MarkStep(key)
	return s.Store.SaveLedger(ctx, tc.taskID, tc.ledger)
}

// closeKeys names the ledger steps of one close. An empty Transition key
// runs the transition every time without recording it.
type closeKeys struct {
	Comment    string
	Transition string
}

// manualCommentPrefix starts the comment keys of manual closes. They are all
// cleared once any close succeeds, so only a retry after a failed transition
// skips a comment, and a later close with the same text posts it again.
const manualCommentPrefix = "manual-close:comment:"

// eventCloseKeys are the steps of an auto-close; redelivery of the same
// event skips both.
func eventCloseKeys(eventID string) closeKeys {
	return closeKeys{Comment: eventID + ":comment", Transition: eventID + ":transition"}
}

// manualCloseKeys are the steps of a close from the task panel. The comment
// key depends on the item and the text, so retrying the same close after a
// failed transition does not post the comment again.
func manualCloseKeys(itemID int, comment string) closeKeys {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\n%s", itemID, strings.TrimSpace(comment))))
	return closeKeys{Comment: manualCommentPrefix + hex.EncodeToString(sum[:8])}
}

// closeItem posts an optional comment, then moves the item to statusID, or
// to the first Done-type status when statusID is zero.
func (s *CompletionService) closeItem(ctx context.Context, tc *taskContext, statusID int, comment string, keys closeKeys) error {
	comment = strings.TrimSpace(comment)
	if comment != "" {
		err := s.step(ctx, tc, keys.Comment, func() error {
			return tc.client.Comment(ctx, tc.link.ItemID, comment)
		})
		if err != nil {
			return fmt.Errorf("posting the Windshift comment: %w", err)
		}
	}
	transition := func() error {
		transitions, err := tc.client.AvailableTransitions(ctx, tc.link.ItemID)
		if err != nil {
			return err
		}
		target, ok := chooseCloseStatus(transitions, statusID)
		if !ok {
			return fmt.Errorf("no usable closing status is available from %q", transitions.Current)
		}
		if target.Name == transitions.Current {
			return nil
		}
		return tc.client.Transition(ctx, tc.link.ItemID, target.StatusID)
	}
	var err error
	if keys.Transition == "" {
		err = transition()
	} else {
		err = s.step(ctx, tc, keys.Transition, transition)
	}
	if err != nil {
		return fmt.Errorf("closing %s: %w", tc.link.ItemKey, err)
	}
	if tc.ledger.UnmarkStepsWithPrefix(manualCommentPrefix) {
		return s.Store.SaveLedger(ctx, tc.taskID, tc.ledger)
	}
	return nil
}

func chooseCloseStatus(t *Transitions, statusID int) (Transition, bool) {
	for _, o := range t.Options {
		if statusID > 0 && o.StatusID == statusID && !o.RequiresFields {
			return o, true
		}
	}
	if statusID > 0 {
		return Transition{}, false
	}
	for _, o := range t.Options {
		if !o.RequiresFields && isDoneStatus(o) {
			return o, true
		}
	}
	return Transition{}, false
}

func isDoneStatus(o Transition) bool {
	for _, v := range []string{o.BuiltinKey, o.Value, o.Name} {
		if slices.Contains(doneStatusKeys, strings.ToLower(v)) {
			return true
		}
	}
	return false
}

// BookResult summarizes booked time.
type BookResult struct {
	Minutes int            `json:"minutes"`
	Entries []WorklogEntry `json:"entries"`
}

// bookTime books not-yet-booked session time, rounded per task and split
// into per-day worklogs. Sessions without an end are booked up to openEnd;
// when openEnd is zero they are skipped and booked once they have ended.
//
// Step keys combine stepPrefix with the set of sessions being booked, so a
// retry after a partial failure skips worklogs that were already created.
func (s *CompletionService) bookTime(ctx context.Context, tc *taskContext, openEnd time.Time, stepPrefix string) (BookResult, error) {
	intervals, sessionIDs, err := s.unbookedIntervals(ctx, tc, openEnd)
	if err != nil || len(intervals) == 0 {
		return BookResult{}, err
	}
	stepPrefix += ":" + sessionSetKey(sessionIDs)
	projectID, err := s.timeProject(ctx, tc)
	if err != nil {
		return BookResult{}, err
	}
	loc, err := time.LoadLocation(tc.settings.Timezone)
	if err != nil {
		return BookResult{}, err
	}
	description := tc.link.ItemTitle
	if task, err := s.Store.Host.Tasks().Get(ctx, tc.taskID); err == nil && task.Title != "" {
		description = task.Title
	}
	result := BookResult{Entries: PlanWorklogs(intervals, loc, tc.settings.Rounding())}
	for i, entry := range result.Entries {
		result.Minutes += entry.Minutes
		err := s.step(ctx, tc, fmt.Sprintf("%s:worklog:%d", stepPrefix, i), func() error {
			id, err := tc.client.CreateWorklog(ctx, worklogRequest(entry, projectID, tc.link.ItemID, tc.settings.Timezone, description))
			if err == nil {
				tc.ledger.WorklogIDs = append(tc.ledger.WorklogIDs, id)
			}
			return err
		})
		if err != nil {
			return result, fmt.Errorf("booking time on %s: %w", tc.link.ItemKey, err)
		}
	}
	tc.ledger.MarkSessionsBooked(sessionIDs)
	return result, s.Store.SaveLedger(ctx, tc.taskID, tc.ledger)
}

func worklogRequest(e WorklogEntry, projectID, itemID int, timezone, description string) WorklogRequest {
	start, _ := time.Parse("15:04", e.StartTime)
	return WorklogRequest{
		ProjectID: projectID, ItemID: itemID, Date: e.Date, StartTime: e.StartTime,
		EndTime:         start.Add(time.Duration(e.Minutes) * time.Minute).Format("15:04"),
		DurationMinutes: e.Minutes, Timezone: timezone, Description: description,
	}
}

// sessionSetKey identifies a set of sessions independently of their order.
func sessionSetKey(ids []string) string {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
	return hex.EncodeToString(sum[:8])
}

func (s *CompletionService) unbookedIntervals(ctx context.Context, tc *taskContext, openEnd time.Time) ([]Interval, []string, error) {
	sessions, err := s.taskSessions(ctx, tc.taskID)
	if err != nil {
		return nil, nil, err
	}
	var intervals []Interval
	var ids []string
	for _, sess := range sessions {
		if tc.ledger.SessionBooked(sess.ID) {
			continue
		}
		if iv, ok := sessionInterval(sess, openEnd); ok {
			intervals = append(intervals, iv)
			ids = append(ids, sess.ID)
		}
	}
	return intervals, ids, nil
}

// taskSessions lists all of a task's sessions.
func (s *CompletionService) taskSessions(ctx context.Context, taskID string) ([]pluginsdk.Session, error) {
	var all []pluginsdk.Session
	page := pluginsdk.Page{Limit: sessionPageLimit}
	for {
		sessions, info, err := s.Store.Host.Sessions().List(ctx, pluginsdk.SessionFilter{TaskIDs: []string{taskID}}, page)
		if err != nil {
			return nil, fmt.Errorf("reading Kandev sessions: %w", err)
		}
		all = append(all, sessions...)
		if info == nil || !info.HasMore || info.NextCursor == "" {
			return all, nil
		}
		page.Cursor = info.NextCursor
	}
}

// sessionInterval is a session's work span. A session that has not ended
// uses openEnd, or is skipped when openEnd is zero.
func sessionInterval(sess pluginsdk.Session, openEnd time.Time) (Interval, bool) {
	return spanInterval(sess.StartedAt, sess.EndedAt, openEnd)
}

// spanInterval parses a start and an optional end. A missing end uses
// openEnd; spans that cannot be parsed or have no length are skipped.
func spanInterval(startedAt string, endedAt *string, openEnd time.Time) (Interval, bool) {
	start, err := time.Parse(time.RFC3339Nano, startedAt)
	if err != nil {
		return Interval{}, false
	}
	end := openEnd
	if endedAt != nil {
		parsed, err := time.Parse(time.RFC3339Nano, *endedAt)
		if err != nil {
			return Interval{}, false
		}
		end = parsed
	}
	if end.IsZero() {
		return Interval{}, false
	}
	return Interval{Start: start, End: end}, end.After(start)
}

func (s *CompletionService) timeProject(ctx context.Context, tc *taskContext) (int, error) {
	if tc.link.TimeProjectID > 0 {
		return tc.link.TimeProjectID, nil
	}
	// The item's own or inherited project comes before the default: links
	// saved before inherited projects were read have none recorded.
	if item, err := tc.client.GetItem(ctx, tc.link.ItemID); err == nil && item.TimeProjectID > 0 {
		return item.TimeProjectID, nil
	}
	if tc.settings.DefaultTimeProjectID > 0 {
		return tc.settings.DefaultTimeProjectID, nil
	}
	return 0, fmt.Errorf("no Windshift time project for %s: set a default time project in the workspace settings", tc.link.ItemKey)
}

func payloadString(payload map[string]any, key string) string {
	v, _ := payload[key].(string)
	return v
}
