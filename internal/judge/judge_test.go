package judge

import (
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/assess"
)

var crit = []string{"fingers are separate with visible joints", "the glove reads as different from the sleeve"}

func TestParseAReview(t *testing.T) {
	text := "I opened both pictures.\n" +
		"- `MAESTRO_VISUAL: 1 | fail | the fingers are smooth tubes with no knuckles`\n" +
		"**MAESTRO_VISUAL**: 2 | PASS | black glove, olive sleeve\n" +
		"MAESTRO_VISUAL: 2 | fail | a second line for the same criterion is ignored\n" +
		"MAESTRO_VISUAL: 7 | pass | out of range\n" +
		"MAESTRO_VISUAL: 1 | maybe | not a verdict\n" +
		"MAESTRO_VISUAL_FINDING: the thumb clips into the grip\n" +
		"MAESTRO_VISUAL_SCORE: 2/5\n" +
		"MAESTRO_VISUAL_VERDICT: fail\n" +
		"the reviewer said MAESTRO_VISUAL_VERDICT: pass in prose, which is not a line\n"
	r := Parse(text, crit)
	if len(r.Items) != 2 || r.Items[0].N != 1 || r.Items[0].Pass || !r.Items[1].Pass || r.Items[1].Reason != "black glove, olive sleeve" {
		t.Fatalf("items %+v", r.Items)
	}
	if r.Score != 2 || r.Verdict != Fail || len(r.Findings) != 1 {
		t.Fatalf("review %+v", r)
	}
	if r.Passed(4) || len(r.Failed()) != 1 || r.Criterion(1) != crit[0] {
		t.Fatalf("passed or failed wrong: %+v", r)
	}
}

func TestPassingNeedsEverything(t *testing.T) {
	ok := "MAESTRO_VISUAL: 1 | pass | yes\nMAESTRO_VISUAL: 2 | pass | yes\nMAESTRO_VISUAL_SCORE: 4\nMAESTRO_VISUAL_VERDICT: pass\n"
	if r := Parse(ok, crit); !r.Passed(4) || r.Passed(5) {
		t.Fatalf("pass at 4 and not at 5: %+v", r)
	}
	for name, text := range map[string]string{
		"no verdict":   strings.Replace(ok, "MAESTRO_VISUAL_VERDICT: pass\n", "", 1),
		"no score":     strings.Replace(ok, "MAESTRO_VISUAL_SCORE: 4\n", "", 1),
		"bad score":    strings.Replace(ok, "SCORE: 4", "SCORE: 9", 1),
		"nothing":      "Looks great!",
		"a failed one": strings.Replace(ok, "2 | pass", "2 | fail", 1),
		"no items":     "MAESTRO_VISUAL_SCORE: 5\nMAESTRO_VISUAL_VERDICT: pass\n",
	} {
		if Parse(text, crit).Passed(4) {
			t.Errorf("%s passed", name)
		}
	}
}

func TestCriteria(t *testing.T) {
	if got := Criteria(nil, ""); len(got) != len(DefaultCriteria) {
		t.Fatalf("defaults %q", got)
	}
	got := Criteria([]assess.Criterion{{Text: "a"}}, "- b\n\n* c\n")
	if strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("got %q", got)
	}
	var many []assess.Criterion
	for i := 0; i < 20; i++ {
		many = append(many, assess.Criterion{Text: "x"})
	}
	if got := Criteria(many, "y"); len(got) != assess.MaxCriteria {
		t.Fatalf("%d criteria", len(got))
	}
}
