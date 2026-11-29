package publish

import (
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/assess"
	"github.com/iandeherdt/Maestro/internal/worker"
)

func judged(answer string) *assess.Assessment {
	a := &assess.Assessment{Criteria: []assess.Criterion{
		{Text: "an empty cart returns 400", Proof: "test", FromTicket: true},
		{Text: "the handler is in handler.go", Proof: "test"},
	}}
	a.StartRound()
	a.Read(answer)
	return a
}

func TestSelfAssessmentIsShownAndItsEvidenceChecked(t *testing.T) {
	l := newLab(t)
	l.cfg.Publish.DraftUntilGreen = false
	l.change("cart_test.go", "package cart\n\nfunc TestEmptyCart(t *testing.T) {}\n")
	v := worker.VerifyResult{Passed: true, OutputTail: "ok cart", Assessment: judged(
		"MAESTRO_REVIEW: 1 | met | test: TestEmptyCart\nMAESTRO_REVIEW: 2 | met | file: cart_test.go:3\n" +
			"MAESTRO_PROBLEM: a `problem` @team\nMAESTRO_VERDICT: ready")}
	rec, rej, err := l.pub.Publish(ctx, l.is, l.ws, v)
	if err != nil || rej != nil {
		t.Fatalf("%+v %v", rej, err)
	}
	created := l.hub.bodies[len(l.hub.bodies)-1]
	if rec.KeepDraft || created["draft"] != false {
		t.Fatalf("work the agent called done is a draft: %v %v", rec.KeepDraft, created["draft"])
	}
	text := created["body"].(string)
	for _, want := range []string{"## Self-assessment (not verified)", "in 1 self-review round.",
		"- **Met** `an empty cart returns 400` (from the ticket), evidence `test: TestEmptyCart`: in the code this change adds.",
		"- **Met** `the handler is in handler.go`, evidence `file: cart_test.go:3`: the file is part of this change.",
		"The agent's last verdict: `ready`.", "Other problems the agent named"} {
		if !strings.Contains(text, want) {
			t.Errorf("body lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "@team") || strings.Contains(text, "**Self-review**") {
		t.Errorf("body:\n%s", text)
	}
}

func TestWorkTheAgentDidNotCallDoneStaysADraft(t *testing.T) {
	l := newLab(t)
	l.cfg.Publish.DraftUntilGreen = false
	l.change("cart.go", "package cart\n")
	v := worker.VerifyResult{Passed: true, Assessment: judged(
		"MAESTRO_REVIEW: 1 | met | test: TestNowhere\nMAESTRO_REVIEW: 2 | not met | none\nMAESTRO_VERDICT: fixing")}
	rec, _, err := l.pub.Publish(ctx, l.is, l.ws, v)
	if err != nil {
		t.Fatal(err)
	}
	created := l.hub.bodies[len(l.hub.bodies)-1]
	if !rec.KeepDraft || created["draft"] != true {
		t.Fatalf("keep draft %v, draft %v", rec.KeepDraft, created["draft"])
	}
	if len(rec.Flags) != 1 || !strings.HasPrefix(rec.Flags[0], "Self-review 2 of 2 acceptance criteria") {
		t.Errorf("flags %q", rec.Flags)
	}
	text := created["body"].(string)
	for _, want := range []string{"**Self-review** 2 of 2 acceptance criteria do not count as met",
		"- **Not met** `an empty cart returns 400` (from the ticket), evidence `test: TestNowhere`: not in the code this change adds or in the output of the checks. The cited evidence was not found",
		"- **Not met** `the handler is in handler.go`, evidence `none`. Judged not met."} {
		if !strings.Contains(text, want) {
			t.Errorf("body lacks %q:\n%s", want, text)
		}
	}
}

func TestSkippedSelfReviewIsSaidButKeepsNoDraft(t *testing.T) {
	text := body("", nil, Proof{Assessment: &assess.Assessment{Skipped: "no turns were left for it"}}, "")
	if !strings.Contains(text, "The agent did not judge its own work: no turns were left for it.") {
		t.Fatalf("body:\n%s", text)
	}
	if strings.Contains(body("", nil, Proof{}, ""), "Self-assessment") {
		t.Fatal("a section without self-review")
	}
}
