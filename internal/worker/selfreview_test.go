package worker

import (
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/assess"
	"github.com/iandeherdt/Maestro/internal/issue"
	"github.com/iandeherdt/Maestro/internal/orchestrator"
)

const (
	readyReport = "Done.\nMAESTRO_CRITERIA: login with a valid password works | proof: test\n" +
		"MAESTRO_REVIEW: 1 | met | test: TestLogin\nMAESTRO_VERDICT: ready\nMAESTRO_STATUS: done"
	fixingReport = "MAESTRO_CRITERIA: login with a valid password works | proof: test\n" +
		"MAESTRO_REVIEW: 1 | not met | none\nMAESTRO_PROBLEM: no test for a wrong password\nMAESTRO_VERDICT: fixing\nMAESTRO_STATUS: continue"
)

func reviewRig(t *testing.T, turns ...script) *rig {
	t.Helper()
	r := newRig(t, turns...)
	r.cfg.Review.Enabled = true
	return r
}

func TestTheAgentIsAskedToJudgeItsOwnWorkAndItsReportIsCarried(t *testing.T) {
	r := reviewRig(t, script{text: readyReport, verifyOK: true})
	r.cfg.Review.Rubric = "Every endpoint is in openapi.yaml."
	out := r.run(orchestrator.Attempt{})
	if out.Kind != orchestrator.Published || len(r.f.prompts) != 1 || r.f.verifies != 1 {
		t.Fatalf("outcome %+v after %d turns and %d checks", out, len(r.f.prompts), r.f.verifies)
	}
	first := r.f.prompts[0].Prompt
	for _, want := range []string{"Judging your own work:", "MAESTRO_REVIEW: <number> | met | <evidence>",
		"MAESTRO_VERDICT: ready", "Every endpoint is in openapi.yaml."} {
		if !strings.Contains(first, want) {
			t.Fatalf("the first turn lacks %q", want)
		}
	}
	a := r.f.published.Assessment
	if a == nil || !a.Reported || !a.Done() || len(a.Criteria) != 1 || a.Judged[0].Value != "TestLogin" {
		t.Fatalf("assessment = %+v", a)
	}
}

func TestTheServiceAddsNoTurnOfItsOwn(t *testing.T) {
	// The agent judges, keeps working by its own choice, and the latest
	// report is the one carried. A report that says not met publishes
	// the same as any other: the checks decide, not the report.
	r := reviewRig(t, script{text: fixingReport}, script{text: strings.Replace(fixingReport, "continue", "done", 1), verifyOK: true})
	if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published || len(r.f.prompts) != 2 {
		t.Fatalf("outcome %+v after %d turns", out, len(r.f.prompts))
	}
	if strings.Contains(r.f.prompts[1].Prompt, "criteria") {
		t.Fatalf("the service steered the second turn:\n%s", r.f.prompts[1].Prompt)
	}
	a := r.f.published.Assessment
	if a.Verdict != assess.Fixing || a.Unmet() != 1 || len(a.Problems) != 1 {
		t.Fatalf("assessment = %+v", a)
	}
}

func TestTheOwnersCriteriaComeFromTheTicket(t *testing.T) {
	r := reviewRig(t, script{text: "MAESTRO_REVIEW: 1 | met | test: TestWrongPassword\nMAESTRO_VERDICT: ready", verifyOK: true})
	r.is.Description = "Fix it.\n\n## Acceptance criteria\n- Wrong password shows an error\n"
	r.is.ContentHash = issue.ContentHash(r.is.Title, r.is.Description)
	r.tr.Put(r.is)
	r.run(orchestrator.Attempt{})
	if !strings.Contains(r.f.prompts[0].Prompt, "<<<OWNER_CRITERIA") || !strings.Contains(r.f.prompts[0].Prompt, "1. Wrong password shows an error") {
		t.Fatalf("first turn:\n%s", r.f.prompts[0].Prompt)
	}
	a := r.f.published.Assessment
	if len(a.Criteria) != 1 || !a.Criteria[0].FromTicket || !a.Done() {
		t.Fatalf("assessment = %+v", a)
	}
}

func TestNotAskedWhenSwitchedOff(t *testing.T) {
	for name, set := range map[string]func(*rig){
		"label":   func(r *rig) { r.is.Labels = append(r.is.Labels, "Review:Off") },
		"setting": func(r *rig) { r.cfg.Review.Enabled = false },
	} {
		r := reviewRig(t, script{text: readyReport, verifyOK: true})
		set(r)
		r.tr.Put(r.is)
		if out := r.run(orchestrator.Attempt{}); out.Kind != orchestrator.Published || r.f.published.Assessment != nil {
			t.Fatalf("%s: outcome %+v", name, out)
		}
		if strings.Contains(r.f.prompts[0].Prompt, "MAESTRO_CRITERIA") {
			t.Fatalf("%s: the first turn asks for criteria", name)
		}
	}
}
