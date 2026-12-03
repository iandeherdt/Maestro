// Package judge is the independent visual review of the work (SPEC 13.8):
// a fresh agent session that did not build the work looks at the service's
// own screenshots of it and judges them against the ticket, criterion by
// criterion, with a score. Unlike the self-review of SPEC 13.7, its verdict
// is acted on: a failing review goes back to the building agent as
// feedback, and a pull request that still fails says so at its top.
//
// Everything the reviewer writes is untrusted text: it looked at pictures
// drawn by the repository's code. It is parsed into a narrow shape, cleaned
// and capped, and shown to people only fenced or as inline code.
package judge

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/iandeherdt/Maestro/internal/assess"
)

const (
	// MaxFindings is how many findings of one review are kept.
	MaxFindings = 10
	// MaxScore is the top of the score scale; 1 is the bottom.
	MaxScore = 5
)

// Verdicts of a review.
const (
	Pass = "pass"
	Fail = "fail"
)

// Item is the reviewer's judgement of one criterion.
type Item struct {
	// N numbers the criterion from 1, as the review prompt listed them.
	N      int
	Pass   bool
	Reason string
}

// Review is one independent review of the pictures.
type Review struct {
	Items    []Item
	Findings []string
	// Score is 1 to MaxScore, 0 when the reviewer gave none.
	Score int
	// Verdict is Pass or Fail as the reviewer said, empty when it said
	// neither.
	Verdict string
	// Round is which review of the attempt this was, from 1.
	Round int
	// Criteria are the criteria the review was asked about, in order.
	Criteria []string
	// Note is the service's own words about the review, such as why it
	// could not run.
	Note string
}

// line matches one report line of keyword, allowing the Markdown dressing
// agents add (a list item, a quote, inline code or bold around it).
func line(keyword string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^[ \t]*(?:(?:[-*+>]|\d{1,3}[.)])[ \t]+)?[` + "`" + `*_]*` + keyword +
		`[` + "`" + `*_]*:[` + "`" + `*_ \t]*(.*?)[` + "`" + `* \t]*\r?$`)
}

var (
	itemRE     = line("MAESTRO_VISUAL")
	findingRE  = line("MAESTRO_VISUAL_FINDING")
	scoreRE    = line("MAESTRO_VISUAL_SCORE")
	verdictRE  = line("MAESTRO_VISUAL_VERDICT")
	numRE      = regexp.MustCompile(`^\D{0,12}?(\d{1,3})\D{0,2}$`)
	scoreNumRE = regexp.MustCompile(`^(\d)(?:\s*/\s*5)?\b`)
)

// Parse reads the reviewer's final message. criteria are the ones the
// review prompt listed, so items can be matched to them; an item numbered
// outside them is dropped.
func Parse(text string, criteria []string) Review {
	r := Review{Criteria: criteria}
	seen := map[int]bool{}
	for _, m := range itemRE.FindAllStringSubmatch(text, -1) {
		parts := strings.SplitN(m[1], "|", 3)
		if len(parts) < 2 {
			continue
		}
		nm := numRE.FindStringSubmatch(strings.TrimSpace(parts[0]))
		if nm == nil {
			continue
		}
		n, _ := strconv.Atoi(nm[1])
		if n < 1 || n > len(criteria) || seen[n] {
			continue
		}
		var pass bool
		switch strings.ToLower(strings.Trim(strings.TrimSpace(parts[1]), "*_`")) {
		case Pass:
			pass = true
		case Fail:
			pass = false
		default:
			continue
		}
		reason := ""
		if len(parts) == 3 {
			reason = assess.Clean(parts[2])
		}
		seen[n] = true
		r.Items = append(r.Items, Item{N: n, Pass: pass, Reason: reason})
	}
	for _, m := range findingRE.FindAllStringSubmatch(text, -1) {
		if f := assess.Clean(m[1]); f != "" && len(r.Findings) < MaxFindings {
			r.Findings = append(r.Findings, f)
		}
	}
	if ms := scoreRE.FindAllStringSubmatch(text, -1); len(ms) > 0 {
		if sm := scoreNumRE.FindStringSubmatch(strings.TrimSpace(ms[len(ms)-1][1])); sm != nil {
			if s, _ := strconv.Atoi(sm[1]); s >= 1 && s <= MaxScore {
				r.Score = s
			}
		}
	}
	if ms := verdictRE.FindAllStringSubmatch(text, -1); len(ms) > 0 {
		switch v := strings.ToLower(strings.Fields(ms[len(ms)-1][1] + " x")[0]); v {
		case Pass, Fail:
			r.Verdict = v
		}
	}
	return r
}

// Passed reports whether the review passes at minScore: the reviewer said
// pass, gave a score of at least minScore, and failed no criterion. A
// review that judged nothing, or gave no verdict or no score, does not
// pass: silence is not approval.
func (r Review) Passed(minScore int) bool {
	if r.Verdict != Pass || r.Score < minScore || r.Score == 0 {
		return false
	}
	if len(r.Criteria) > 0 && len(r.Items) == 0 {
		return false
	}
	for _, it := range r.Items {
		if !it.Pass {
			return false
		}
	}
	return true
}

// Failed lists the criteria the reviewer failed, with its reasons, for the
// building agent and the pull request.
func (r Review) Failed() []Item {
	var out []Item
	for _, it := range r.Items {
		if !it.Pass {
			out = append(out, it)
		}
	}
	return out
}

// Criterion is the text of criterion n (from 1), or empty.
func (r Review) Criterion(n int) string {
	if n < 1 || n > len(r.Criteria) {
		return ""
	}
	return r.Criteria[n-1]
}

// DefaultCriteria are judged when the ticket states none: the reviewer
// still has to say whether the pictures show what the ticket asks for,
// and whether it looks finished.
var DefaultCriteria = []string{
	"The pictures show what the ticket asks for, visibly changed as the ticket describes.",
	"It looks finished and of the quality the ticket asks for: no placeholder shapes, visible seams, clipping, holes, stretched or missing parts, or broken layout.",
}

// Criteria are the criteria a review judges: the owner's from the ticket,
// or DefaultCriteria when it has none, then the rubric's own lines.
func Criteria(owner []assess.Criterion, rubric string) []string {
	var out []string
	for _, c := range owner {
		out = append(out, c.Text)
	}
	if len(out) == 0 {
		out = append(out, DefaultCriteria...)
	}
	for _, l := range strings.Split(rubric, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "-*+"))
		if l != "" && len(out) < assess.MaxCriteria {
			out = append(out, assess.Clean(l))
		}
	}
	if len(out) > assess.MaxCriteria {
		out = out[:assess.MaxCriteria]
	}
	return out
}
