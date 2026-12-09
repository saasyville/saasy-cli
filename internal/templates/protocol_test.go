package templates

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// section is the text of a protocol's level-two section named heading, from
// the line after its heading to the next level-two heading or the end; "" for
// a section the protocol does not hold.
func section(protocol, heading string) string {
	_, rest, found := strings.Cut(protocol, "\n## "+heading+"\n")
	if !found {
		return ""
	}
	if end := strings.Index(rest, "\n## "); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

// The built-in protocol's ## Tickets says, once and under either harness,
// that a refused command is a stop or a request, never a way around: the
// command rewritten where the refusal explains itself, and where the command
// is essential and nothing allowed does the job, request_access called and the
// run declared failed, blocked-by-policy.
func TestTheProtocolSaysARefusedCommandIsAStopOrARequest(t *testing.T) {
	const words = "\n- A refused command is a stop or a request, never a reroute. If the refusal explains itself, rewrite the command as it says. If the command is essential and nothing allowed does the job, call `request_access` with the exact command, the reason you got, what it is for, and a proposed rule; then declare the outcome with `ticket_update`: `failed`, reason `blocked-by-policy`.\n"
	for _, harness := range Harnesses {
		data := sample()
		data.Builder.Harness = harness
		protocol, err := Protocol(Set{}, data)
		if err != nil {
			t.Fatal(err)
		}
		if tickets := section(protocol, "Tickets"); strings.Count(tickets, words) != 1 || strings.Count(protocol, "refused command") != 1 {
			t.Errorf("the %s protocol's ## Tickets does not say once %q:\n%s", harness, words, protocol)
		}
	}
}

// The built-in protocol's ## Tickets says that tickets are the only channel, a
// search comes before a filing, a note is read at the session's start and
// acked and one asking more than a trivial change is made a task, and the
// Builder changes nothing on another Builder's ticket and nothing on its own
// but its comments and its declared outcome; its first step says .saasy/ is
// opened by path, search tools skipping a hidden folder; and its ## Boundaries
// says the root AGENTS.md and CLAUDE.md are the owners', changed only where
// the ticket asks or to keep the root AGENTS.md's commands true. Each once, in
// its section, under either harness.
func TestTheProtocolSaysTheTicketsChannelTheHiddenFolderAndWhoseTheRootFilesAre(t *testing.T) {
	for _, harness := range Harnesses {
		data := sample()
		data.Builder.Harness = harness
		protocol, err := Protocol(Set{}, data)
		if err != nil {
			t.Fatal(err)
		}
		for heading, says := range map[string][]string{
			"Tickets": {
				"\n- Tickets are the only channel. ",
				" Search before filing (`ticket_search`). ",
				" You cannot close, reassign, or change another Builder's ticket, and you change nothing on your own but its comments and its declared outcome.\n",
				"\n- A note from the Chief or another Builder is read at session start (`note_list_unacked`) and acked (`note_ack`). If it asks for more than a trivial change, convert it to a task.\n",
			},
			"Each session": {
				"\n1. Read `.saasy/blueprints/index.md`, then only the files your ticket's Inputs table names. Open them by path: `.saasy/` is a hidden folder, and search tools skip it unless told otherwise.",
			},
			"Boundaries": {
				"\n- The repository's root `AGENTS.md` and `CLAUDE.md` are its owners'. Change them only when the ticket asks for it, or to keep the root `AGENTS.md`'s commands true where your change moves one.",
			},
		} {
			text := section(protocol, heading)
			for _, words := range says {
				if strings.Count(text, words) != 1 {
					t.Errorf("the %s protocol's ## %s does not say once %q:\n%s", harness, heading, words, text)
				}
			}
		}
	}
}

// The built-in protocol's parts come in their order, for each kind under
// either harness: the header naming the repository, the kind where it is
// integration or contracts, the project, the Builder, and the ticket prefix;
// ## Each session in five steps, the index and the Inputs read, the work
// committed with its trailer, the tests, .saasy/blueprints/ brought up to
// date, and the summary with ticket_level and ticket_statements, then stop; ##
// Tickets; ## Shell; the kind's own section; and ## Boundaries, and no other.
// Under Claude Code it is at most 100 lines at each kind.
func TestTheProtocolsPartsComeInTheirOrder(t *testing.T) {
	for _, harness := range Harnesses {
		for kind, own := range map[string]struct{ words, heading string }{
			"code":        {"", ""},
			"integration": {", the project's Integration Builder", "Integration Builder"},
			"contracts":   {", the project's Contracts Builder", "Contracts Builder"},
		} {
			data := sample()
			data.Builder.Harness, data.Builder.Kind = harness, kind
			protocol, err := Protocol(Set{}, data)
			if err != nil {
				t.Fatal(err)
			}
			header, _, _ := strings.Cut(protocol, "\n## ")
			if !strings.HasPrefix(header, "# Builder protocol: api\n\nYou are the Builder of this repository"+own.words+". You own it") ||
				!strings.HasSuffix(header, "\n\nProject: town. Builder name: api. Ticket prefix: tw.\n") {
				t.Errorf("the %s protocol for kind %s opens:\n%s", harness, kind, header)
			}
			var headings []string
			for _, line := range strings.Split(protocol, "\n") {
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
				t.Errorf("the %s protocol for kind %s has the sections %q, want %q", harness, kind, headings, want)
			}
			var steps []string
			for _, line := range strings.Split(section(protocol, "Each session"), "\n") {
				if line != "" && line[0] >= '0' && line[0] <= '9' {
					steps = append(steps, line)
				}
			}
			says := [][]string{
				{"Read `.saasy/blueprints/index.md`", "the files your ticket's Inputs table names"},
				{"Commit as you go", "the trailer `Saasy-Ticket: <ticket id>`"},
				{"Run the tests before you hand off"},
				{"Update `.saasy/blueprints/` with anything the next session would need to know"},
				{"Post a summary on your ticket with `ticket_comment`", "with `ticket_level`", "with `ticket_statements`", " Then stop."},
			}
			if len(steps) != len(says) {
				t.Errorf("the %s protocol for kind %s has %d steps, want 5: %q", harness, kind, len(steps), steps)
				continue
			}
			for i, parts := range says {
				if !strings.HasPrefix(steps[i], fmt.Sprintf("%d. ", i+1)) {
					t.Errorf("the %s protocol for kind %s: step %d is %q", harness, kind, i+1, steps[i])
				}
				for _, part := range parts {
					if !strings.Contains(steps[i], part) {
						t.Errorf("the %s protocol for kind %s: step %d does not say %q: %q", harness, kind, i+1, part, steps[i])
					}
				}
			}
			if lines := strings.Count(protocol, "\n"); harness == HarnessClaudeCode && lines > 100 {
				t.Errorf("the protocol for kind %s is %d lines under Claude Code, past 100", kind, lines)
			}
		}
	}
}

// A protocol's render refuses a name its data does not have, renders a field
// the run leaves empty as nothing, takes its date as today's in UTC, and
// renders a Builder with no harness as claudecode's.
func TestAProtocolsRenderRefusesAMissingNameDatesInUTCAndTakesNoHarnessAsClaudeCode(t *testing.T) {
	// A clock whose own day is not UTC's: 23:30 on 1 March, five hours west
	// of UTC, is 04:30 on 2 March there.
	was := now
	now = func() time.Time { return time.Date(2026, 3, 1, 23, 30, 0, 0, time.FixedZone("west", -5*60*60)) }
	t.Cleanup(func() { now = was })
	own := func(text string) Set { return With(map[string][]byte{ProtocolFile: []byte(text)}) }
	text := "date {{.Date}}; remote [{{.Builder.Remote}}]; {{if harness \"claudecode\" \"h\"}}claudecode{{end}}{{if harness \"codex\" \"h\"}}codex{{end}}\n"
	got, err := Protocol(own(text), Data{Project: "town", Builder: Builder{Name: "api"}})
	if want := "date 2026-03-02; remote []; claudecode\n"; err != nil || got != want {
		t.Errorf("the render with no date, remote, or harness: %q, %v; want %q", got, err, want)
	}
	for _, missing := range []string{"{{.Nope}}", "{{.Builder.Nope}}"} {
		if out, err := Protocol(own("before "+missing+" after\n"), sample()); err == nil || !strings.Contains(err.Error(), "Nope") {
			t.Errorf("a protocol naming %s: %q, %v; want the render refused", missing, out, err)
		}
	}
	// The built-in protocol of a Builder with no harness is Claude Code's.
	data := sample()
	data.Builder.Harness = ""
	none, err := Protocol(Set{}, data)
	data.Builder.Harness = HarnessClaudeCode
	claude, cerr := Protocol(Set{}, data)
	if err != nil || cerr != nil || none != claude {
		t.Errorf("the built-in protocol with no harness is not Claude Code's: %v, %v\n%s", err, cerr, none)
	}
}
