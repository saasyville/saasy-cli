package templates

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// section is the text of the level-two section named heading of a Builder's
// instructions, from the line after its heading to the next level-two heading
// or the end; "" for a section they do not hold.
func section(text, heading string) string {
	_, rest, found := strings.Cut(text, "\n## "+heading+"\n")
	if !found {
		return ""
	}
	if end := strings.Index(rest, "\n## "); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

// instructionsFor are the built-in Builder's instructions of the sample
// Builder, in harness and of kind.
func instructionsFor(t *testing.T, harness, kind string) string {
	t.Helper()
	data := sample()
	data.Builder.Harness, data.Builder.Kind = harness, kind
	text, err := BuilderInstructions(Set{}, data)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// lineWith is the one line of text that holds words, "" where none or more
// than one does.
func lineWith(text, words string) string {
	found := ""
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, words) {
			if found != "" {
				return ""
			}
			found = l
		}
	}
	return found
}

// saysOnce holds that part, a section or a line of the instructions whole,
// says each of facts, and that whole says none of them a second time.
func saysOnce(t *testing.T, what, part, whole string, facts ...string) {
	t.Helper()
	testutil.SaysEach(t, what, part, facts...)
	for _, fact := range facts {
		if n := strings.Count(whole, fact); n > 1 {
			t.Errorf("%s: %q is said %d times in the whole text, want once:\n%s", what, fact, n, whole)
		}
	}
}

// The built-in instructions' ## Tickets say, in one line and under either
// harness, what a refused command leaves open: the command rewritten as the
// refusal says; an allowed command that does the same read, where the command
// alone was refused; never another way to what the refusal holds back; and,
// where the command is essential and nothing allowed does the job,
// request_access called with what it needs and the run declared
// blocked-by-policy, with the status failed as every outcome is. No other line
// of the whole text says any of it. Claude Code's own refusal says to try
// other tools, which Claude's text alone sets below that line.
func TestTheProtocolSaysARefusedCommandIsAStopOrARequest(t *testing.T) {
	for _, harness := range Harnesses {
		text := instructionsFor(t, harness, "code")
		tickets := section(text, "Tickets")
		said := lineWith(tickets, "`request_access`")
		saysOnce(t, "the "+harness+" line on a refused command", said, text,
			"When a command is refused", "rewrite it as the refusal says",
			"only the command was refused", "not what it reads", "an allowed command may do the same read",
			"Never get by any other way", "what a refusal holds back",
			"essential", "nothing allowed does the job", "`request_access`",
			"the exact command", "the reason you got", "what it is for", "a proposed rule", "declare `blocked-by-policy`")
		testutil.SaysEach(t, "what a refusal holds back", said, "a write", "a host", "a path", "a credential", "a git command")
		outcome := lineWith(tickets, "`ticket_update`")
		saysOnce(t, "the "+harness+" line on declaring an outcome", outcome, text, "To declare an outcome", "the status `failed`", "one of the reasons below", "Set no other status")
		// The status is said of the reasons below it, so each is declared there.
		_, below, _ := strings.Cut(tickets, outcome)
		testutil.SaysEach(t, "the "+harness+" lines below the one on declaring an outcome", below,
			"declare `blocked-by-policy`", "declare `needs-dependency`", "Declare `spec-question`", "declare `cannot-complete`")
		own := lineWith(section(text, "Shell"), "you may try other tools")
		if harness != HarnessClaudeCode {
			if own != "" {
				t.Errorf("the %s instructions speak of Claude Code's own refusal: %q", harness, own)
			}
			continue
		}
		testutil.SaysEach(t, "the line on Claude Code's own refusal", own, "Claude Code's own refusal", "Follow the line on refused commands", "under Tickets", "not that message")
	}
}

// The built-in instructions' ## Tickets say that tickets are the only channel,
// a search comes before a filing, a note is read at the session's start and
// acked and one asking more than a trivial change is made a task, and the
// Builder changes its own ticket alone, by a comment, a report, or its
// declared outcome; their first step says that the Inputs table is a start and
// no limit and that .saasy/ is opened by path, search tools skipping a hidden
// folder; and their ## Boundaries say that the root AGENTS.md and CLAUDE.md
// are the owners', changed only where the ticket asks or to keep the root
// AGENTS.md's commands true. Each once, in its section, under either harness.
func TestTheProtocolSaysTheTicketsChannelTheHiddenFolderAndWhoseTheRootFilesAre(t *testing.T) {
	for _, harness := range Harnesses {
		text := instructionsFor(t, harness, "code")
		// Each line, found in its section by the first of its facts.
		for _, said := range []struct {
			heading string
			facts   []string
		}{
			{"Tickets", []string{"tickets as your only channel", "Search before you file", "`ticket_search`"}},
			{"Tickets", []string{"Change only your own ticket", "only by a comment", "a report of step 5", "your declared outcome"}},
			{"Tickets", []string{"Read your notes", "at the session's start", "`note_list_unacked`", "ack each one", "`note_ack`", "Make a task of a note", "more than a trivial change"}},
			{"Each session", []string{"Read `.saasy/blueprints/index.md`", "the files your ticket's Inputs table names", "where to start and not a limit", "open another file when the work depends on it",
				"Open the files of `.saasy/` by path", "search tools skip a hidden folder"}},
			{"Boundaries", []string{"`CLAUDE.md` are its owners'", "The repository's root `AGENTS.md`", "only when the ticket asks for it", "keep the root `AGENTS.md`'s commands true", "where your change moves one"}},
		} {
			saysOnce(t, "the "+harness+" instructions' ## "+said.heading, lineWith(section(text, said.heading), said.facts[0]), text, said.facts...)
		}
	}
}

// The built-in instructions' parts come in their order, for each kind under
// either harness: the header naming the repository, the kind where it is
// integration or contracts, the project, the Builder, and the ticket prefix;
// ## Each session in five steps, the index and the Inputs read, the work
// committed with its trailer, the tests, .saasy/blueprints/ brought up to
// date, and the summary with ticket_level and ticket_statements, then stop; ##
// Tickets; ## Shell; the kind's own section; and ## Boundaries, and no other.
// They are at most 100 lines at each kind and harness, and hold no rule: no
// item with an ID, and none of saasy's IDs named.
func TestTheProtocolsPartsComeInTheirOrder(t *testing.T) {
	builtin, err := ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	for _, harness := range Harnesses {
		for kind, own := range map[string]struct{ words, heading string }{
			"code":        {"", ""},
			"integration": {", the project's Integration Builder", "Integration Builder"},
			"contracts":   {", the project's Contracts Builder", "Contracts Builder"},
		} {
			text := instructionsFor(t, harness, kind)
			header, _, _ := strings.Cut(text, "\n## ")
			if !strings.HasPrefix(header, "# Builder: api\n") {
				t.Errorf("the %s instructions for kind %s open:\n%s", harness, kind, header)
			}
			testutil.SaysEach(t, "the "+harness+" header for kind "+kind, header,
				"the Builder of this repository"+own.words+".", "You build, change, and maintain it", "Project: town.", "Builder name: api.", "Ticket prefix: tw.")
			var headings []string
			for _, line := range strings.Split(text, "\n") {
				if h, ok := strings.CutPrefix(line, "## "); ok {
					headings = append(headings, h)
				}
			}
			want := []string{"Each session", "Tickets", "Shell"}
			if own.heading != "" {
				want = append(want, own.heading)
			}
			want = append(want, "Boundaries")
			if !slices.Equal(headings, want) {
				t.Errorf("the %s instructions for kind %s have the sections %q, want %q", harness, kind, headings, want)
			}
			var steps []string
			for _, line := range strings.Split(section(text, "Each session"), "\n") {
				if line != "" && line[0] >= '0' && line[0] <= '9' {
					steps = append(steps, line)
				}
			}
			says := [][]string{
				{"Read `.saasy/blueprints/index.md`", "the files your ticket's Inputs table names"},
				{"Commit as you go", "the trailer `Saasy-Ticket: <ticket id>`"},
				{"Run the tests before you post your summary"},
				{"Update `.saasy/blueprints/` with what the next session needs"},
				{"Post a summary on your ticket with `ticket_comment`", "with `ticket_level`", "with `ticket_statements`", " Then stop."},
			}
			if len(steps) != len(says) {
				t.Errorf("the %s instructions for kind %s have %d steps, want 5: %q", harness, kind, len(steps), steps)
				continue
			}
			for i, parts := range says {
				if !strings.HasPrefix(steps[i], fmt.Sprintf("%d. ", i+1)) {
					t.Errorf("the %s instructions for kind %s: step %d is %q", harness, kind, i+1, steps[i])
				}
				for _, part := range parts {
					if !strings.Contains(steps[i], part) {
						t.Errorf("the %s instructions for kind %s: step %d does not say %q: %q", harness, kind, i+1, part, steps[i])
					}
				}
			}
			if lines := strings.Count(text, "\n"); lines > 100 {
				t.Errorf("the %s instructions for kind %s are %d lines, past 100", harness, kind, lines)
			}
			if items := markdown.Parse([]byte(text)).TaggedItems(); len(items) != 0 {
				t.Errorf("the %s instructions for kind %s hold a rule: %+v", harness, kind, items)
			}
			for _, id := range builtin.IDs() {
				if strings.Contains(text, id) {
					t.Errorf("the %s instructions for kind %s name the rule %s", harness, kind, id)
				}
			}
			if strings.Contains(strings.ToLower(text), "protocol") {
				t.Errorf("the %s instructions for kind %s still speak of a protocol", harness, kind)
			}
		}
	}
}

// A render of the Builder's instructions refuses a name its data does not
// have, renders a field the run leaves empty as nothing, takes its date as
// today's in UTC, and renders a Builder with no harness as claudecode's.
func TestAProtocolsRenderRefusesAMissingNameDatesInUTCAndTakesNoHarnessAsClaudeCode(t *testing.T) {
	// A clock whose own day is not UTC's: 23:30 on 1 March, five hours west
	// of UTC, is 04:30 on 2 March there.
	was := now
	now = func() time.Time { return time.Date(2026, 3, 1, 23, 30, 0, 0, time.FixedZone("west", -5*60*60)) }
	t.Cleanup(func() { now = was })
	own := func(text string) Set { return With(map[string][]byte{BuilderFile: []byte(text)}) }
	text := "date {{.Date}}; remote [{{.Builder.Remote}}]; {{if harness \"claudecode\" \"h\"}}claudecode{{end}}{{if harness \"codex\" \"h\"}}codex{{end}}\n"
	got, err := BuilderInstructions(own(text), Data{Project: "town", Builder: Builder{Name: "api"}})
	if want := "date 2026-03-02; remote []; claudecode\n"; err != nil || got != want {
		t.Errorf("the render with no date, remote, or harness: %q, %v; want %q", got, err, want)
	}
	for _, missing := range []string{"{{.Nope}}", "{{.Builder.Nope}}"} {
		if out, err := BuilderInstructions(own("before "+missing+" after\n"), sample()); err == nil || !strings.Contains(err.Error(), "Nope") {
			t.Errorf("instructions naming %s: %q, %v; want the render refused", missing, out, err)
		}
	}
	// The built-in instructions of a Builder with no harness are Claude Code's.
	if none, claude := instructionsFor(t, "", "code"), instructionsFor(t, HarnessClaudeCode, "code"); none != claude {
		t.Errorf("the built-in instructions with no harness are not Claude Code's:\n%s", none)
	}
}
