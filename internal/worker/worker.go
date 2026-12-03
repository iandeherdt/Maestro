// Package worker runs one attempt on one issue (SPEC sections 7.4, 10.8
// and 19.5): prepare the workspace, prompt the agent, and after every turn
// decide between another turn, the verify gate, publication and failure.
//
// The agent never decides that its work is fit to publish. Its status line
// can ask for more turns or give up; it cannot skip a gate.
package worker

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/iandeherdt/Maestro/internal/assess"
	"github.com/iandeherdt/Maestro/internal/config"
	"github.com/iandeherdt/Maestro/internal/issue"
	"github.com/iandeherdt/Maestro/internal/judge"
	"github.com/iandeherdt/Maestro/internal/orchestrator"
	"github.com/iandeherdt/Maestro/internal/plan"
	"github.com/iandeherdt/Maestro/internal/prompt"
	"github.com/iandeherdt/Maestro/internal/ticketimage"
	"github.com/iandeherdt/Maestro/internal/tracker"
	"github.com/iandeherdt/Maestro/internal/workspace"
)

// Failure categories decided here. Agent categories come from the runner.
const (
	RefreshError      = "issue_state_refresh_error"
	ExportError       = "export_error"
	VerifyFailed      = "verify_failed"
	VerifyError       = "verify_error"
	PublishError      = "publish_error"
	NoChanges         = "no_changes"
	MaxTurnsExhausted = "max_turns_exhausted"
	DeclaredBlocked   = "agent_declared_blocked"
	QuotaExhausted    = "agent_quota_exhausted"
	NotLoggedIn       = "agent_not_logged_in"
	TurnFailed        = "turn_failed"
	// SessionUnknown: a continuation turn could not resume its session.
	// The worker starts a fresh session with the full prompt, once.
	SessionUnknown = "session_unknown"
	// Planning runs (SPEC 22).
	PlanBriefError = "plan_brief_error"
	PlanMalformed  = "plan_malformed"
	// Design runs (SPEC 27).
	DesignBriefError    = "design_brief_error"
	afterRunGracePeriod = 2 * time.Minute
	// maxOwnerComments is how many of the owner's most recent comments on a
	// ticket are given to the agent.
	maxOwnerComments = 20
)

// Turn is one agent turn to run.
type Turn struct {
	WorkspaceKey string
	Prompt       string
	// ResumeSessionID is empty for the first turn of an attempt.
	ResumeSessionID string
	// Model is the model for this turn; empty means the configured default.
	Model string
	// ReadOnly takes away every tool that changes a file or runs a
	// command: the turn of an independent reviewer (SPEC 13.8).
	ReadOnly bool
}

// TurnResult is a turn that ended normally.
type TurnResult struct {
	SessionID string
	// ResultText is the agent's final message. Untrusted.
	ResultText string
}

// AgentError is a turn that did not end normally (SPEC 10.7).
type AgentError struct {
	Category string
	Msg      string
	// QuotaResetAt is set when the CLI reported when the limit resets.
	QuotaResetAt time.Time
}

func (e *AgentError) Error() string { return e.Category + ": " + e.Msg }

// Runner drives the agent for one turn inside the sandbox and forwards its
// events. When ctx ends it must kill the whole sandbox unit.
type Runner interface {
	RunTurn(ctx context.Context, t Turn, onEvent func(orchestrator.Event)) (TurnResult, error)
}

// Export is the result of exporting the workspace's commits (SPEC 15.1).
type Export struct{ NoChanges bool }

// VerifyResult is the outcome of the verify command (SPEC 14).
type VerifyResult struct {
	Passed     bool
	ExitStatus int
	// OutputTail is the end of the command's output. Untrusted.
	OutputTail string
	// Screenshots were taken by the service after the command passed
	// (SPEC 24). ScreenshotNote says in the service's own words why there
	// are none, or fewer than asked for.
	Screenshots    []Screenshot
	ScreenshotNote string
	// Assessment is the agent's own judgement of the work, attached by
	// the worker before publishing (SPEC 13.7). Nil when self-review is
	// off for the ticket.
	Assessment *assess.Assessment
	// Visual is the independent review of the screenshots (SPEC 13.8),
	// attached by the worker before publishing. Nil when none ran.
	Visual *judge.Review
}

// Screenshot is one picture of the work. PNG was decoded and written again
// by the service, so it holds pixels and nothing else. What the pixels
// show comes from the agent's code.
type Screenshot struct {
	// Caption is a configured page, or a cleaned file name.
	Caption string
	PNG     []byte
}

// Rejection is a gate refusing the work: an import or diff-policy denial.
type Rejection struct {
	Category string
	Feedback []issue.Feedback
}

// Gates are the steps between the agent's commits and a pull request. All
// of them are run by the service, none by the agent.
type Gates interface {
	Export(ctx context.Context, ws workspace.Workspace) (Export, error)
	Verify(ctx context.Context, ws workspace.Workspace) (VerifyResult, error)
	// Publish imports the exported commits, applies the diff policy and the
	// secret scan, pushes and opens the pull request. Exactly one of the
	// record and the rejection is set when err is nil.
	Publish(ctx context.Context, is issue.Issue, ws workspace.Workspace, v VerifyResult) (*orchestrator.PublishRecord, *Rejection, error)
	// Design checks a design run's commits, takes pictures of its pages,
	// pushes it and opens its pull request (SPEC 27). Exactly one of the
	// design and the rejection is set when err is nil.
	Design(ctx context.Context, is issue.Issue, ws workspace.Workspace, folder string) (*plan.Design, *Rejection, error)
}

// CurrentPictures is an optional part of the gates: pictures of the code as
// it is, taken before a design agent starts (SPEC 27).
type CurrentPictures interface {
	Current(ctx context.Context, ws workspace.Workspace) CurrentState
}

// CheckPictures is an optional part of the gates: it puts the pictures of
// a check the agent asked for where the agent can open them (SPEC 13.6).
type CheckPictures interface {
	GiveCheckPictures(ctx context.Context, ws workspace.Workspace, shots []Screenshot) ([]CurrentFile, string)
}

// ShowSetter is an optional part of the gates: what the agent asked the
// pictures of its work to show (MAESTRO_SHOW, SPEC 24.3).
type ShowSetter interface {
	Show(workspaceKey string, things []string)
}

var showRE = regexp.MustCompile(`(?m)^[ \t]*MAESTRO_SHOW:[ \t]*(.*?)[ \t]*\r?$`)

// showThingRE is what a MAESTRO_SHOW item may hold: a page's path, a file
// or the name of a shot. No quotes, no shell characters.
var showThingRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._/?=&#%+,:-]{0,159}$|^/[A-Za-z0-9 ._/?=&#%+,:-]{0,159}$`)

// DeclaredShows reads the "MAESTRO_SHOW: ..." lines of the agent's final
// message: what the pictures of its work should show, in order, at most
// config.MaxScreenshots. Lines that do not have the allowed shape are
// left out.
func DeclaredShows(resultText string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range showRE.FindAllStringSubmatch(resultText, -1) {
		t := strings.TrimSpace(m[1])
		if !showThingRE.MatchString(t) || strings.Contains(t, "..") || strings.Contains(t, "|") || seen[t] || strings.EqualFold(t, "none") {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) == config.MaxScreenshots {
			break
		}
	}
	return out
}

// MaxChecks is how many checks the agent may ask for in one attempt.
const MaxChecks = 8

// CurrentState is what Current took and where the agent finds it.
type CurrentState struct {
	Shots []Screenshot
	Files []CurrentFile
	// Note says in the service's words why there are fewer or none.
	Note string
}

// TicketPictures is an optional part of the gates: it puts the pictures
// on the ticket where the agent can open them (SPEC 13.5).
type TicketPictures interface {
	// TicketImages replaces the pictures in the workspace with imgs and
	// returns their paths from the repository, in order. ok is false when
	// not all of them could be written.
	TicketImages(ctx context.Context, ws workspace.Workspace, imgs []ticketimage.Image) (paths []string, ok bool)
}

// ticketPictures downloads the ticket's pictures with the service's
// credentials and gives them to the agent. It never fails the attempt:
// without them the agent still has the text.
func (w *Worker) ticketPictures(ctx context.Context, is issue.Issue, ws workspace.Workspace, sink orchestrator.Sink) ([]prompt.TicketPicture, string) {
	src, ok := w.Tracker.(tracker.Images)
	dst, ok2 := w.Gates.(TicketPictures)
	if !ok || !ok2 {
		return nil, ""
	}
	res, err := src.TicketImages(ctx, is)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ""
		}
		sink.Event(orchestrator.Event{Kind: "notification", Message: "The pictures on the ticket could not be downloaded: " + err.Error()})
		return nil, "The pictures on the ticket, if it has any, could not be downloaded."
	}
	if len(res.Images) == 0 {
		return nil, res.Note
	}
	paths, ok := dst.TicketImages(ctx, ws, res.Images)
	note := res.Note
	if !ok {
		note = strings.TrimSpace(note + " Some pictures on the ticket could not be given to you.")
	}
	out := make([]prompt.TicketPicture, len(paths))
	for i, p := range paths {
		img := res.Images[i]
		out[i] = prompt.TicketPicture{Path: p, Where: img.Where, Author: img.Author, At: img.At}
	}
	if len(out) > 0 {
		sink.Event(orchestrator.Event{Kind: "notification", Message: fmt.Sprintf("%d picture(s) from the ticket given to the agent", len(out))})
	}
	return out, note
}

// CurrentFile is one picture of the current state as the agent sees it.
type CurrentFile struct{ Caption, Path string }

// Workspaces is the part of the workspace manager an attempt needs.
type Workspaces interface {
	Ensure(ctx context.Context, is issue.Issue) (workspace.Workspace, error)
	RunHook(ctx context.Context, name, workspaceKey string) error
	AfterRunBestEffort(ctx context.Context, workspaceKey string)
}

// Settings is the configuration an attempt runs with. It is read once, when
// the attempt starts.
type Settings struct {
	Config *config.Config
	Prompt *prompt.Builder
}

// Planning supplies what a planning run needs besides the idea: the
// machines tasks can be given to and the conversation so far.
type Planning interface {
	Brief(ctx context.Context, is issue.Issue) (plan.Brief, error)
}

// Designing supplies what a design run needs besides the idea: the plan,
// the folder and what was said since the plan.
type Designing interface {
	DesignBrief(ctx context.Context, is issue.Issue) (plan.DesignBrief, error)
}

// PullRequestNotes supplies what the owner wrote on the ticket's pull
// request and has not been answered by a commit yet (SPEC 15.8).
type PullRequestNotes interface {
	Feedback(ctx context.Context, is issue.Issue) ([]issue.Feedback, error)
}

// Worker implements orchestrator.Worker.
type Worker struct {
	Settings   func() Settings
	Tracker    tracker.Tracker
	Workspaces Workspaces
	Runner     Runner
	Gates      Gates
	// Planning is optional. Without it a planning attempt fails.
	Planning Planning
	// Designing is optional. Without it a design attempt fails.
	Designing Designing
	// Notes is optional. Without it comments on a pull request do not
	// reach the agent.
	Notes PullRequestNotes
	// Conversations is optional. With it, the first turn of a run
	// continues the conversation the owner had with the agent on a
	// terminal (`maestro talk`), when there is one.
	Conversations Conversations
}

// Conversations are the owner's own sessions with the agent that no run has
// continued yet.
type Conversations interface {
	// Pending is the session id of the conversation on a workspace, or "".
	Pending(workspaceKey string) string
	// Done forgets it once a run has continued it.
	Done(workspaceKey string)
}

// talkedNote starts the first prompt of a run that continues the owner's
// own conversation with the agent.
const talkedNote = "The owner and you talked about this ticket in this conversation, on a terminal or in a chat. " +
	"What you agreed there counts as the owner's wishes for this ticket. Now carry on with the task below.\n\n"

// conversation is the session a run starts in: the owner's pending
// conversation, or "" for a new one.
func (w *Worker) conversation(key string) string {
	if w.Conversations == nil {
		return ""
	}
	return w.Conversations.Pending(key)
}

type handle struct {
	cancel context.CancelFunc
	once   sync.Once
}

func (h *handle) Terminate() { h.once.Do(h.cancel) }

// Start launches the attempt and returns at once.
func (w *Worker) Start(a orchestrator.Attempt, sink orchestrator.Sink) (orchestrator.Handle, error) {
	if w.Settings == nil || w.Tracker == nil || w.Workspaces == nil || w.Runner == nil || w.Gates == nil {
		return nil, errors.New("worker is not fully configured")
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &handle{cancel: cancel}
	go func() {
		defer cancel()
		sink.Exit(w.run(ctx, a, sink))
	}()
	return h, nil
}

func failed(category string, err error) orchestrator.Outcome {
	out := orchestrator.Outcome{Kind: orchestrator.Failed, Category: category}
	if err != nil {
		out.Message = err.Error()
	}
	return out
}

var statusRE = regexp.MustCompile(`(?m)^[ \t]*MAESTRO_STATUS:[ \t]*(done|continue|blocked|check)[ \t]*\r?$`)

// DeclaredStatus reads the agent's status from its final message: the last
// line of the form "MAESTRO_STATUS: done|continue|blocked|check". No such line
// means done.
func DeclaredStatus(resultText string) string {
	m := statusRE.FindAllStringSubmatch(resultText, -1)
	if len(m) == 0 {
		return "done"
	}
	return m[len(m)-1][1]
}

func (w *Worker) run(ctx context.Context, a orchestrator.Attempt, sink orchestrator.Sink) orchestrator.Outcome {
	set := w.Settings()
	cfg := set.Config
	is := a.Issue
	phase := func(p orchestrator.Phase) { sink.Event(orchestrator.Event{Kind: "phase", Phase: p}) }

	phase(orchestrator.PreparingWorkspace)
	// A design has a workspace and a branch of its own, next to the idea's.
	wsIssue := is
	if a.Design {
		wsIssue = plan.DesignIssue(is)
	}
	ws, err := w.Workspaces.Ensure(ctx, wsIssue)
	if err != nil {
		return failed(orDefault(workspace.CategoryOf(err), "workspace_error"), err)
	}
	// From here on after_run runs on every exit path, also when the attempt
	// was cancelled, so it gets a context of its own.
	defer func() {
		phase(orchestrator.Finishing)
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), afterRunGracePeriod)
		defer cancel()
		w.Workspaces.AfterRunBestEffort(actx, ws.Key)
	}()

	if err := w.Workspaces.RunHook(ctx, workspace.BeforeRun, ws.Key); err != nil {
		return failed(orDefault(workspace.CategoryOf(err), workspace.HookFailed), err)
	}
	if a.Planning {
		return w.plan(ctx, a, set, ws, sink)
	}
	if a.Design {
		return w.design(ctx, a, set, ws, sink)
	}
	model := modelFor(cfg, is, false, sink)

	// What the owner wrote on the ticket belongs to the task: a
	// clarification, or what to change when the ticket came back for
	// rework. Only allowlisted commenters are returned.
	comments, err := w.Tracker.FetchFeedback(ctx, is, time.Time{})
	if err != nil {
		return failed(RefreshError, err)
	}
	if len(comments) > maxOwnerComments {
		comments = comments[len(comments)-maxOwnerComments:]
	}
	feedback := append([]issue.Feedback(nil), a.Feedback...)
	for _, c := range comments {
		feedback = append(feedback, issue.Feedback{Source: "tracker", Author: c.Author, Body: c.Body, At: c.CreatedAt})
	}
	if w.Notes != nil {
		notes, err := w.Notes.Feedback(ctx, is)
		if err != nil {
			return failed(RefreshError, err)
		}
		feedback = append(feedback, notes...)
	}

	pics, picNote := w.ticketPictures(ctx, is, ws, sink)

	maxTurns := int(cfg.Agent.MaxTurns)
	sessionID, reason := w.conversation(ws.Key), ""
	talked := sessionID != ""
	sessionReset := false
	var lastVerify *prompt.Verify
	// The agent is asked to judge its own work and report it (SPEC 13.7).
	review := selfReviewFor(cfg, is)
	var judged *assess.Assessment
	if review {
		judged = &assess.Assessment{Criteria: assess.TicketCriteria(is.Description)}
	}
	var ownerCriteria []assess.Criterion
	if judged != nil {
		ownerCriteria = judged.Criteria
	}
	verified := false     // the check ran once this attempt
	checks := 0           // checks the agent asked for
	showDeclared := false // the agent said what the pictures show
	showAsked := false    // it was asked to, once
	visualRounds := 0     // independent reviews of the pictures so far
	for turn := 1; ; turn++ {
		if ctx.Err() != nil {
			return orchestrator.Outcome{Kind: orchestrator.Normal}
		}
		phase(orchestrator.BuildingPrompt)
		first := func() (string, error) {
			return set.Prompt.First(prompt.Input{
				Issue: is, Attempt: a.Number, RetryKind: a.RetryKind, Feedback: feedback,
				WorkerName: cfg.Worker.Name, RepoName: cfg.Workspace.Repo,
				BaseBranch: cfg.Workspace.BaseBranch, Branch: ws.Branch,
				Pictures: pics, PictureNote: picNote, SelfReview: review,
				Criteria: ownerCriteria, Rubric: cfg.Review.Rubric,
			})
		}
		var text string
		if turn == 1 {
			text, err = first()
			if talked {
				text = talkedNote + text
			}
		} else {
			text, err = set.Prompt.Continuation(turn, maxTurns, reason, lastVerify)
		}
		if err != nil {
			return failed(prompt.RenderError, err)
		}

		phase(orchestrator.LaunchingAgentProcess)
		sink.Event(orchestrator.Event{Kind: "turn_start", TurnStart: true})
		res, err := w.Runner.RunTurn(ctx, Turn{WorkspaceKey: ws.Key, Prompt: text, ResumeSessionID: sessionID, Model: model}, sink.Event)
		var lost *AgentError
		if errors.As(err, &lost) && lost.Category == SessionUnknown && sessionID != "" && !sessionReset && ctx.Err() == nil {
			// The agent lost the session (SPEC 10.2). The work in the
			// workspace is still there, so a new session gets the full
			// prompt and carries on. This happens once per attempt.
			sessionReset = true
			sink.Event(orchestrator.Event{Kind: "session_reset"})
			if text, err = first(); err != nil {
				return failed(prompt.RenderError, err)
			}
			res, err = w.Runner.RunTurn(ctx, Turn{WorkspaceKey: ws.Key, Prompt: text, Model: model}, sink.Event)
		}
		if err != nil {
			if ctx.Err() != nil {
				return orchestrator.Outcome{Kind: orchestrator.Normal}
			}
			return agentOutcome(err)
		}
		sessionID = res.SessionID
		if talked {
			talked = false
			w.Conversations.Done(ws.Key)
		}

		// Is this still work we should be doing?
		refreshed, err := w.Tracker.FetchIssuesByIDs(ctx, []string{is.ID})
		if err != nil {
			return failed(RefreshError, err)
		}
		if len(refreshed) == 0 || !stillWanted(cfg, refreshed[0]) {
			return orchestrator.Outcome{Kind: orchestrator.Normal}
		}
		// The session was started for one text. If the issue was edited
		// since, nothing from this session is published; the scheduler
		// starts a fresh attempt for the new text.
		if refreshed[0].ContentHash != is.ContentHash {
			return orchestrator.Outcome{Kind: orchestrator.Normal}
		}

		phase(orchestrator.Exporting)
		exp, err := w.Gates.Export(ctx, ws)
		if err != nil {
			return failed(ExportError, err)
		}
		ss, showable := w.Gates.(ShowSetter)
		if showable {
			if shows := DeclaredShows(res.ResultText); len(shows) > 0 {
				ss.Show(ws.Key, shows)
			}
		}
		if showRE.MatchString(res.ResultText) {
			showDeclared = true
		}
		if judged != nil {
			// The agent judges its own work in its own turns (SPEC 13.7).
			// Criteria are only ever added, whatever turn states them,
			// and before the report that numbers them is read.
			judged.Criteria = assess.Merge(judged.Criteria, assess.ParseCriteria(res.ResultText))
			if assess.HasReport(res.ResultText) {
				judged.Read(res.ResultText)
				sink.Event(orchestrator.Event{Kind: "notification", Message: reportSummary(judged)})
			}
		}

		status := DeclaredStatus(res.ResultText)
		if status == "blocked" {
			blocked := orchestrator.Outcome{Kind: orchestrator.Failed, Category: DeclaredBlocked, Message: res.ResultText}
			// An agent that cannot run the check where it works (no
			// licence, no compiler) may stop because it sees no errors.
			// The service's own check can run, so it runs once on the
			// committed work and its output goes back to the agent,
			// rather than the ticket stopping on a guess.
			if exp.NoChanges || verified || turn >= maxTurns {
				return blocked
			}
			verified = true
			phase(orchestrator.Verifying)
			v, err := w.Gates.Verify(ctx, ws)
			if err != nil {
				return failed(VerifyError, err)
			}
			if v.Passed {
				return blocked
			}
			sink.Event(orchestrator.Event{Kind: "notification", Message: "The agent stopped without seeing the check fail. The check ran and its output goes back to the agent."})
			reason = prompt.ReasonVerifyFailed
			lastVerify = &prompt.Verify{ExitStatus: v.ExitStatus, OutputTail: v.OutputTail}
			continue
		}
		if status == "check" && turn < maxTurns {
			// The agent asks for the checks it cannot run where it works
			// (SPEC 13.6): the service runs them, as before publishing, and
			// the output and the pictures go back in the next turn. Nothing
			// is published.
			if checks >= MaxChecks {
				reason, lastVerify = prompt.ReasonCheckLimit, nil
				continue
			}
			checks++
			verified = true
			phase(orchestrator.Verifying)
			sink.Event(orchestrator.Event{Kind: "notification", Message: "The agent asked for the checks. They run on its committed work, and the result goes back to it."})
			v, err := w.Gates.Verify(ctx, ws)
			if err != nil {
				return failed(VerifyError, err)
			}
			lastVerify = &prompt.Verify{ExitStatus: v.ExitStatus, OutputTail: v.OutputTail, Passed: v.Passed, PictureNote: v.ScreenshotNote}
			if cp, ok := w.Gates.(CheckPictures); ok && len(v.Screenshots) > 0 {
				files, note := cp.GiveCheckPictures(ctx, ws, v.Screenshots)
				for _, f := range files {
					lastVerify.Pictures = append(lastVerify.Pictures, prompt.DesignPicture{Caption: f.Caption, Path: f.Path})
				}
				if note != "" {
					lastVerify.PictureNote = note
				}
			}
			reason = prompt.ReasonCheck
			continue
		}
		if exp.NoChanges || status == "continue" {
			if exp.NoChanges && status == "done" {
				return failed(NoChanges, nil)
			}
			if turn >= maxTurns {
				return failed(MaxTurnsExhausted, nil)
			}
			reason, lastVerify = prompt.ReasonContinue, nil
			if exp.NoChanges {
				reason = prompt.ReasonNoChanges
			}
			continue
		}

		// The agent knows what it built, so it says what the pictures of
		// the pull request show (SPEC 24.6). When it finished without
		// saying, it is asked once, before the checks.
		if showable && cfg.Screenshots.On() && !showDeclared && !showAsked && turn < maxTurns {
			showAsked = true
			reason, lastVerify = prompt.ReasonShow, nil
			continue
		}

		phase(orchestrator.Verifying)
		v, err := w.Gates.Verify(ctx, ws)
		if err != nil {
			return failed(VerifyError, err)
		}
		verified = true
		if !v.Passed {
			if turn >= maxTurns {
				return orchestrator.Outcome{Kind: orchestrator.Rejected, Category: VerifyFailed,
					Feedback: []issue.Feedback{{Source: "verify", Body: v.OutputTail}}}
			}
			reason = prompt.ReasonVerifyFailed
			lastVerify = &prompt.Verify{ExitStatus: v.ExitStatus, OutputTail: v.OutputTail}
			continue
		}

		if judged != nil {
			// What the agent judged of its own work goes on the pull
			// request as its report; the service does not act on it.
			v.Assessment = judged
		}

		if visualReviewFor(cfg, is) && len(v.Screenshots) > 0 {
			// Someone other than the builder looks at the pictures
			// (SPEC 13.8). A failing review goes back to the builder
			// while rounds and turns are left; the last one goes on the
			// pull request either way.
			visualRounds++
			phase(orchestrator.Verifying)
			rev, ran := w.visualReview(ctx, set, is, ws, v, pics, visualRounds, sink)
			if ctx.Err() != nil {
				return orchestrator.Outcome{Kind: orchestrator.Normal}
			}
			minScore := int(cfg.Visual.MinScore)
			if ran && !rev.Passed(minScore) && visualRounds < int(cfg.Visual.Rounds) && turn < maxTurns {
				sink.Event(orchestrator.Event{Kind: "notification", Message: visualSummary(rev, minScore) + " It goes back to the agent."})
				reason = prompt.ReasonVisualReview
				lastVerify = &prompt.Verify{Visual: visualFindings(rev, int(cfg.Visual.Rounds), minScore)}
				continue
			}
			if ran {
				sink.Event(orchestrator.Event{Kind: "notification", Message: visualSummary(rev, minScore)})
			}
			v.Visual = &rev
		}

		phase(orchestrator.Publishing)
		rec, rej, err := w.Gates.Publish(ctx, is, ws, v)
		switch {
		case err != nil:
			return failed(PublishError, err)
		case rej != nil:
			return orchestrator.Outcome{Kind: orchestrator.Rejected, Category: rej.Category, Feedback: rej.Feedback}
		case rec == nil:
			return failed(PublishError, errors.New("publisher returned neither a record nor a rejection"))
		}
		return orchestrator.Outcome{Kind: orchestrator.Published, Publish: rec}
	}
}

// plan runs a planning attempt: the agent reads the repository and answers
// with questions or with a plan. Nothing is exported, verified or
// published, whatever the agent did in the workspace.
func (w *Worker) plan(ctx context.Context, a orchestrator.Attempt, set Settings, ws workspace.Workspace, sink orchestrator.Sink) orchestrator.Outcome {
	cfg, is := set.Config, a.Issue
	phase := func(p orchestrator.Phase) { sink.Event(orchestrator.Event{Kind: "phase", Phase: p}) }
	if w.Planning == nil {
		return failed(PlanBriefError, errors.New("planning is not set up on this worker"))
	}
	model := modelFor(cfg, is, true, sink)
	phase(orchestrator.BuildingPrompt)
	brief, err := w.Planning.Brief(ctx, is)
	if err != nil {
		return failed(PlanBriefError, err)
	}
	pics, picNote := w.ticketPictures(ctx, is, ws, sink)
	first := func() (string, error) {
		return set.Prompt.Planning(prompt.PlanInput{Issue: is, RepoName: cfg.Workspace.Repo, Workers: brief.Workers, History: brief.History,
			Pictures: pics, PictureNote: picNote})
	}
	maxTurns := int(cfg.Agent.MaxTurns)
	sessionID, problem := w.conversation(ws.Key), ""
	talked := sessionID != ""
	sessionReset := false
	for turn := 1; ; turn++ {
		if ctx.Err() != nil {
			return orchestrator.Outcome{Kind: orchestrator.Normal}
		}
		var text string
		if turn == 1 {
			if text, err = first(); err != nil {
				return failed(prompt.RenderError, err)
			}
			if talked {
				text = talkedNote + text
			}
		} else {
			text = set.Prompt.PlanningRetry(turn, maxTurns, problem)
		}
		phase(orchestrator.LaunchingAgentProcess)
		sink.Event(orchestrator.Event{Kind: "turn_start", TurnStart: true})
		res, err := w.Runner.RunTurn(ctx, Turn{WorkspaceKey: ws.Key, Prompt: text, ResumeSessionID: sessionID, Model: model}, sink.Event)
		var lost *AgentError
		if errors.As(err, &lost) && lost.Category == SessionUnknown && sessionID != "" && !sessionReset && ctx.Err() == nil {
			sessionReset = true
			sink.Event(orchestrator.Event{Kind: "session_reset"})
			if text, err = first(); err != nil {
				return failed(prompt.RenderError, err)
			}
			res, err = w.Runner.RunTurn(ctx, Turn{WorkspaceKey: ws.Key, Prompt: text, Model: model}, sink.Event)
		}
		if err != nil {
			if ctx.Err() != nil {
				return orchestrator.Outcome{Kind: orchestrator.Normal}
			}
			return agentOutcome(err)
		}
		sessionID = res.SessionID
		if talked {
			talked = false
			w.Conversations.Done(ws.Key)
		}

		// Is this still an idea the owner wants planned, with the same text?
		refreshed, err := w.Tracker.FetchIssuesByIDs(ctx, []string{is.ID})
		if err != nil {
			return failed(RefreshError, err)
		}
		if len(refreshed) == 0 || !stillWanted(cfg, refreshed[0]) || refreshed[0].ContentHash != is.ContentHash ||
			issue.NormalizeState(refreshed[0].State) != issue.NormalizeState(cfg.Tracker.PlanningState) {
			return orchestrator.Outcome{Kind: orchestrator.Normal}
		}

		p, err := plan.Parse(res.ResultText, brief.Workers)
		if err == nil {
			return orchestrator.Outcome{Kind: orchestrator.Planned, Plan: p}
		}
		var fe *plan.FormatError
		if !errors.As(err, &fe) || turn >= maxTurns {
			return failed(PlanMalformed, err)
		}
		problem = fe.Msg
	}
}

// design runs a design attempt: the agent writes a design for the idea's
// plan into one folder, and the service checks it, takes pictures of it and
// opens a pull request with it. The project's verify command is not run: a
// design is not part of the product until the owner merges it.
func (w *Worker) design(ctx context.Context, a orchestrator.Attempt, set Settings, ws workspace.Workspace, sink orchestrator.Sink) orchestrator.Outcome {
	cfg, is := set.Config, a.Issue
	phase := func(p orchestrator.Phase) { sink.Event(orchestrator.Event{Kind: "phase", Phase: p}) }
	if w.Designing == nil {
		return failed(DesignBriefError, errors.New("the design stage is not set up on this worker"))
	}
	model := modelFor(cfg, is, true, sink)
	phase(orchestrator.BuildingPrompt)
	brief, err := w.Designing.DesignBrief(ctx, is)
	if err != nil {
		return failed(DesignBriefError, err)
	}
	history := brief.History
	if w.Notes != nil {
		// Comments on the design's pull request that no commit answered.
		notes, err := w.Notes.Feedback(ctx, plan.DesignIssue(is))
		if err != nil {
			return failed(RefreshError, err)
		}
		history = append(history, notes...)
	}
	// Why the service refused the commits of the attempt before.
	history = append(history, a.Feedback...)
	tasks := make([]prompt.DesignTask, len(brief.Tasks))
	for i, t := range brief.Tasks {
		tasks[i] = prompt.DesignTask{Title: t.Title, Description: t.Body}
	}
	// Pictures of the project as it is now, so the design starts from
	// what is really there.
	var current []prompt.DesignPicture
	if cp, ok := w.Gates.(CurrentPictures); ok {
		phase(orchestrator.Verifying)
		for _, f := range cp.Current(ctx, ws).Files {
			current = append(current, prompt.DesignPicture{Caption: f.Caption, Path: f.Path})
		}
		if ctx.Err() != nil {
			return orchestrator.Outcome{Kind: orchestrator.Normal}
		}
	}
	first := func() (string, error) {
		return set.Prompt.Design(prompt.DesignInput{Issue: is, RepoName: cfg.Workspace.Repo, Kind: cfg.Design.Kind,
			Folder: brief.Folder, Tasks: tasks, History: history, Current: current})
	}
	maxTurns := int(cfg.Agent.MaxTurns)
	sessionID, reason := w.conversation(ws.Key), ""
	talked := sessionID != ""
	sessionReset := false
	for turn := 1; ; turn++ {
		if ctx.Err() != nil {
			return orchestrator.Outcome{Kind: orchestrator.Normal}
		}
		phase(orchestrator.BuildingPrompt)
		var text string
		if turn == 1 {
			text, err = first()
			if talked {
				text = talkedNote + text
			}
		} else {
			text, err = set.Prompt.Continuation(turn, maxTurns, reason, nil)
		}
		if err != nil {
			return failed(prompt.RenderError, err)
		}
		phase(orchestrator.LaunchingAgentProcess)
		sink.Event(orchestrator.Event{Kind: "turn_start", TurnStart: true})
		res, err := w.Runner.RunTurn(ctx, Turn{WorkspaceKey: ws.Key, Prompt: text, ResumeSessionID: sessionID, Model: model}, sink.Event)
		var lost *AgentError
		if errors.As(err, &lost) && lost.Category == SessionUnknown && sessionID != "" && !sessionReset && ctx.Err() == nil {
			sessionReset = true
			sink.Event(orchestrator.Event{Kind: "session_reset"})
			if text, err = first(); err != nil {
				return failed(prompt.RenderError, err)
			}
			res, err = w.Runner.RunTurn(ctx, Turn{WorkspaceKey: ws.Key, Prompt: text, Model: model}, sink.Event)
		}
		if err != nil {
			if ctx.Err() != nil {
				return orchestrator.Outcome{Kind: orchestrator.Normal}
			}
			return agentOutcome(err)
		}
		sessionID = res.SessionID

		// Is this still an idea the owner wants a design for, with the
		// same text?
		refreshed, err := w.Tracker.FetchIssuesByIDs(ctx, []string{is.ID})
		if err != nil {
			return failed(RefreshError, err)
		}
		if len(refreshed) == 0 || !stillWanted(cfg, refreshed[0]) || refreshed[0].ContentHash != is.ContentHash ||
			issue.NormalizeState(refreshed[0].State) != issue.NormalizeState(cfg.Tracker.DesignState) {
			return orchestrator.Outcome{Kind: orchestrator.Normal}
		}

		phase(orchestrator.Exporting)
		exp, err := w.Gates.Export(ctx, ws)
		if err != nil {
			return failed(ExportError, err)
		}
		status := DeclaredStatus(res.ResultText)
		if status == "blocked" {
			return orchestrator.Outcome{Kind: orchestrator.Failed, Category: DeclaredBlocked, Message: res.ResultText}
		}
		if exp.NoChanges || status == "continue" {
			if exp.NoChanges && status == "done" {
				return failed(NoChanges, nil)
			}
			if turn >= maxTurns {
				return failed(MaxTurnsExhausted, nil)
			}
			reason = prompt.ReasonContinue
			if exp.NoChanges {
				reason = prompt.ReasonNoChanges
			}
			continue
		}

		phase(orchestrator.Publishing)
		d, rej, err := w.Gates.Design(ctx, is, ws, brief.Folder)
		switch {
		case err != nil:
			return failed(PublishError, err)
		case rej != nil:
			return orchestrator.Outcome{Kind: orchestrator.Rejected, Category: rej.Category, Feedback: rej.Feedback}
		case d == nil:
			return failed(PublishError, errors.New("the design gate returned neither a design nor a rejection"))
		}
		return orchestrator.Outcome{Kind: orchestrator.Designed, Design: d}
	}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func agentOutcome(err error) orchestrator.Outcome {
	var ae *AgentError
	if !errors.As(err, &ae) {
		return failed(TurnFailed, err)
	}
	switch ae.Category {
	case QuotaExhausted:
		return orchestrator.Outcome{Kind: orchestrator.Quota, Category: ae.Category, Message: ae.Msg, QuotaResetAt: ae.QuotaResetAt}
	case NotLoggedIn:
		return orchestrator.Outcome{Kind: orchestrator.NotLoggedIn, Category: ae.Category, Message: ae.Msg}
	}
	return orchestrator.Outcome{Kind: orchestrator.Failed, Category: orDefault(ae.Category, TurnFailed), Message: ae.Msg}
}

// stillWanted mirrors the scheduler's rule: the issue is in an active
// state, approved, and labelled for this worker.
// modelFor picks the model for the ticket and reports it, so that the log
// and the status page show which one ran and whether a wish was refused.
func modelFor(cfg *config.Config, is issue.Issue, planning bool, sink orchestrator.Sink) string {
	model, refused := cfg.Claude.ModelFor(is.Labels, planning)
	switch {
	case refused != "":
		sink.Event(orchestrator.Event{Kind: "model_refused", Message: "the ticket asks for a model that is not allowed here; the default is used"})
	case model != "":
		sink.Event(orchestrator.Event{Kind: "model", Message: "model " + model})
	}
	return model
}

// selfReviewFor reports whether the agent is asked to judge its own work
// on this ticket: switched on, and the ticket not labelled review:off.
// visualReviewFor reports whether the pictures of the ticket's work are
// reviewed by an independent agent (SPEC 13.8).
func visualReviewFor(cfg *config.Config, is issue.Issue) bool {
	if !cfg.Visual.Enabled {
		return false
	}
	for _, l := range is.Labels {
		if config.Normalize(l) == config.VisualReviewOffLabel {
			return false
		}
	}
	return true
}

// visualReview runs one independent review of the pictures: a fresh,
// read-only session that did not build the work. ran is false when it
// could not run; the review then carries the service's note why.
func (w *Worker) visualReview(ctx context.Context, set Settings, is issue.Issue, ws workspace.Workspace, v VerifyResult,
	refs []prompt.TicketPicture, round int, sink orchestrator.Sink) (judge.Review, bool) {
	cfg := set.Config
	criteria := judge.Criteria(assess.TicketCriteria(is.Description), cfg.Visual.Rubric)
	rev := judge.Review{Round: round, Criteria: criteria}
	cp, ok := w.Gates.(CheckPictures)
	if !ok {
		rev.Note = "The visual review did not run: this worker cannot give the pictures to a reviewer."
		return rev, false
	}
	files, note := cp.GiveCheckPictures(ctx, ws, v.Screenshots)
	if len(files) == 0 {
		rev.Note = "The visual review did not run: the pictures could not be given to the reviewer. " + note
		return rev, false
	}
	var pics []prompt.DesignPicture
	for _, f := range files {
		pics = append(pics, prompt.DesignPicture{Caption: f.Caption, Path: f.Path})
	}
	text, err := set.Prompt.VisualReview(prompt.VisualInput{Title: is.Title, Description: is.Description,
		Criteria: criteria, Pictures: pics, MinScore: int(cfg.Visual.MinScore), References: refs})
	if err != nil {
		rev.Note = "The visual review did not run: its prompt could not be built."
		return rev, false
	}
	sink.Event(orchestrator.Event{Kind: "notification", Message: fmt.Sprintf("An independent reviewer looks at the %d picture(s) of the work (review %d of at most %d).", len(pics), round, cfg.Visual.Rounds)})
	model := cfg.Visual.Model
	res, err := w.Runner.RunTurn(ctx, Turn{WorkspaceKey: ws.Key, Prompt: text, Model: model, ReadOnly: true}, sink.Event)
	if err != nil {
		rev.Note = "The visual review did not run: the reviewer's turn failed."
		var ae *AgentError
		if errors.As(err, &ae) {
			rev.Note += " (" + ae.Category + ")"
		}
		return rev, false
	}
	got := judge.Parse(res.ResultText, criteria)
	got.Round = round
	return got, true
}

// visualSummary says in the service's words what the reviewer decided.
func visualSummary(r judge.Review, minScore int) string {
	verdict := "did not pass"
	if r.Passed(minScore) {
		verdict = "passed"
	}
	return fmt.Sprintf("The independent visual review %s: score %d of 5 (%d needed), %d of %d criteria failed, %d other finding(s).",
		verdict, r.Score, minScore, len(r.Failed()), len(r.Criteria), len(r.Findings))
}

// visualFindings turns a failing review into feedback for the builder.
func visualFindings(r judge.Review, rounds, minScore int) *prompt.VisualFindings {
	f := &prompt.VisualFindings{Round: r.Round, Rounds: rounds, Score: r.Score, MinScore: minScore, Findings: r.Findings}
	for _, it := range r.Failed() {
		f.Failed = append(f.Failed, r.Criterion(it.N)+" -- "+it.Reason)
	}
	if len(r.Items) < len(r.Criteria) {
		f.Findings = append(f.Findings, "The reviewer did not judge every criterion; unjudged criteria do not pass.")
	}
	return f
}

func selfReviewFor(cfg *config.Config, is issue.Issue) bool {
	if !cfg.Review.Enabled {
		return false
	}
	for _, l := range is.Labels {
		if config.Normalize(l) == config.ReviewOffLabel {
			return false
		}
	}
	return true
}

// reportSummary says in the service's words what the agent reported.
func reportSummary(a *assess.Assessment) string {
	verdict := a.Verdict
	if verdict == "" {
		verdict = "none"
	}
	msg := fmt.Sprintf("The agent judged its own work: %d of %d criteria met, %d open problems named, verdict %s.",
		len(a.Criteria)-a.Unmet(), len(a.Criteria), len(a.Problems), verdict)
	if a.Unjudged() {
		msg += " It judged none of the criteria."
	}
	if a.Mismatched() {
		msg += fmt.Sprintf(" Its report numbers %d criteria, more than the %d stated, so it was not matched to them.", a.Numbered, len(a.Criteria))
	}
	return msg
}

func stillWanted(cfg *config.Config, is issue.Issue) bool {
	state := issue.NormalizeState(is.State)
	active := false
	for _, s := range cfg.Tracker.ActiveStates {
		if issue.NormalizeState(s) == state {
			active = true
		}
	}
	for _, s := range cfg.Tracker.TerminalStates {
		if issue.NormalizeState(s) == state {
			active = false
		}
	}
	return active && !is.Closed && is.Dispatchable && is.HasLabels(cfg.Tracker.RequiredLabels)
}
