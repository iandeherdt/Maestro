package worker

import (
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/orchestrator"
)

const (
	visualFail = "MAESTRO_VISUAL: 1 | fail | smooth tubes, no knuckles\nMAESTRO_VISUAL: 2 | pass | fine\n" +
		"MAESTRO_VISUAL_FINDING: the thumb clips into the grip\nMAESTRO_VISUAL_SCORE: 2\nMAESTRO_VISUAL_VERDICT: fail"
	visualPass = "MAESTRO_VISUAL: 1 | pass | knuckles and pads\nMAESTRO_VISUAL: 2 | pass | fine\n" +
		"MAESTRO_VISUAL_SCORE: 4\nMAESTRO_VISUAL_VERDICT: pass"
)

func visualRig(t *testing.T, turns ...script) (*rig, *checkGates) {
	t.Helper()
	r := newRig(t, turns...)
	r.cfg.Visual.Enabled = true
	r.cfg.Visual.Rounds = 2
	r.cfg.Visual.MinScore = 4
	r.cfg.Visual.Model = "review-model"
	r.cfg.Agent.MaxTurns = 5
	r.is.Description = "Make the arms realistic.\n\n## Done when\n- fingers are separate with visible joints\n- the glove reads as leather\n"
	g := &checkGates{fakes: r.f}
	r.w.Gates = g
	return r, g
}

// A failing review goes back to the builder; the builder fixes it, and the
// next review passes and goes on the pull request.
func TestAFailingVisualReviewGoesBackToTheBuilder(t *testing.T) {
	r, g := visualRig(t,
		script{text: "Built it.\nMAESTRO_SHOW: Arms\nMAESTRO_STATUS: done", verifyOK: true},
		script{text: visualFail},
		script{text: "Fixed the knuckles.\nMAESTRO_STATUS: done", verifyOK: true},
		script{text: visualPass})
	out := r.run(orchestrator.Attempt{})
	if out.Kind != orchestrator.Published || r.f.publishes != 1 || len(r.f.prompts) != 4 || g.given != 2 {
		t.Fatalf("outcome %+v, publishes %d, turns %d, given %d", out, r.f.publishes, len(r.f.prompts), g.given)
	}
	rev := r.f.prompts[1]
	if !rev.ReadOnly || rev.ResumeSessionID != "" || rev.Model != "review-model" {
		t.Fatalf("the reviewer's turn is %+v", rev)
	}
	for _, want := range []string{"independent reviewer", "../check-screenshots/1.png", "1. fingers are separate with visible joints", "MAESTRO_VISUAL_VERDICT"} {
		if !strings.Contains(rev.Prompt, want) {
			t.Fatalf("the review prompt lacks %q:\n%s", want, rev.Prompt)
		}
	}
	back := r.f.prompts[2]
	if back.ReadOnly || back.ResumeSessionID != "sess-1" || !strings.Contains(back.Prompt, "did not pass it") ||
		!strings.Contains(back.Prompt, "smooth tubes, no knuckles") || !strings.Contains(back.Prompt, "the thumb clips into the grip") {
		t.Fatalf("the builder got back:\n%+v", back)
	}
	v := r.f.published.Visual
	if v == nil || !v.Passed(4) || v.Round != 2 {
		t.Fatalf("published review %+v", v)
	}
}

// The last round's failing review is published, not looped on.
func TestTheLastFailingReviewIsPublished(t *testing.T) {
	r, _ := visualRig(t,
		script{text: "MAESTRO_STATUS: done", verifyOK: true}, script{text: visualFail},
		script{text: "MAESTRO_STATUS: done", verifyOK: true}, script{text: visualFail})
	if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published || len(r.f.prompts) != 4 {
		t.Fatalf("outcome %+v after %d turns", out, len(r.f.prompts))
	}
	if v := r.f.published.Visual; v == nil || v.Passed(4) || v.Round != 2 {
		t.Fatalf("published review %+v", v)
	}
}

func TestNoVisualReviewWithoutPicturesOrWhenOff(t *testing.T) {
	r, _ := visualRig(t, script{text: "MAESTRO_STATUS: done", verifyOK: true})
	r.is.Labels = append(r.is.Labels, "visual-review:off")
	if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published || len(r.f.prompts) != 1 || r.f.published.Visual != nil {
		t.Fatalf("outcome %+v, turns %d", out, len(r.f.prompts))
	}
	r2 := newRig(t, script{text: "MAESTRO_STATUS: done", verifyOK: true})
	r2.cfg.Visual.Enabled, r2.cfg.Visual.Rounds, r2.cfg.Visual.MinScore = true, 2, 4
	if out := r2.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published || len(r2.f.prompts) != 1 {
		t.Fatalf("no pictures: outcome %+v, turns %d", out, len(r2.f.prompts))
	}
}

// A reviewer that cannot run does not block the work; the pull request
// says the review did not run.
func TestAReviewThatCannotRunStillPublishes(t *testing.T) {
	r, _ := visualRig(t, script{text: "MAESTRO_STATUS: done", verifyOK: true}, script{err: &AgentError{Category: TurnFailed}})
	if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published {
		t.Fatalf("outcome %+v", out)
	}
	if v := r.f.published.Visual; v == nil || !strings.Contains(v.Note, "did not run") {
		t.Fatalf("published review %+v", v)
	}
}
