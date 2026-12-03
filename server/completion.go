package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/kdlbs/kandev/pluginsdk"
	"google.golang.org/grpc/status"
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
	// Credential, when set, resolves whose Windshift token acts on a task:
	// actorID is the user of an interactive action, empty for background
	// work. Without it the workspace token is used.
	Credential func(ctx context.Context, workspaceID, taskID string, link TaskLink, actorID string) (credential, error)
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

// load prepares background work on a task.
func (s *CompletionService) load(ctx context.Context, workspaceID, taskID string) (*taskContext, error) {
	return s.loadAs(ctx, workspaceID, taskID, "")
}

// token resolves the Windshift token for a task.
func (s *CompletionService) token(ctx context.Context, workspaceID, taskID string, link TaskLink, actorID string) (string, error) {
	if s.Credential != nil {
		cred, err := s.Credential(ctx, workspaceID, taskID, link, actorID)
		return cred.token, err
	}
	token, err := s.Store.Token(ctx, workspaceID)
	if err == nil && token == "" {
		err = ErrNotConfigured
	}
	return token, err
}

// loadAs prepares work on a task for a user's action (actorID) or, with an
// empty actorID, for background work.
func (s *CompletionService) loadAs(ctx context.Context, workspaceID, taskID, actorID string) (*taskContext, error) {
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
	if !found {
		return nil, ErrNotConfigured
	}
	if !link.MatchesSettings(workspaceID, settings) {
		return nil, ErrNotLinked
	}
	token, err := s.token(ctx, workspaceID, taskID, link, actorID)
	if err != nil {
		return nil, err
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
	if errors.Is(err, ErrOwnerNotConnected) {
		// Nobody to act as: record why, for the task panel, and drop the
		// event. Someone connected can close or book from the panel.
		return s.noteSkipped(ctx, taskID, e.EventID)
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
	tc.ledger.Skipped = ""
	tc.ledger.MarkProcessed(e.EventID)
	return s.Store.SaveLedger(ctx, taskID, tc.ledger)
}

// noteSkipped records that automation found nobody to act as.
func (s *CompletionService) noteSkipped(ctx context.Context, taskID, eventID string) error {
	ledger, err := s.Store.Ledger(ctx, taskID)
	if err != nil {
		return err
	}
	if ledger.Processed(eventID) {
		return nil
	}
	ledger.Skipped = skippedOwnerNotConnected
	return s.Store.SaveLedger(ctx, taskID, ledger)
}

// clearSkipped drops the skip note once a close or booking ran.
func (s *CompletionService) clearSkipped(ctx context.Context, tc *taskContext) error {
	if tc.ledger.Skipped == "" {
		return nil
	}
	tc.ledger.Skipped = ""
	return s.Store.SaveLedger(ctx, tc.taskID, tc.ledger)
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
			_, err := tc.client.Comment(ctx, tc.link.ItemID, comment)
			return err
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
	// Source is the time source the booking used, and Warning explains why
	// it differs from the configured one.
	Source  TimeSource `json:"source,omitempty"`
	Warning string     `json:"warning,omitempty"`
}

// bookTime books not-yet-booked agent time, rounded per task and split into
// per-day worklogs. Time comes from agent turns or sessions as the workspace
// settings choose; see unbookedWork. Work still running is booked up to
// openEnd; when openEnd is zero it is skipped and booked once it has ended.
//
// Step keys combine stepPrefix with the set of sessions or turns being
// booked, so a retry after a partial failure skips worklogs that were
// already created.
func (s *CompletionService) bookTime(ctx context.Context, tc *taskContext, openEnd time.Time, stepPrefix string) (BookResult, error) {
	work, err := s.unbookedWork(ctx, tc, openEnd, stepPrefix)
	if err != nil {
		return BookResult{}, err
	}
	result := BookResult{Source: work.source, Warning: work.warning}
	if len(work.intervals) == 0 {
		return result, nil
	}
	stepPrefix += ":" + work.setKey()
	projectID, err := s.timeProject(ctx, tc)
	if err != nil {
		return result, err
	}
	loc, err := time.LoadLocation(tc.settings.Timezone)
	if err != nil {
		return result, err
	}
	description := s.taskTitle(ctx, tc)
	result.Entries = PlanWorklogs(work.intervals, loc, tc.settings.Rounding())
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
	tc.ledger.MarkSessionsBooked(work.sessionIDs)
	tc.ledger.MarkTurnsBooked(work.turns)
	return result, s.Store.SaveLedger(ctx, tc.taskID, tc.ledger)
}

// taskTitle describes worklogs: the Kandev task title, or else the item's.
func (s *CompletionService) taskTitle(ctx context.Context, tc *taskContext) string {
	if task, err := s.Store.Host.Tasks().Get(ctx, tc.taskID); err == nil && task.Title != "" {
		return task.Title
	}
	return tc.link.ItemTitle
}

// unbookedWork is the agent time a booking covers: either sessions or turns.
type unbookedWork struct {
	source     TimeSource
	warning    string
	intervals  []Interval
	sessionIDs []string
	turns      []bookedTurn
}

// setKey identifies the booked sessions or turns independently of order.
// Session keys keep their original form so ledgers from earlier versions
// still match.
func (w unbookedWork) setKey() string {
	if w.source != TimeSourceTurns {
		return sessionSetKey(w.sessionIDs)
	}
	ids := make([]string, len(w.turns))
	for i, t := range w.turns {
		ids[i] = t.TurnID
	}
	return "turns:" + sessionSetKey(ids)
}

// unbookedWork reads the time to book. With the Agent turns source it uses
// turn timing when the workspace can read it, and otherwise falls back to
// sessions with a warning, so auto-booking never waits on a grant or an
// upgrade. A temporary outage, or a failed availability check, is returned
// turnOutageRetries times per booking key before falling back, so the event
// is redelivered first. Other turn read errors are always returned.
func (s *CompletionService) unbookedWork(ctx context.Context, tc *taskContext, openEnd time.Time, bookingKey string) (unbookedWork, error) {
	var warning string
	if tc.settings.TimeSource == TimeSourceTurns {
		availability := turnsAvailability(ctx, s.Store.Host, tc.workspaceID)
		if availability.err != nil {
			// Unknown is not unavailable: retry before falling back.
			readErr := fmt.Errorf("checking Kandev turn timing: %w", availability.err)
			if retry, err := s.countTurnOutage(ctx, tc, bookingKey, readErr); retry || err != nil {
				return unbookedWork{}, err
			}
		}
		if availability.Available {
			intervals, turns, err := s.unbookedTurnIntervals(ctx, tc, openEnd)
			if err == nil {
				return unbookedWork{source: TimeSourceTurns, intervals: intervals, turns: turns}, s.clearTurnOutages(ctx, tc)
			}
			if turnsOutage(err) {
				if retry, err := s.countTurnOutage(ctx, tc, bookingKey, err); retry || err != nil {
					return unbookedWork{}, err
				}
			} else if !turnsUnavailable(err) {
				return unbookedWork{}, fmt.Errorf("reading Kandev agent turns: %w", err)
			}
			availability.Reason = fmt.Sprintf("Kandev refused the turn timing read: %s", status.Convert(err).Message())
		}
		warning = "Booked session time instead of agent turns. " + availability.Reason
		log.Printf("windshift: task %s: %s", tc.taskID, warning)
	}
	intervals, ids, err := s.unbookedIntervals(ctx, tc, openEnd)
	if err != nil {
		return unbookedWork{}, err
	}
	return unbookedWork{source: TimeSourceSessions, warning: warning, intervals: intervals, sessionIDs: ids}, nil
}

// countTurnOutage records a temporary turn read failure for one booking. It
// reports true with the error to return while retries remain, and false once
// they are used up and booking should fall back to sessions. A ledger save
// failure is returned either way.
func (s *CompletionService) countTurnOutage(ctx context.Context, tc *taskContext, bookingKey string, readErr error) (bool, error) {
	attempt := tc.ledger.TurnOutages[bookingKey] + 1
	if attempt > turnOutageRetries {
		delete(tc.ledger.TurnOutages, bookingKey)
		return false, s.Store.SaveLedger(ctx, tc.taskID, tc.ledger)
	}
	if tc.ledger.TurnOutages == nil {
		tc.ledger.TurnOutages = map[string]int{}
	}
	tc.ledger.TurnOutages[bookingKey] = attempt
	if err := s.Store.SaveLedger(ctx, tc.taskID, tc.ledger); err != nil {
		return true, err
	}
	return true, fmt.Errorf("reading Kandev agent turns (attempt %d of %d before booking session time): %w", attempt, turnOutageRetries+1, readErr)
}

// clearTurnOutages forgets failed turn reads once a read succeeds.
func (s *CompletionService) clearTurnOutages(ctx context.Context, tc *taskContext) error {
	if len(tc.ledger.TurnOutages) == 0 {
		return nil
	}
	tc.ledger.TurnOutages = nil
	return s.Store.SaveLedger(ctx, tc.taskID, tc.ledger)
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
		// A session with booked turns was booked through Agent turns.
		if tc.ledger.SessionBooked(sess.ID) || tc.ledger.SessionHasBookedTurns(sess.ID) {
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
	var item *Item
	if tc.link.TimeProjectID == 0 {
		item, _ = tc.client.GetItem(ctx, tc.link.ItemID)
	}
	if id := resolveTimeProject(tc.link, item, tc.settings); id > 0 {
		return id, nil
	}
	return 0, fmt.Errorf("no Windshift time project for %s: set a default time project in the workspace settings", tc.link.ItemKey)
}

// resolveTimeProject picks the project time is booked on: the one recorded
// on the link, then the item's own or inherited one (links saved before
// inherited projects were read have none recorded), then the workspace
// default. item may be nil. Zero means there is none.
func resolveTimeProject(link TaskLink, item *Item, settings WorkspaceSettings) int {
	switch {
	case link.TimeProjectID > 0:
		return link.TimeProjectID
	case item != nil && item.TimeProjectID > 0:
		return item.TimeProjectID
	default:
		return settings.DefaultTimeProjectID
	}
}

func payloadString(payload map[string]any, key string) string {
	v, _ := payload[key].(string)
	return v
}
