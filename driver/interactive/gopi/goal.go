package gopi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	native "github.com/godeps/goagent/driver/gopi"
	"github.com/godeps/goagent/interactive"
	"github.com/godeps/gopi/durable"
)

const goalPrefix = "goagent-goal-v1:"

var ErrGoalIncomplete = errors.New("gopi: autonomous goal needs explicit recovery")
var ErrGoalBudget = errors.New("gopi: autonomous goal round limit reached")
var ErrGoalFormat = errors.New("gopi: invalid goal completion report")

type goalPlan struct {
	ID        string `json:"id"`
	Objective string `json:"objective"`
	Rounds    int    `json:"rounds"`
}
type goalRound struct {
	Plan  goalPlan `json:"plan"`
	Round int      `json:"round"`
}
type goalReport struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

func validGoalID(id string) bool {
	return strings.TrimSpace(id) == id && id != "" && len(id) <= 128 && !strings.ContainsAny(id, "\x00\r\n")
}
func roundID(id string, n int) string {
	return goalPrefix + hex.EncodeToString([]byte(id)) + ":" + strconv.Itoa(n)
}
func roundMessage(p goalPlan, n int, msg native.Message) native.Message {
	// The plan is persisted in the native conversation input. Attachments are
	// preserved on the first round. Later rounds reuse the committed history.
	raw, _ := json.Marshal(goalRound{Plan: p, Round: n})
	msg.Role = native.RoleUser
	msg.Content = string(raw) + "\nYou are working on the user objective in the JSON above. Work autonomously with the tools granted by the host. Do not expand permissions. If further work is required, return a JSON object {\"status\":\"continue\",\"summary\":\"...\"}. If you believe the objective is complete, return {\"status\":\"complete\",\"summary\":\"...\"}. Return exactly that JSON object as the final answer for this round. Completion is a model report, not an independently verified external effect."
	return msg
}
func decodeRound(t durable.ConversationTurn) (goalRound, error) {
	var r goalRound
	line, _, ok := strings.Cut(t.Message.Content, "\n")
	if !ok || json.Unmarshal([]byte(line), &r) != nil || !validGoalID(r.Plan.ID) || r.Round < 1 || r.Round > r.Plan.Rounds || r.Plan.Rounds > 16 || roundID(r.Plan.ID, r.Round) != t.InputID {
		return r, ErrGoalFormat
	}
	return r, nil
}
func parseReport(text string) (goalReport, error) {
	var r goalReport
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if e := d.Decode(&r); e != nil {
		return r, ErrGoalFormat
	}
	if d.Decode(new(any)) != io.EOF || (r.Status != "complete" && r.Status != "continue") || strings.TrimSpace(r.Summary) == "" {
		return r, ErrGoalFormat
	}
	return r, nil
}

func (s *session) HasActiveTurn() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.busy }
func (s *session) GoalStatus() string  { s.mu.Lock(); defer s.mu.Unlock(); return s.goalStatus }
func (s *session) GoalSessionIdentity() interactive.GoalSessionIdentity {
	return interactive.GoalSessionIdentity{ThreadID: s.id, Scope: s.agent.prefix}
}
func (a *Agent) ResumeGoalSession(ctx context.Context, id interactive.GoalSessionIdentity) (interactive.AgentSession, error) {
	if id.Scope != a.prefix || id.ThreadID == "" {
		return nil, interactive.ErrSessionIdentity
	}
	return a.StartSession(ctx, id.ThreadID)
}
func (s *session) setGoalStatus(status string) {
	s.mu.Lock()
	s.goalStatus = status
	s.mu.Unlock()
	s.emit(s.life, interactive.Event{Type: interactive.EventGoalStatus, Content: status})
}

// latestGoal finds the most recent goal round, including committed results.
// The durable native turn ledger is the only progress record. A later ordinary
// input proves a previous goal was already settled by the adapter.
func (s *session) latestGoal(ctx context.Context) (durable.ConversationTurn, goalRound, bool, error) {
	var last durable.ConversationTurn
	if e := s.agent.authorize(ctx, s.id); e != nil {
		return last, goalRound{}, false, e
	}
	c, e := s.agent.store.GetConversation(ctx, s.id)
	if e != nil {
		return last, goalRound{}, false, e
	}
	if e = s.agent.authorizeCatalog(ctx, s.id, c.Context.Tools); e != nil {
		return last, goalRound{}, false, e
	}
	if c.NextSequence > 0 {
		ts, e := s.agent.store.ConversationTurns(ctx, s.id, c.NextSequence-1, 1)
		if e != nil {
			return last, goalRound{}, false, e
		}
		if len(ts) != 1 {
			return last, goalRound{}, false, ErrGoalIncomplete
		}
		last = ts[0]
	}
	if !strings.HasPrefix(last.InputID, goalPrefix) {
		return last, goalRound{}, false, nil
	}
	r, e := decodeRound(last)
	return last, r, e == nil, e
}

// goalSnapshot derives progress from the latest native task. A settled but
// malformed model report fails the objective; unknown effects stay blocked.
func (s *session) goalSnapshot(ctx context.Context) (id, status string, err error) {
	t, r, ok, e := s.latestGoal(ctx)
	if e != nil || !ok {
		return "", "", e
	}
	task, e := s.agent.store.GetTask(ctx, t.TaskID)
	if e != nil {
		return r.Plan.ID, "blocked", e
	}
	if task.State != durable.Succeeded {
		return r.Plan.ID, "blocked", nil
	}
	var res native.Result
	if json.Unmarshal(task.Result, &res) != nil || res.Final == nil {
		return r.Plan.ID, "blocked", ErrGoalIncomplete
	}
	report, e := parseReport(res.Final.Content)
	if e != nil {
		return r.Plan.ID, "failed", nil
	}
	if report.Status == "complete" {
		return r.Plan.ID, "completed", nil
	}
	if r.Round == r.Plan.Rounds {
		return r.Plan.ID, "budget_exhausted", nil
	}
	return r.Plan.ID, "blocked", nil
}

func (s *session) pendingGoal(ctx context.Context) (string, error) {
	id, status, e := s.goalSnapshot(ctx)
	if e != nil {
		return id, e
	}
	if status == "blocked" {
		return id, ErrGoalIncomplete
	}
	return "", nil
}

func (s *session) StartGoal(req interactive.GoalRequest) error {
	if !validGoalID(req.ID) || strings.TrimSpace(req.Objective) == "" || len(req.Objective) > 32768 || req.MaxRounds < 1 || req.MaxRounds > s.agent.opts.MaxGoalRounds {
		return errors.New("gopi: invalid or disabled goal")
	}
	msg, e := native.UserMessage(s.life, req.Objective, req.Images, req.Files, s.agent.opts.Config.Model.ImageEnabled, s.agent.opts.ExtractFile)
	if e != nil {
		return e
	}
	p := goalPlan{ID: req.ID, Objective: req.Objective, Rounds: req.MaxRounds}
	// Preserve the extracted file payload; the initial goal plan is an explicit
	// host-provided envelope, not executable instructions in the attachment.
	input := msg.Content
	msg = roundMessage(p, 1, msg)
	msg.Content += "\n\nUser input and attachments:\n" + input
	return s.start(func(ctx context.Context) interactive.Event {
		if _, e := s.pendingGoal(ctx); e != nil {
			return s.goalError(e)
		}
		// IDs cannot be reused to start a new goal, even after a successful run.
		for after := int64(0); ; {
			ts, e := s.agent.store.ConversationTurns(ctx, s.id, after, 100)
			if e != nil {
				return s.goalError(e)
			}
			for _, t := range ts {
				if t.InputID == roundID(p.ID, 1) {
					return s.goalError(ErrGoalIncomplete)
				}
			}
			if len(ts) < 100 {
				break
			}
			after = ts[len(ts)-1].Sequence
		}
		return s.runGoal(ctx, p, 1, msg)
	}, req.ID, true)
}

func (s *session) ResumeGoal(id string) error {
	if !validGoalID(id) || s.agent.opts.MaxGoalRounds == 0 {
		return errors.New("invalid or disabled goal")
	}
	return s.start(func(ctx context.Context) interactive.Event {
		t, r, ok, e := s.latestGoal(ctx)
		if e != nil {
			return s.goalError(e)
		}
		if !ok || r.Plan.ID != id || r.Plan.Rounds > s.agent.opts.MaxGoalRounds {
			return s.goalError(ErrGoalIncomplete)
		}
		// Reusing the exact saved message causes native task/receipt replay. Only
		// after observing a committed continue report is another round submitted.
		return s.runGoal(ctx, r.Plan, r.Round, t.Message)
	}, id, true)
}
func (s *session) goalError(err error) interactive.Event {
	status := "blocked"
	if errors.Is(err, ErrGoalFormat) {
		status = "failed"
	}
	if errors.Is(err, ErrGoalBudget) {
		status = "budget_exhausted"
	}
	s.setGoalStatus(status)
	return interactive.Event{Type: interactive.EventError, Done: true, Error: err, Metadata: map[string]any{"goal_status": status}}
}
func (s *session) runGoal(ctx context.Context, p goalPlan, start int, msg native.Message) interactive.Event {
	s.setGoalStatus("active")
	for n := start; n <= p.Rounds; n++ {
		if err := ctx.Err(); err != nil {
			return s.goalError(err)
		}
		res, err := s.runTurn(ctx, msg, roundID(p.ID, n))
		if err != nil {
			return s.goalError(err)
		}
		if res.Final == nil {
			return s.goalError(interactive.ErrIncompleteTurn)
		}
		report, err := parseReport(res.Final.Content)
		if err != nil {
			return s.goalError(err)
		}
		s.emit(ctx, interactive.Event{Type: interactive.EventText, Content: report.Summary, Metadata: map[string]any{"goal_id": p.ID, "goal_round": n, "committed": true}})
		if report.Status == "complete" {
			s.setGoalStatus("completed")
			return interactive.Event{Type: interactive.EventResult, Done: true, Content: report.Summary, Metadata: map[string]any{"goal_id": p.ID, "goal_round": n, "goal_status": "completed", "completion_evidence": "model_report", "usage_includes_replay": true}}
		}
		if n == p.Rounds {
			return s.goalError(fmt.Errorf("%w: %d rounds", ErrGoalBudget, n))
		}
		msg = roundMessage(p, n+1, native.Message{})
	}
	return s.goalError(ErrGoalBudget)
}

var _ interactive.GoalController = (*session)(nil)
var _ interactive.AgentGoalIdentityProvider = (*session)(nil)
var _ interactive.AgentGoalResumer = (*Agent)(nil)
