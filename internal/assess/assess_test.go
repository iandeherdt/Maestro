package assess

import (
	"strings"
	"testing"
)

func TestParseCriteria(t *testing.T) {
	text := "Plan first.\n" +
		"MAESTRO_CRITERIA: an empty cart returns 400 with a message | proof: test\n" +
		"  MAESTRO_CRITERIA: the pricing page shows the yearly price | proof: Screenshot\r\n" +
		"MAESTRO_CRITERIA: the README mentions the flag\n" +
		"MAESTRO_CRITERIA: odd proof | proof: vibes\n" +
		"MAESTRO_CRITERIA:   \n" +
		"not a MAESTRO_CRITERIA: line in prose\n"
	got := ParseCriteria(text)
	want := []Criterion{
		{Text: "an empty cart returns 400 with a message", Proof: "test"},
		{Text: "the pricing page shows the yearly price", Proof: "screenshot"},
		{Text: "the README mentions the flag"},
		{Text: "odd proof"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("criterion %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCleanCapsAndStrips(t *testing.T) {
	got := Clean("  a\u202eb\x07  c\t\td  " + strings.Repeat("x", 300))
	if !strings.HasPrefix(got, "ab c d x") || len([]rune(got)) != maxText {
		t.Fatalf("clean = %q (%d runes)", got, len([]rune(got)))
	}
}

func TestTicketCriteria(t *testing.T) {
	desc := "Make checkout work.\n\n## Acceptance criteria\n\n- [ ] Empty cart shows a message\n" +
		"* Totals include VAT\n1. Works offline\n\nSome prose ends the list.\n- not a criterion\n\n" +
		"**Definition of done**\n- Docs updated\n## Notes\n- not this either\n"
	got := TicketCriteria(desc)
	var texts []string
	for _, c := range got {
		if !c.FromTicket {
			t.Fatalf("%+v is not marked as the owner's", c)
		}
		texts = append(texts, c.Text)
	}
	if strings.Join(texts, "|") != "Empty cart shows a message|Totals include VAT|Works offline|Docs updated" {
		t.Fatalf("criteria = %q", texts)
	}
	if len(TicketCriteria("Just do it.\n- a list without a heading\n")) != 0 {
		t.Fatal("a list without a criteria heading was read")
	}
}

func TestMergeKeepsEveryCriterion(t *testing.T) {
	owner := []Criterion{{Text: "Totals include VAT", FromTicket: true}}
	got := Merge(owner, []Criterion{{Text: "totals  include vat", Proof: "test"}, {Text: "New one", Proof: "none"}})
	if len(got) != 2 || got[0].Proof != "test" || !got[0].FromTicket || got[1].Text != "New one" {
		t.Fatalf("merged = %+v", got)
	}
	// A later statement without the owner's criterion does not drop it.
	got = Merge(got, []Criterion{{Text: "Something else"}})
	if len(got) != 3 || got[0].Text != "Totals include VAT" {
		t.Fatalf("merged = %+v", got)
	}
	many := make([]Criterion, 30)
	for i := range many {
		many[i] = Criterion{Text: strings.Repeat("c", i+1)}
	}
	if n := len(Merge(nil, many)); n != MaxCriteria {
		t.Fatalf("kept %d criteria", n)
	}
}

func assessment() *Assessment {
	return &Assessment{Criteria: []Criterion{
		{Text: "empty cart returns 400", Proof: "test"},
		{Text: "pricing shows yearly price", Proof: "screenshot"},
		{Text: "wording fixed", Proof: "none"},
		{Text: "handler is documented", Proof: "test"},
	}}
}

func TestReadAndGaps(t *testing.T) {
	a := assessment()
	a.Read("no report here\nMAESTRO_STATUS: done")
	if a.Reported || a.Judged != nil {
		t.Fatalf("a message without a report was read: %+v", a)
	}
	a.Read("Reviewed.\n" +
		"MAESTRO_REVIEW: 1 | met | test: TestEmptyCart\n" +
		"MAESTRO_REVIEW: #2 | Met | screenshot: /pricing\n" +
		"MAESTRO_REVIEW: 3 | met | none\n" +
		"MAESTRO_REVIEW: 4 | met | none\n" +
		"MAESTRO_REVIEW: 9 | met | test: TestOutOfRange\n" +
		"MAESTRO_REVIEW: 2 | maybe | none\n" +
		"MAESTRO_PROBLEM: the error message is not translated\n" +
		"MAESTRO_VERDICT: ready\n")
	if !a.Reported || a.Verdict != Ready || len(a.Problems) != 1 {
		t.Fatalf("assessment = %+v", a)
	}
	if j := a.Judged[0]; !j.Met || j.Kind != "test" || j.Value != "TestEmptyCart" {
		t.Fatalf("judgement 1 = %+v", j)
	}
	gaps := a.Gaps()
	if len(gaps) != 1 || gaps[0] != "criterion 4: judged met without evidence" {
		t.Fatalf("gaps = %q", gaps)
	}
	if a.Done() {
		t.Fatal("a criterion met without evidence counts as done")
	}

	// A later report replaces the earlier one as a whole.
	a.Read("MAESTRO_REVIEW: 1 | not met | none\nMAESTRO_VERDICT: fixing")
	if a.Verdict != Fixing || len(a.Problems) != 0 {
		t.Fatalf("assessment = %+v", a)
	}
	if gaps := a.Gaps(); len(gaps) != 4 || gaps[0] != "criterion 1: judged not met" || gaps[1] != "criterion 2: no judgement was given" {
		t.Fatalf("gaps = %q", gaps)
	}
}

func TestDoneNeedsReadyAndEveryCriterion(t *testing.T) {
	a := assessment()
	all := "MAESTRO_REVIEW: 1 | met | test: TestEmptyCart\nMAESTRO_REVIEW: 2 | met | screenshot: /pricing\n" +
		"MAESTRO_REVIEW: 3 | met | none\nMAESTRO_REVIEW: 4 | met | file: docs/api.md:12\n"
	a.Read(all + "MAESTRO_VERDICT: fixing")
	if a.Done() {
		t.Fatal("a fixing verdict counts as done")
	}
	a.Read(all + "MAESTRO_VERDICT: ready")
	if !a.Done() {
		t.Fatalf("gaps = %q", a.Gaps())
	}
	if (&Assessment{Verdict: Ready}).Done() {
		t.Fatal("no criteria at all counts as done")
	}
}

func TestConfirm(t *testing.T) {
	a := assessment()
	a.Read("MAESTRO_REVIEW: 1 | met | test: TestEmptyCart (cart_test.go)\n" +
		"MAESTRO_REVIEW: 2 | met | screenshot: /pricing\n" +
		"MAESTRO_REVIEW: 3 | met | none\n" +
		"MAESTRO_REVIEW: 4 | met | file: ./internal/cart/handler.go:40\n" +
		"MAESTRO_VERDICT: ready")
	a.Confirm(Evidence{
		VerifyOutput: "ok  \tcart\t0.2s",
		Added:        []string{"func TestEmptyCart(t *testing.T) {"},
		Paths:        []string{"internal/cart/cart.go"},
		Shots:        []string{"/pricing", "index.html"},
	})
	if j := a.Judged[0]; j.Check != Found || j.Note != "in the code this change adds" {
		t.Fatalf("test = %+v", j)
	}
	if j := a.Judged[1]; j.Check != Found {
		t.Fatalf("screenshot = %+v", j)
	}
	if j := a.Judged[3]; j.Check != Missing {
		t.Fatalf("file = %+v", j)
	}
	if gaps := a.Gaps(); len(gaps) != 1 || !strings.HasPrefix(gaps[0], "criterion 4: the cited evidence was not found") {
		t.Fatalf("gaps = %q", gaps)
	}

	b := assessment()
	b.Read("MAESTRO_REVIEW: 1 | met | test: Te\nMAESTRO_REVIEW: 2 | met | screenshot: /about\nMAESTRO_REVIEW: 4 | met | test: TestDocs")
	b.Confirm(Evidence{VerifyOutput: "--- PASS: TestDocs (0.00s)"})
	if b.Judged[0].Check != Missing || b.Judged[1].Check != NotChecked || b.Judged[3].Check != Found ||
		b.Judged[3].Note != "named in the output of the checks" {
		t.Fatalf("judged = %+v", b.Judged)
	}
}

func TestHasReport(t *testing.T) {
	if HasReport("MAESTRO_STATUS: done") || !HasReport("x\nMAESTRO_VERDICT: Ready\n") || !HasReport("MAESTRO_REVIEW: 1 | met | none") {
		t.Fatal("HasReport")
	}
}
