package config

import (
	"strings"
	"testing"
)

func TestSelfReviewIsOnByDefault(t *testing.T) {
	c := mustBuild(t, minimal)
	if !c.Review.Enabled || c.Review.MaxRounds != 2 || c.Review.Rubric != "" {
		t.Fatalf("review %+v", c.Review)
	}
	c = mustBuild(t, with("", "", "review:\n  enabled: false\n  max_rounds: 3\n  rubric: |\n    Every endpoint is in openapi.yaml.\n"))
	if c.Review.Enabled || c.Review.MaxRounds != 3 || c.Review.Rubric != "Every endpoint is in openapi.yaml." {
		t.Fatalf("review %+v", c.Review)
	}
}

func TestSelfReviewSettingsThatAreRefused(t *testing.T) {
	for name, c := range map[string]struct{ front, want string }{
		"no rounds":   {with("", "", "review:\n  max_rounds: 0\n"), "review.max_rounds"},
		"many rounds": {with("", "", "review:\n  max_rounds: 6\n"), "review.max_rounds"},
		"long rubric": {with("", "", "review:\n  rubric: "+strings.Repeat("x", MaxRubricBytes+1)+"\n"), "review.rubric"},
		"unknown key": {with("", "", "review:\n  model: haiku\n"), "model"},
	} {
		_, err := build(t, c.front, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
