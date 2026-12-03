package publish

import (
	"strings"
	"testing"

	"github.com/iandeherdt/Maestro/internal/judge"
)

func TestTheVisualReviewIsOnThePullRequest(t *testing.T) {
	crit := []string{"fingers have joints", "glove reads as leather"}
	failed := judge.Parse("MAESTRO_VISUAL: 1 | fail | tubes `@here`\nMAESTRO_VISUAL_SCORE: 2\nMAESTRO_VISUAL_VERDICT: fail", crit)
	failed.Round = 2
	text := body("", nil, Proof{Visual: &failed, VisualMinScore: 4}, "")
	for _, want := range []string{"> [!WARNING]", "did not pass** (score 2 of 5, 4 needed, after 2 review(s))",
		"## Independent visual review", "1. `fingers have joints`: **fail**", "2. `glove reads as leather`: not judged"} {
		if !strings.Contains(text, want) {
			t.Fatalf("lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "@here") {
		t.Fatalf("a mention got through:\n%s", text)
	}
	passed := judge.Parse("MAESTRO_VISUAL: 1 | pass | ok\nMAESTRO_VISUAL: 2 | pass | ok\nMAESTRO_VISUAL_SCORE: 5\nMAESTRO_VISUAL_VERDICT: pass", crit)
	text = body("", nil, Proof{Visual: &passed, VisualMinScore: 4}, "")
	if strings.Contains(text, "WARNING") || !strings.Contains(text, "and passed: score 5 of 5") {
		t.Fatalf("passing review:\n%s", text)
	}
	if strings.Contains(body("", nil, Proof{}, ""), "visual review") {
		t.Fatal("a review that did not run is shown")
	}
	skipped := judge.Review{Note: "The visual review did not run: x."}
	if text := body("", nil, Proof{Visual: &skipped, VisualMinScore: 4}, ""); strings.Contains(text, "WARNING") || !strings.Contains(text, "did not run: x.") {
		t.Fatalf("skipped review:\n%s", text)
	}
}
