package publish

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/iandeherdt/Maestro/internal/assess"
	"github.com/iandeherdt/Maestro/internal/judge"
	"github.com/iandeherdt/Maestro/internal/tracker"
)

const (
	maxTitleRunes = 120
	footer        = "Opened by Maestro. A person reviews and merges; the service never does."
)

// clean removes control and invisible characters and caps the length.
func clean(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar {
			continue
		}
		if n >= max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// title builds the pull request title. The issue title is the board's
// text: mentions and references in it are defused.
func title(identifier, issueTitle string) string {
	t := clean(identifier+": "+issueTitle, maxTitleRunes)
	t = strings.NewReplacer("@", "@\u200b", "#", "#\u200b").Replace(t)
	return t
}

// code renders untrusted text as inline code that cannot break out.
func code(s string) string {
	// GitHub does not link mentions inside code, the break is a second layer.
	return "`" + strings.NewReplacer("`", "'", "@", "@\u200b").Replace(clean(s, 300)) + "`"
}

// Proof is what the service itself established about the work.
type Proof struct {
	VerifyCommand string
	VerifyStatus  int
	Worker        string
	Commits       int
	Files         int
	// Screenshots the service took, and what it has to say about them.
	Screenshots    []shotLink
	ScreenshotNote string
	// Assessment is the agent's report on its own work, with what the
	// service found of its evidence. Nil when self-review is off.
	Assessment *assess.Assessment
	// Visual is the independent review of the screenshots (SPEC 13.8),
	// and VisualMinScore the score it needed. Nil when none ran.
	Visual         *judge.Review
	VisualMinScore int
}

// body builds the pull request description from a fixed template. Nothing
// the agent wrote is placed outside inline code or a fenced block.
func body(closes string, flags []flagLine, p Proof, summary string) string {
	var b strings.Builder
	if closes != "" {
		b.WriteString(closes + "\n\n")
	}
	if r := p.Visual; r != nil && r.Note == "" && !r.Passed(p.VisualMinScore) {
		fmt.Fprintf(&b, "> [!WARNING]\n> **The independent visual review did not pass** (score %d of 5, %d needed, after %d review(s)). "+
			"Look at the screenshots and the review below before merging.\n\n", r.Score, p.VisualMinScore, r.Round)
	}
	b.WriteString("## Review flags\n\n")
	if len(flags) == 0 {
		b.WriteString("None.\n")
	}
	for _, f := range flags {
		b.WriteString("- **" + f.rule + "** " + f.detail)
		if f.path != "" {
			b.WriteString(": " + code(f.path))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n## Checked by the service\n\n")
	if strings.TrimSpace(p.VerifyCommand) == "" {
		b.WriteString("- No verify command is configured.\n")
	} else {
		fmt.Fprintf(&b, "- Verify command exited with status %d:\n\n", p.VerifyStatus)
		b.WriteString(indent(tracker.Fence(p.VerifyCommand)) + "\n")
	}
	fmt.Fprintf(&b, "- %d commit(s), %d file(s) changed. Diff policy and secret scan passed.\n", p.Commits, p.Files)
	if p.Worker != "" {
		b.WriteString("- Worker: " + code(p.Worker) + "\n")
	}
	if len(p.Screenshots) > 0 || p.ScreenshotNote != "" {
		b.WriteString("\n## Screenshots\n\n")
		if len(p.Screenshots) > 0 {
			b.WriteString("Taken by the service after the checks passed, from the commits in this pull request. ")
			if p.Visual != nil && p.Visual.Note == "" {
				b.WriteString("They show what the code draws; the independent visual review below judged them.\n")
			} else {
				b.WriteString("They show what the code draws; nobody has judged them yet.\n")
			}
		}
		for i, s := range p.Screenshots {
			fmt.Fprintf(&b, "\n%s\n\n![Screenshot %d](%s)\n", code(s.caption), i+1, s.url)
		}
		if p.ScreenshotNote != "" {
			if len(p.Screenshots) > 0 {
				b.WriteString("\n")
			}
			b.WriteString(p.ScreenshotNote + "\n")
		}
	}
	if p.Visual != nil {
		b.WriteString("\n## Independent visual review\n\n")
		visual(&b, p.Visual, p.VisualMinScore)
	}
	if p.Assessment != nil {
		b.WriteString("\n## Self-assessment (not verified)\n\n")
		assessment(&b, p.Assessment)
	}
	if strings.TrimSpace(summary) != "" {
		b.WriteString("\n## Agent's summary (not verified)\n\n" + tracker.Fence(summary) + "\n")
	}
	b.WriteString("\n---\n" + footer + "\n")
	return b.String()
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

type flagLine struct{ rule, path, detail string }

// assessment writes the agent's judgement of its own work. The criteria,
// the evidence and the problems are the agent's or the ticket's text and
// appear only as inline code or fenced; the rest is the service's.
func assessment(b *strings.Builder, a *assess.Assessment) {
	if !a.Reported {
		b.WriteString("The agent did not report a judgement of its own work.\n")
		if len(a.Criteria) > 0 {
			b.WriteString("\nThe ticket's acceptance criteria:\n\n")
			for _, c := range a.Criteria {
				b.WriteString("- " + code(c.Text) + "\n")
			}
		}
		return
	}
	b.WriteString("The agent judged its own work against these acceptance criteria before it finished. " +
		"Next to the evidence it cites is what the service found of it in the change and the checks' output. " +
		"It is the agent's own judgement: a guide to the change, not proof.\n\n")
	if len(a.Criteria) == 0 {
		b.WriteString("The agent stated no acceptance criteria.\n")
	}
	for i, c := range a.Criteria {
		gap := a.Gap(i)
		word := "Met"
		if gap != "" {
			word = "Not met"
		}
		b.WriteString("- **" + word + "** " + code(c.Text))
		if c.FromTicket {
			b.WriteString(" (from the ticket)")
		}
		if i < len(a.Judged) && a.Judged[i].Kind != "" {
			j := a.Judged[i]
			ev := j.Kind
			if j.Value != "" {
				ev += ": " + j.Value
			}
			b.WriteString(", evidence " + code(ev))
			if j.Note != "" {
				b.WriteString(": " + j.Note)
			}
		}
		if gap != "" {
			b.WriteString(". " + upper(gap))
		}
		b.WriteString(".\n")
	}
	switch a.Verdict {
	case "":
		b.WriteString("\nThe agent's last answer gave no verdict.\n")
	default:
		b.WriteString("\nThe agent's last verdict: " + code(a.Verdict) + ".\n")
	}
	if a.Mismatched() {
		fmt.Fprintf(b, "\nThe agent's report numbers %d criteria, more than the %d stated here, so which judgement is about which criterion "+
			"cannot be told and none is shown. It may have counted criteria from the ticket that the service did not read as such.\n",
			a.Numbered, len(a.Criteria))
	}
	if a.Unjudged() {
		b.WriteString("\nThe agent gave this verdict without a judgement for any of the criteria, " +
			"so it does not rest on them. Read the change itself.\n")
	}
	if len(a.Problems) > 0 {
		b.WriteString("\nOther problems the agent named in its last round:\n\n" + tracker.Fence(strings.Join(a.Problems, "\n")) + "\n")
	}
}

func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// visual writes the independent reviewer's judgement of the screenshots.
// The criteria are the ticket's or the operator's; the reasons and
// findings are the reviewer's. Both appear only as inline code.
func visual(b *strings.Builder, r *judge.Review, minScore int) {
	if r.Note != "" {
		b.WriteString(r.Note + "\n")
		return
	}
	verdict := "did not pass"
	if r.Passed(minScore) {
		verdict = "passed"
	}
	fmt.Fprintf(b, "A separate agent session that did not build this work looked at the screenshots above and %s: "+
		"score %d of 5 (%d needed), review %d.\n\n", verdict, r.Score, minScore, r.Round)
	judged := map[int]judge.Item{}
	for _, it := range r.Items {
		judged[it.N] = it
	}
	for i, c := range r.Criteria {
		it, ok := judged[i+1]
		mark := "not judged"
		if ok && it.Pass {
			mark = "pass"
		} else if ok {
			mark = "**fail**"
		}
		fmt.Fprintf(b, "%d. %s: %s", i+1, code(c), mark)
		if ok && it.Reason != "" {
			b.WriteString(" — " + code(it.Reason))
		}
		b.WriteString("\n")
	}
	if len(r.Findings) > 0 {
		b.WriteString("\nOther findings:\n\n")
		for _, f := range r.Findings {
			b.WriteString("- " + code(f) + "\n")
		}
	}
}
