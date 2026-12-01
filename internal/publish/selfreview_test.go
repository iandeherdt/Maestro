package publish

import (
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/assess"
	"github.com/iandeherdt/Maestro/internal/worker"
)

func reported(report string) *assess.Assessment {
	a := &assess.Assessment{Criteria: []assess.Criterion{
		{Text: "an empty cart returns 400", Proof: "test", FromTicket: true},
		{Text: "the handler is in handler.go", Proof: "test"},
	}}
	a.Read(report)
	return a
}

func TestTheAgentsReportIsShownWithWhatTheServiceFound(t *testing.T) {
	l := newLab(t)
	l.change("cart_test.go", "package cart\n\nfunc TestEmptyCart(t *testing.T) {}\n")
	v := worker.VerifyResult{Passed: true, OutputTail: "ok cart", Assessment: reported(
		"MAESTRO_REVIEW: 1 | met | test: TestEmptyCart\nMAESTRO_REVIEW: 2 | met | file: cart_test.go:3\n" +
			"MAESTRO_PROBLEM: a `problem` @team\nMAESTRO_VERDICT: ready")}
	if _, rej, err := l.pub.Publish(ctx, l.is, l.ws, v); err != nil || rej != nil {
		t.Fatalf("%+v %v", rej, err)
	}
	text := l.hub.bodies[len(l.hub.bodies)-1]["body"].(string)
	for _, want := range []string{"## Self-assessment (not verified)", "before it finished",
		"- **Met** `an empty cart returns 400` (from the ticket), evidence `test: TestEmptyCart`: in the code this change adds.",
		"- **Met** `the handler is in handler.go`, evidence `file: cart_test.go:3`: the file is part of this change.",
		"The agent's last verdict: `ready`.", "Other problems the agent named"} {
		if !strings.Contains(text, want) {
			t.Errorf("body lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "@team") {
		t.Errorf("body:\n%s", text)
	}
}

func TestANegativeReportChangesNothingButTheText(t *testing.T) {
	l := newLab(t)
	l.cfg.Publish.DraftUntilGreen = false
	l.change("cart.go", "package cart\n")
	v := worker.VerifyResult{Passed: true, Assessment: reported(
		"MAESTRO_REVIEW: 1 | met | test: TestNowhere\nMAESTRO_REVIEW: 2 | not met | none\nMAESTRO_VERDICT: fixing")}
	rec, _, err := l.pub.Publish(ctx, l.is, l.ws, v)
	if err != nil {
		t.Fatal(err)
	}
	created := l.hub.bodies[len(l.hub.bodies)-1]
	if created["draft"] != false || len(rec.Flags) != 0 {
		t.Fatalf("the report acted as a gate: draft %v, flags %q", created["draft"], rec.Flags)
	}
	text := created["body"].(string)
	for _, want := range []string{
		"- **Not met** `an empty cart returns 400` (from the ticket), evidence `test: TestNowhere`: not in the code this change adds, the repository or the output of the checks. The cited evidence was not found",
		"- **Not met** `the handler is in handler.go`, evidence `none`. Judged not met."} {
		if !strings.Contains(text, want) {
			t.Errorf("body lacks %q:\n%s", want, text)
		}
	}
}

func TestNoReportIsSaid(t *testing.T) {
	text := body("", nil, Proof{Assessment: &assess.Assessment{Criteria: []assess.Criterion{{Text: "x works", FromTicket: true}}}}, "")
	if !strings.Contains(text, "The agent did not report a judgement of its own work.") || !strings.Contains(text, "- `x works`") {
		t.Fatalf("body:\n%s", text)
	}
	if strings.Contains(body("", nil, Proof{}, ""), "Self-assessment") {
		t.Fatal("a section without self-review")
	}
}

func TestAReadyVerdictWithoutJudgementsIsFlagged(t *testing.T) {
	text := body("", nil, Proof{Assessment: reported("MAESTRO_VERDICT: ready")}, "")
	for _, want := range []string{"No judgement was given.", "The agent's last verdict: `ready`.",
		"without a judgement for any of the criteria"} {
		if !strings.Contains(text, want) {
			t.Errorf("body lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(body("", nil, Proof{Assessment: reported("MAESTRO_REVIEW: 1 | met | none\nMAESTRO_VERDICT: ready")}, ""),
		"without a judgement") {
		t.Error("a judged report is flagged")
	}
}

func TestAMisnumberedReportIsNotPaired(t *testing.T) {
	text := body("", nil, Proof{Assessment: reported(
		"MAESTRO_REVIEW: 1 | met | none\nMAESTRO_REVIEW: 2 | met | none\nMAESTRO_REVIEW: 3 | met | test: TestX\nMAESTRO_VERDICT: ready")}, "")
	for _, want := range []string{"Its judgement could not be matched to it.", "numbers 3 criteria, more than the 2 stated here"} {
		if !strings.Contains(text, want) {
			t.Errorf("body lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "evidence `test: TestX`") || strings.Contains(text, "without a judgement") {
		t.Errorf("body:\n%s", text)
	}
}

func TestATestThatWasThereBeforeIsFound(t *testing.T) {
	l := newLab(t)
	l.change("cart_test.go", "package cart\n\nfunc TestEmptyCart(t *testing.T) {}\n")
	v := worker.VerifyResult{Passed: true, Assessment: reported(
		"MAESTRO_REVIEW: 1 | met | test: CartSuite.TestEmptyCart\nMAESTRO_REVIEW: 2 | met | test: hello\nMAESTRO_VERDICT: ready")}
	if _, rej, err := l.pub.Publish(ctx, l.is, l.ws, v); err != nil || rej != nil {
		t.Fatalf("%+v %v", rej, err)
	}
	text := l.hub.bodies[len(l.hub.bodies)-1]["body"].(string)
	for _, want := range []string{"evidence `test: CartSuite.TestEmptyCart`: in the code this change adds.",
		"evidence `test: hello`: in the repository, not changed by this change."} {
		if !strings.Contains(text, want) {
			t.Errorf("body lacks %q:\n%s", want, text)
		}
	}
}
