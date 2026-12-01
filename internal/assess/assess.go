// Package assess is the building agent's judgement of its own work (SPEC
// 13.7): the acceptance criteria it works to, the self-assessment it
// reports in its final message, and what the service found of the evidence
// it cites. The agent judges; the service only reads and shows the report.
//
// Everything here except the service's own check words comes from the
// agent or from the ticket, and is untrusted text. It is parsed into a
// narrow shape, cleaned and capped, and shown to people only fenced or as
// inline code.
package assess

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Kinds of proof a criterion asks for, and of evidence the agent cites.
const (
	ProofTest       = "test"
	ProofScreenshot = "screenshot"
	ProofVideo      = "video"
	ProofFile       = "file"
	ProofNone       = "none"
)

// Verdicts of a self-assessment.
const (
	Ready  = "ready"
	Fixing = "fixing"
)

const (
	// MaxCriteria is how many criteria one ticket keeps, the owner's and
	// the agent's together.
	MaxCriteria = 12
	// MaxProblems is how many other problems of one report are kept.
	MaxProblems = 10
	// maxText caps one criterion, piece of evidence or problem, in runes.
	maxText = 200
	// minTestName is the shortest test name that is looked for. Shorter
	// ones would be found anywhere.
	minTestName = 3
)

// Criterion is one thing that has to be true for the ticket to be done.
type Criterion struct {
	Text string
	// Proof is the kind of proof the criterion asks for: test,
	// screenshot, video or none. Empty: not said.
	Proof string
	// FromTicket is true for a criterion the owner wrote on the ticket.
	// Those cannot be dropped by the agent.
	FromTicket bool
}

// Evidence check results, in the service's terms.
const (
	// NotChecked: the service has not looked, or cannot look at this
	// kind of evidence.
	NotChecked = iota
	// Found: the service found what the agent cites.
	Found
	// Missing: the service looked and did not find it.
	Missing
)

// Judgement is the agent's answer for one criterion, and what the service
// found of the evidence.
type Judgement struct {
	// Answered is false when the agent gave no line for this criterion.
	Answered bool
	Met      bool
	// Kind and Value are the evidence: Kind is test, file, screenshot,
	// video or none.
	Kind, Value string
	// Check is what the service found, and Note says it in the service's
	// own words. Both are set by Confirm.
	Check int
	Note  string
}

// Assessment is the agent's latest judgement of its work.
type Assessment struct {
	Criteria []Criterion
	// Judged is parallel to Criteria.
	Judged []Judgement
	// Problems are other problems the agent named in its latest report.
	Problems []string
	// Verdict is ready, fixing, or empty when the report had none.
	Verdict string
	// Reported is true once the agent gave a self-assessment.
	Reported bool
	// Numbered is the highest criterion number the latest review lines
	// gave. When it is above the number of criteria, the agent counted
	// criteria the service does not know, so its lines cannot be matched
	// to the criteria and none is taken.
	Numbered int
}

// Mismatched reports whether the agent's review lines number more
// criteria than were stated, so that they cannot be matched to them.
func (a *Assessment) Mismatched() bool { return a.Numbered > len(a.Criteria) }

// reportLine matches one report line of the given keyword. Agents often
// dress the lines up as Markdown: a list item, a quote, inline code or
// bold around the keyword. That dressing is allowed and left out of the
// captured text; prose that merely mentions the keyword is not a line.
func reportLine(keyword string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^[ \t]*(?:(?:[-*+>]|\d{1,3}[.)])[ \t]+)?[` + "`" + `*_]*` + keyword +
		`[` + "`" + `*_]*:[` + "`" + `*_ \t]*(.*?)[` + "`" + `* \t]*\r?$`)
}

var (
	criteriaRE = reportLine("MAESTRO_CRITERIA")
	reviewRE   = reportLine("MAESTRO_REVIEW")
	problemRE  = reportLine("MAESTRO_PROBLEM")
	verdictRE  = regexp.MustCompile(`(?mi)^[ \t]*(?:(?:[-*+>]|\d{1,3}[.)])[ \t]+)?[` + "`" + `*_]*MAESTRO_VERDICT[` + "`" + `*_]*:[` + "`" + `*_ \t]*(ready|fixing)\b`)
	numberRE   = regexp.MustCompile(`^\D{0,12}?(\d{1,3})\D{0,2}$`)
	proofRE    = regexp.MustCompile(`(?i)\|\s*proof\s*:\s*([a-z]+)\s*$`)
	evidenceRE = regexp.MustCompile(`(?i)^(test|file|screenshot|video|none)\s*(?::\s*(.*))?$`)
	headingRE  = regexp.MustCompile(`(?i)^\s{0,3}(?:#{1,6}\s*)?[*_]*(?:acceptance criteria|acceptance|criteria|success criteria|definition of done|done when)\s*:?[*_]*\s*:?\s*$`)
	anyHeadRE  = regexp.MustCompile(`^\s{0,3}#{1,6}\s`)
	itemRE     = regexp.MustCompile(`^\s*(?:[-*+]|\d{1,3}[.)])\s+(?:\[[ xX]\]\s+)?(.+?)\s*$`)
)

// Clean removes control and invisible characters, joins white space and
// caps the length.
func Clean(s string) string {
	var b strings.Builder
	n, space := 0, false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar:
			continue
		}
		if n >= maxText {
			break
		}
		if space {
			b.WriteByte(' ')
			n++
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func proofKind(s string) string {
	switch k := strings.ToLower(s); k {
	case ProofTest, ProofScreenshot, ProofVideo, ProofNone:
		return k
	}
	return ""
}

// ParseCriteria reads the "MAESTRO_CRITERIA: <text> | proof: <kind>" lines
// of an agent's message.
func ParseCriteria(text string) []Criterion {
	var out []Criterion
	for _, m := range criteriaRE.FindAllStringSubmatch(text, -1) {
		line, proof := m[1], ""
		if p := proofRE.FindStringSubmatchIndex(line); p != nil {
			proof = proofKind(line[p[2]:p[3]])
			line = line[:p[0]]
		}
		if t := Clean(line); t != "" {
			out = append(out, Criterion{Text: t, Proof: proof})
		}
	}
	return out
}

// TicketCriteria reads the list under a heading "Acceptance criteria",
// "Criteria" or "Definition of done" in the ticket's description.
func TicketCriteria(description string) []Criterion {
	var out []Criterion
	in := false
	for _, line := range strings.Split(description, "\n") {
		switch {
		case headingRE.MatchString(line):
			in = true
			continue
		case !in:
			continue
		case anyHeadRE.MatchString(line):
			in = false
			continue
		case strings.TrimSpace(line) == "":
			continue
		}
		m := itemRE.FindStringSubmatch(line)
		if m == nil {
			// Prose after the list ends it.
			in = false
			continue
		}
		if t := Clean(m[1]); t != "" {
			out = append(out, Criterion{Text: t, FromTicket: true})
		}
	}
	return Merge(nil, out)
}

func key(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// Merge adds the criteria in add that are not in have yet. Criteria are
// only ever added: one the agent stated, or the owner wrote, stays. A
// later statement may say what proof one asks for when it said none.
func Merge(have, add []Criterion) []Criterion {
	out := append([]Criterion(nil), have...)
	at := map[string]int{}
	for i, c := range out {
		at[key(c.Text)] = i
	}
	for _, c := range add {
		k := key(c.Text)
		if k == "" {
			continue
		}
		if i, ok := at[k]; ok {
			if out[i].Proof == "" {
				out[i].Proof = c.Proof
			}
			continue
		}
		if len(out) >= MaxCriteria {
			break
		}
		at[k] = len(out)
		out = append(out, c)
	}
	return out
}

// HasReport reports whether a message holds a self-assessment.
func HasReport(text string) bool {
	return reviewRE.MatchString(text) || verdictRE.MatchString(text)
}

// Read takes the self-assessment in text, when it holds one: one
// "MAESTRO_REVIEW: <n> | met|not met | <evidence>" line per criterion,
// "MAESTRO_PROBLEM:" lines and one "MAESTRO_VERDICT:" line.
//
// A message with review lines replaces the previous judgements as a
// whole. A message without them, typically a short last turn after the
// checks or the question about the screenshots that only repeats the
// verdict, keeps the judgements the agent gave before: it said nothing
// new about any criterion, so they are still its latest word on each.
func (a *Assessment) Read(text string) {
	if !HasReport(text) {
		return
	}
	a.Reported = true
	reviews := reviewRE.FindAllStringSubmatch(text, -1)
	problems := problemRE.FindAllStringSubmatch(text, -1)
	if len(reviews) > 0 {
		a.Judged = make([]Judgement, len(a.Criteria))
		a.Numbered = 0
	} else {
		// Criteria added since stay unjudged.
		for len(a.Judged) < len(a.Criteria) {
			a.Judged = append(a.Judged, Judgement{})
		}
	}
	if len(reviews) > 0 || len(problems) > 0 {
		a.Problems = nil
	}
	a.Verdict = ""
	for _, m := range reviews {
		parts := strings.SplitN(m[1], "|", 3)
		if len(parts) < 2 {
			continue
		}
		num := numberRE.FindStringSubmatch(strings.TrimSpace(parts[0]))
		if num == nil {
			continue
		}
		n, err := strconv.Atoi(num[1])
		if err != nil || n < 1 || n > MaxCriteria+MaxCriteria {
			continue
		}
		if n > a.Numbered {
			a.Numbered = n
		}
		if n > len(a.Criteria) {
			continue
		}
		var j Judgement
		switch answer(parts[1]) {
		case "met", "yes", "pass", "passed", "done":
			j.Met = true
		case "not met", "no", "fail", "failed", "unmet", "not done":
		default:
			continue
		}
		j.Answered = true
		if len(parts) == 3 {
			if e := evidenceRE.FindStringSubmatch(strings.Trim(strings.TrimSpace(parts[2]), "`")); e != nil {
				j.Kind = strings.ToLower(e[1])
				j.Value = Clean(e[2])
				if j.Kind != ProofNone && j.Value == "" {
					j.Kind = ""
				}
			}
		}
		a.Judged[n-1] = j
	}
	if a.Mismatched() {
		// Which line is about which criterion cannot be told: showing
		// them against the stated criteria would pair evidence with the
		// wrong ones.
		a.Judged = make([]Judgement, len(a.Criteria))
	}
	for _, m := range problems {
		if p := Clean(m[1]); p != "" && len(a.Problems) < MaxProblems {
			a.Problems = append(a.Problems, p)
		}
	}
	if ms := verdictRE.FindAllStringSubmatch(text, -1); len(ms) > 0 {
		a.Verdict = strings.ToLower(ms[len(ms)-1][1])
	}
}

// answer is the met or not met of a review line in plain lower-case
// words, without the marks agents add to it ("**Met** ✅", "not met.").
func answer(s string) string {
	return strings.ToLower(strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) }), " "))
}

// Answered is how many criteria the agent gave a judgement for.
func (a *Assessment) Answered() int {
	n := 0
	for i := range a.Criteria {
		if i < len(a.Judged) && a.Judged[i].Answered {
			n++
		}
	}
	return n
}

// Unjudged reports whether the agent has criteria and a verdict but gave
// no judgement for any of them. A ready verdict like that says nothing
// about the criteria, and the report says so rather than show the verdict
// as if it stood on them.
func (a *Assessment) Unjudged() bool {
	return a.Reported && a.Verdict != "" && len(a.Criteria) > 0 && a.Answered() == 0 && !a.Mismatched()
}

// Gap is why criterion i does not count as met, in the service's words,
// or "" when it does. A criterion is met only when the agent says so and
// cites evidence, unless it asks for no proof, and the service did not
// find the evidence missing.
func (a *Assessment) Gap(i int) string {
	if a.Mismatched() {
		return "its judgement could not be matched to it"
	}
	if i >= len(a.Judged) || !a.Judged[i].Answered {
		return "no judgement was given"
	}
	j := a.Judged[i]
	switch {
	case !j.Met:
		return "judged not met"
	case j.Kind == "" || (j.Kind == ProofNone && a.Criteria[i].Proof != ProofNone):
		return "judged met without evidence"
	case j.Check == Missing:
		return "the cited evidence was not found: " + j.Note
	}
	return ""
}

// Gaps lists every criterion that does not count as met, numbered from 1.
func (a *Assessment) Gaps() []string {
	var out []string
	for i := range a.Criteria {
		if g := a.Gap(i); g != "" {
			out = append(out, "criterion "+strconv.Itoa(i+1)+": "+g)
		}
	}
	return out
}

// Done reports whether the agent called the work ready and every
// criterion counts as met.
func (a *Assessment) Done() bool {
	return a.Verdict == Ready && len(a.Criteria) > 0 && len(a.Gaps()) == 0
}

// Unmet is how many criteria do not count as met.
func (a *Assessment) Unmet() int { return len(a.Gaps()) }

// Evidence is what the service knows that the agent's evidence can be
// checked against.
type Evidence struct {
	// VerifyOutput is the end of the verify command's output.
	VerifyOutput string
	// Added are the lines the change adds, and Paths the paths it
	// changes, from the service's own diff.
	Added []string
	Paths []string
	// Shots are the captions of the service's screenshots and what the
	// agent asked them to show.
	Shots []string
	// InTree are the names from TestNames that the repository holds at
	// the change's head, such as tests that were there before it.
	InTree map[string]bool
}

// TestNames are the names to look for of every test cited as evidence of
// a criterion judged met.
func (a *Assessment) TestNames() []string {
	var out []string
	seen := map[string]bool{}
	for _, j := range a.Judged {
		if !j.Answered || !j.Met || j.Kind != ProofTest {
			continue
		}
		for _, n := range testNames(j.Value) {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// Confirm checks the evidence of every judgement that cites some.
func (a *Assessment) Confirm(ev Evidence) {
	paths := map[string]bool{}
	for _, p := range ev.Paths {
		paths[p] = true
	}
	for i := range a.Judged {
		j := &a.Judged[i]
		if !j.Answered || !j.Met {
			continue
		}
		switch j.Kind {
		case ProofTest:
			names := testNames(j.Value)
			j.Check, j.Note = Missing, "not in the code this change adds, the repository or the output of the checks"
			if len(names) == 0 {
				j.Note = "the test name is too short to look for"
			}
			// The fullest name is tried first, in every place, and then
			// the shorter ones: a test cited by its class and method is
			// declared by its method alone.
		look:
			for _, name := range names {
				switch {
				case strings.Contains(ev.VerifyOutput, name):
					j.Check, j.Note = Found, "named in the output of the checks"
					break look
				case anyContains(ev.Added, name):
					j.Check, j.Note = Found, "in the code this change adds"
					break look
				case ev.InTree[name]:
					j.Check, j.Note = Found, "in the repository, not changed by this change"
					break look
				}
			}
		case ProofFile:
			p := filePath(j.Value)
			if paths[p] {
				j.Check, j.Note = Found, "the file is part of this change"
			} else {
				j.Check, j.Note = Missing, "the file is not part of this change"
			}
		case ProofScreenshot:
			if len(ev.Shots) == 0 {
				j.Check, j.Note = NotChecked, "the service took no screenshots"
				break
			}
			want := key(j.Value)
			j.Check, j.Note = Missing, "no screenshot by that name was taken"
			for _, s := range ev.Shots {
				if k := key(s); k != "" && (strings.Contains(k, want) || strings.Contains(want, k)) {
					j.Check, j.Note = Found, "the service took this screenshot"
					break
				}
			}
		case ProofVideo:
			j.Check, j.Note = NotChecked, "the service does not check videos yet"
		}
	}
}

// testNames are the names to look for of a test as cited, fullest first.
// The cited name is the part before a space or an opening parenthesis,
// without quotes. A qualified name ("CameraRigTests.Shot_Widens",
// "tests::cart::empty", "CartTest#empty") is also looked for by its last
// part, and a subtest ("TestCart/empty") by its test. Names shorter than
// minTestName are left out: they would be found anywhere.
func testNames(s string) []string {
	s = strings.Trim(strings.TrimSpace(s), "`'\"")
	if i := strings.IndexAny(s, " ("); i > 0 {
		s = s[:i]
	}
	var out []string
	add := func(n string) {
		if len(n) < minTestName {
			return
		}
		for _, o := range out {
			if o == n {
				return
			}
		}
		out = append(out, n)
	}
	add(s)
	if i := strings.IndexByte(s, '/'); i > 0 {
		add(s[:i])
	}
	if i := strings.LastIndexAny(s, ".:#"); i >= 0 && i < len(s)-1 {
		add(s[i+1:])
	}
	return out
}

// filePath is a cited path without its line number.
func filePath(s string) string {
	s = strings.Trim(strings.TrimSpace(s), "`'\"")
	s = strings.TrimPrefix(s, "./")
	if i := strings.IndexByte(s, ':'); i > 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, ' '); i > 0 {
		s = s[:i]
	}
	return s
}

func anyContains(lines []string, s string) bool {
	for _, l := range lines {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}
