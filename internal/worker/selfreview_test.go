package worker

import (
	"context"
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/assess"
	"github.com/iandeherdt/Maestro/internal/issue"
	"github.com/iandeherdt/Maestro/internal/orchestrator"
	"github.com/iandeherdt/Maestro/internal/workspace"
)

const (
	criteria = "Done.\nMAESTRO_CRITERIA: login with a valid password works | proof: test\nMAESTRO_STATUS: done"
	ready    = "MAESTRO_REVIEW: 1 | met | test: TestLogin\nMAESTRO_VERDICT: ready\nMAESTRO_STATUS: done"
	fixing   = "MAESTRO_REVIEW: 1 | not met | none\nMAESTRO_PROBLEM: no test for a wrong password\nMAESTRO_VERDICT: fixing\nMAESTRO_STATUS: done"
)

func reviewRig(t *testing.T, turns ...script) *rig {
	t.Helper()
	r := newRig(t, turns...)
	r.cfg.Review.Enabled = true
	r.cfg.Review.MaxRounds = 2
	r.cfg.Agent.MaxTurns = 5
	return r
}

func TestTheAgentJudgesItsWorkBeforeItIsPublished(t *testing.T) {
	r := reviewRig(t, script{text: criteria, verifyOK: true}, script{text: ready, verifyOK: true})
	r.cfg.Review.Rubric = "Every endpoint is in openapi.yaml."
	out := r.run(orchestrator.Attempt{})
	if out.Kind != orchestrator.Published || r.f.publishes != 1 {
		t.Fatalf("outcome = %+v", out)
	}
	if first := r.f.prompts[0].Prompt; !strings.Contains(first, "MAESTRO_CRITERIA: <something that can be checked>") {
		t.Fatal("the first turn does not ask for acceptance criteria")
	}
	review := r.f.prompts[1].Prompt
	for _, want := range []string{"self-review round 1 of at most 2", "<<<CRITERIA", "1. login with a valid password works | proof: test",
		"MAESTRO_REVIEW: <number> | met | <evidence>", "MAESTRO_VERDICT: ready", "Every endpoint is in openapi.yaml."} {
		if !strings.Contains(review, want) {
			t.Fatalf("the self-review turn lacks %q:\n%s", want, review)
		}
	}
	a := r.f.published.Assessment
	if a == nil || a.Rounds != 1 || !a.Done() || len(a.Criteria) != 1 || a.Judged[0].Value != "TestLogin" {
		t.Fatalf("assessment = %+v", a)
	}
}

func TestTheAgentFixesWhatItFoundAndJudgesAgain(t *testing.T) {
	r := reviewRig(t, script{text: criteria, verifyOK: true}, script{text: fixing, verifyOK: true}, script{text: ready, verifyOK: true})
	if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published {
		t.Fatalf("outcome = %+v", out)
	}
	if r.f.verifies != 3 {
		t.Fatalf("verifies = %d: the fixes were not checked again", r.f.verifies)
	}
	second := r.f.prompts[2].Prompt
	if !strings.Contains(second, "round 2 of at most 2") || !strings.Contains(second, "criterion 1: judged not met") {
		t.Fatalf("second round:\n%s", second)
	}
	if a := r.f.published.Assessment; a.Rounds != 2 || !a.Done() || len(a.Problems) != 0 {
		t.Fatalf("assessment = %+v", a)
	}
}

func TestWorkIsPublishedWhenTheRoundsRunOut(t *testing.T) {
	r := reviewRig(t, script{text: criteria, verifyOK: true}, script{text: fixing, verifyOK: true}, script{text: fixing, verifyOK: true})
	if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published || len(r.f.prompts) != 3 {
		t.Fatalf("outcome = %+v after %d turns", out, len(r.f.prompts))
	}
	a := r.f.published.Assessment
	if a.Rounds != 2 || a.Done() || a.Verdict != assess.Fixing || a.Unmet() != 1 || len(a.Problems) != 1 {
		t.Fatalf("assessment = %+v", a)
	}
}

func TestReadyWithoutEvidenceIsNotDone(t *testing.T) {
	r := reviewRig(t, script{text: criteria, verifyOK: true},
		script{text: "MAESTRO_REVIEW: 1 | met | none\nMAESTRO_VERDICT: ready\nMAESTRO_STATUS: done", verifyOK: true},
		script{text: ready, verifyOK: true})
	r.run(orchestrator.Attempt{})
	if !strings.Contains(r.f.prompts[2].Prompt, "criterion 1: judged met without evidence") {
		t.Fatalf("second round:\n%s", r.f.prompts[2].Prompt)
	}
}

func TestTheOwnersCriteriaComeFromTheTicket(t *testing.T) {
	r := reviewRig(t, script{text: "MAESTRO_STATUS: done", verifyOK: true}, script{text: ready, verifyOK: true})
	r.is.Description = "Fix it.\n\n## Acceptance criteria\n- Wrong password shows an error\n"
	r.is.ContentHash = issue.ContentHash(r.is.Title, r.is.Description)
	r.tr.Put(r.is)
	r.run(orchestrator.Attempt{})
	if !strings.Contains(r.f.prompts[1].Prompt, "1. Wrong password shows an error (owner)") {
		t.Fatalf("review turn:\n%s", r.f.prompts[1].Prompt)
	}
}

func TestNoSelfReviewWhenSwitchedOff(t *testing.T) {
	for name, set := range map[string]func(*rig){
		"label":   func(r *rig) { r.is.Labels = append(r.is.Labels, "Review:Off") },
		"setting": func(r *rig) { r.cfg.Review.Enabled = false },
	} {
		r := reviewRig(t, script{text: criteria, verifyOK: true})
		set(r)
		r.tr.Put(r.is)
		if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published || len(r.f.prompts) != 1 || r.f.published.Assessment != nil {
			t.Fatalf("%s: outcome %+v, %d turns", name, out, len(r.f.prompts))
		}
		if strings.Contains(r.f.prompts[0].Prompt, "MAESTRO_CRITERIA") {
			t.Fatalf("%s: the first turn asks for criteria", name)
		}
	}
}

func TestNoTurnLeftForTheSelfReview(t *testing.T) {
	r := reviewRig(t, script{text: criteria, verifyOK: true})
	r.cfg.Agent.MaxTurns = 1
	r.run(orchestrator.Attempt{})
	if a := r.f.published.Assessment; a == nil || a.Rounds != 0 || a.Skipped != "no turns were left for it" {
		t.Fatalf("assessment = %+v", a)
	}
}

// headGates reports one exported commit for every export.
type headGates struct {
	*fakes
	pictures int
}

func (h *headGates) ExportedHead(string) string { return sha }

func (h *headGates) Verify(ctx context.Context, ws workspace.Workspace) (VerifyResult, error) {
	v, err := h.fakes.Verify(ctx, ws)
	if v.Passed {
		v.Screenshots = []Screenshot{{Caption: "index.html", PNG: []byte("png")}}
	}
	return v, err
}

func (h *headGates) GiveCheckPictures(_ context.Context, _ workspace.Workspace, shots []Screenshot) ([]CurrentFile, string) {
	h.pictures += len(shots)
	return []CurrentFile{{Caption: "index.html", Path: "../check-screenshots/1.png"}}, ""
}

func TestReadyOnTheSameCommitIsNotCheckedAgain(t *testing.T) {
	r := reviewRig(t, script{text: criteria, verifyOK: true}, script{text: ready, verifyOK: true})
	g := &headGates{fakes: r.f}
	r.w.Gates = g
	if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published {
		t.Fatalf("outcome = %+v", out)
	}
	if r.f.verifies != 1 {
		t.Fatalf("verifies = %d", r.f.verifies)
	}
	if g.pictures != 1 || !strings.Contains(r.f.prompts[1].Prompt, "../check-screenshots/1.png: index.html") {
		t.Fatalf("the self-review turn did not get the screenshots:\n%s", r.f.prompts[1].Prompt)
	}
	if len(r.f.published.Screenshots) != 1 {
		t.Fatal("the reused checks lost their screenshots")
	}
}
