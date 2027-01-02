package run

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Summary is what a pull request's body is written from.
type Summary struct {
	// Ticket is the ticket's ID, RunID the run's, Builder the Builder's name.
	Ticket  string
	RunID   string
	Builder string
	// Session is the run whose session made the commit, when that is another
	// run than this one: a run that judges again the commit an earlier run
	// verified has no session of its own. Empty or the run's own ID
	// otherwise.
	Session string
	// BuilderSummary is the summary the Builder posted on its ticket during
	// this run (BuilderSummary), or "" when it posted none.
	BuilderSummary string
	// Shadow is set for the pull request a shadow would have opened, whose
	// Builder's comments are kept in its run's folder and never reach the
	// ticket; SummaryUnread is why its last comment, its summary, cannot be
	// read there, where it cannot (shadowSummary).
	Shadow        bool
	SummaryUnread string
	// Gate is the gate's report; a pull request is opened only for one that
	// passed.
	Gate gate.Report
	// Contract is the run's contract change; its section is left out when the
	// run changed no contract file.
	Contract gate.ContractChange
	// Denials is how many tool calls the session was refused; the run record
	// lists them.
	Denials int
	// Model and Effort are what the session ran on; Turns and CostUSD what it
	// used, CostEquivalent saying the dollars are an API-rate equivalent on
	// the account's plan and never money (ticket.RunRecord.CostEquivalent).
	Model          string
	Effort         string
	Turns          int
	CostUSD        float64
	CostEquivalent bool
	// RunDir is the run's directory on this machine and Home the user's home
	// directory. The gate's details name files under them; a pull request
	// names neither, since where a machine keeps its files is nobody else's
	// to read. Either may be empty.
	RunDir string
	Home   string
	// Hidden are further places on this machine and what each is written as:
	// the Builder's clone, and the same folders by the paths their files
	// really have, where those differ.
	Hidden []Hidden
	// DenialsOrMore says Denials is a floor: the record it was counted from
	// lists a bounded number of them.
	DenialsOrMore bool
	// Weaker says, in the weaker mode, that the code host did not enforce the
	// rule that keeps the run's identity from merging without a person's
	// approval; "" when it held.
	Weaker string
	// Apple says the Builder's charter turned on Apple's build tools, whose
	// folders of the user's temp folder the run's gate stages, and its session
	// where it started one, could read and write (policy.AppleToolsSaid).
	Apple bool
	// Uncommitted are the paths the session left uncommitted, as its run's
	// record lists them: they are not in the pull request.
	Uncommitted []string
	// Ended is how the session that made the commit ended, as the record of
	// the run a gate-again continues says it, when that session did not
	// succeed (sessionEnded): the commit may be unfinished work. "" otherwise.
	Ended string
	// Level is the level the Builder reported of its pull request through
	// ticket_level, 0 for none, and TicketLevel its ticket's, 0 for none.
	Level, TicketLevel int
	// Statements are the statements report the Builder made through
	// ticket_statements, none where it made none; Change are the New and
	// Changed IDs of the ticket's spec change under a living spec's row
	// (changeIDs), each the body names where the report lacks it.
	Statements []ticket.RunStatement
	Change     []string
}

// Hidden is a path of this machine and the word that a text has for it.
type Hidden struct {
	Path string
	As   string
}

// placeless is text with this machine's paths taken out: the run directory
// becomes "<run>", which the run's ID below it names, the home directory
// "~", and each further place its own word.
func (s Summary) placeless(text string) string {
	return Placeless(text, append([]Hidden{{s.RunDir, "<run>"}, {s.Home, "~"}}, s.Hidden...))
}

// Placeless is text with each of places written as its word. The longest path
// goes first, so a folder inside the home directory is named for itself and not
// as a path under "~".
func Placeless(text string, places []Hidden) string {
	places = slices.Clone(places)
	sort.SliceStable(places, func(i, j int) bool { return len(places[i].Path) > len(places[j].Path) })
	for _, p := range places {
		// A path of one character would be "/", and every path holds it.
		if len(p.Path) > 1 {
			text = strings.ReplaceAll(text, p.Path, p.As)
		}
	}
	return text
}

// The bounds of a body's parts. GitHub takes 65,536 characters in all
// (codehost.MaxBody); the Builder's summary is the one part with no natural
// size, and the lists are of the branch's own files.
const (
	maxBuilderSummary = 24000
	maxListed         = 60
)

// above reports whether a pull request the Builder reported at level is above
// its ticket's, ticketLevel, 0 for none.
func above(level, ticketLevel int) bool { return ticketLevel > 0 && level > ticketLevel }

// aboveLine is saasy's line for such a pull request: it is read at the higher
// level, said first in the body of one the run opens, and on
// one it keeps (attempt.sayAbove).
func aboveLine(level, ticketLevel int) string {
	return fmt.Sprintf("**Level %d, above its ticket's level %d:** the Builder reported this pull request at level %d on the risk levels' table, and its ticket was filed at level %d, so it is read at level %d.", level, ticketLevel, level, ticketLevel, level)
}

// costSaid is a run's dollars in its own words, the pull request's, its
// result's, and its progress line's: money, or where equivalent, on a
// person's plan, an API-rate equivalent and never money.
func costSaid(usd float64, equivalent bool) string {
	if equivalent {
		return fmt.Sprintf("$%.2f at API rates, an equivalent on the account's plan and never money", usd)
	}
	return fmt.Sprintf("$%.2f", usd)
}

// sessionEndedSaid is the run's progress line once its session has ended,
// before its branch is collected.
func sessionEndedSaid(runID string, turns int, usd float64, equivalent bool, branch string) string {
	return fmt.Sprintf("run %s: the session ended (%d turns, %s); collecting %s", runID, turns, costSaid(usd, equivalent), branch)
}

// Body renders a pull request's body.
//
// Everything a Builder's session wrote, or chose the name of, is shown as
// code: its summary in a fenced block, a path or a detail in a code span.
// A pull request's body is a way out of the Builder's boundary: rendered as
// Markdown, an image in it would be fetched by the code host from an address
// of the Builder's choosing, with whatever the Builder put into that address,
// and a mention or a "closes #n" would act on the Chief's behalf. As code,
// none of it is more than text. The words outside the code are saasy's own.
func Body(s Summary) string {
	var b strings.Builder

	// The run whose session made the commit: this one, unless it judged an
	// earlier run's commit again.
	session, again := s.RunID, false
	if s.Session != "" && s.Session != s.RunID {
		session, again = s.Session, true
	}

	// saasy's own line, first, for a pull request above its ticket's level:
	// it is read at the higher one.
	if above(s.Level, s.TicketLevel) {
		b.WriteString(aboveLine(s.Level, s.TicketLevel) + "\n\n")
	}
	b.WriteString("## Builder's summary\n\n")
	rest := "on the ticket"
	if s.Shadow {
		rest = "in the shadow's run folder"
	}
	if text := strings.TrimSpace(s.BuilderSummary); s.SummaryUnread != "" {
		fmt.Fprintf(&b, "The Builder's last comment on the ticket during this run cannot be read: %s.\n\n", s.placeless(s.SummaryUnread))
	} else if text == "" {
		if again {
			fmt.Fprintf(&b, "The Builder posted no summary on the ticket during run `%s`, whose session made the commit.\n\n", inline(session))
		} else {
			b.WriteString("The Builder posted no summary on the ticket during this run.\n\n")
		}
	} else {
		// The Builder's words, with nothing changed but the places on this
		// machine they may name: a session knows its clone's path.
		fmt.Fprintf(&b, "Written by the session of `%s`, shown as text. The risk levels in it are the Builder's own rating of its files (`risk-levels.md`).\n\n", inline(s.Builder))
		b.WriteString(fenced(clipRunes(s.placeless(text), maxBuilderSummary, "\n[the summary is longer; the rest is "+rest+"]")))
		b.WriteString("\n")
	}
	b.WriteString(s.statements())

	b.WriteString("## Gate\n\n")
	ran, skipped := 0, 0
	for _, r := range s.Gate.Results {
		if r.Skipped {
			skipped++
		} else {
			ran++
		}
	}
	fmt.Fprintf(&b, "Passed: %d checks, %d skipped. The diff is %d lines.\n\n", ran, skipped, s.Gate.DiffLines)
	for _, r := range s.Gate.Results {
		verdict := "passed"
		switch {
		case r.Skipped:
			verdict = "skipped"
		case !r.Passed:
			verdict = "FAILED"
		}
		fmt.Fprintf(&b, "- `%s`: %s", inline(r.Check), verdict)
		if r.Command != "" {
			fmt.Fprintf(&b, ", command `%s`", inline(r.Command))
		}
		if r.Detail != "" {
			fmt.Fprintf(&b, ". `%s`", inline(s.placeless(r.Detail)))
		}
		b.WriteString("\n")
	}
	if len(s.Gate.Notes) > 0 {
		b.WriteString("\nNotes from the gate:\n\n")
		for _, note := range s.Gate.Notes {
			fmt.Fprintf(&b, "- `%s`\n", inline(s.placeless(note)))
		}
	}
	b.WriteString("\n")

	b.WriteString("## Test files\n\n")
	if len(s.Gate.TestFiles) == 0 && len(s.Gate.ProtectedAdded) == 0 && len(s.Gate.OutsideAdded) == 0 {
		b.WriteString("The branch modifies or deletes no test file.\n\n")
	} else {
		if len(s.Gate.TestFiles) > 0 {
			b.WriteString("Test files the branch modifies or deletes:\n\n")
			for i, c := range s.Gate.TestFiles {
				if i == maxListed {
					fmt.Fprintf(&b, "- and %d more\n", len(s.Gate.TestFiles)-maxListed)
					break
				}
				fmt.Fprintf(&b, "- %s `%s` (+%d, -%d)\n", status(c.Status), inline(c.Path), c.Added, c.Deleted)
			}
			b.WriteString("\n")
		}
		if len(s.Gate.ProtectedAdded) > 0 {
			b.WriteString("Files added under a protected path, which needs no allowance and can still change what a regression test does:\n\n")
			for i, path := range s.Gate.ProtectedAdded {
				if i == maxListed {
					fmt.Fprintf(&b, "- and %d more\n", len(s.Gate.ProtectedAdded)-maxListed)
					break
				}
				fmt.Fprintf(&b, "- `%s`\n", inline(path))
			}
			b.WriteString("\n")
		}
		if len(s.Gate.OutsideAdded) > 0 {
			b.WriteString("Files added under the outside's test paths, which needs no allowance; they test what other repositories rely on:\n\n")
			for i, path := range s.Gate.OutsideAdded {
				if i == maxListed {
					fmt.Fprintf(&b, "- and %d more\n", len(s.Gate.OutsideAdded)-maxListed)
					break
				}
				fmt.Fprintf(&b, "- `%s`\n", inline(path))
			}
			b.WriteString("\n")
		}
	}

	if section := s.Contract.Section(); section != "" {
		b.WriteString(section)
		b.WriteString("\n")
	}

	// The end of every body, whatever was cut before it: the run, the ticket's
	// ID, and the run's.
	var end strings.Builder
	end.WriteString("## Run\n\n")
	fmt.Fprintf(&end, "- denials: %d", s.Denials)
	if s.DenialsOrMore {
		end.WriteString(" or more")
	}
	switch {
	case s.Denials > 0 && again:
		fmt.Fprintf(&end, " (tool calls the session was refused; the record of run %s lists them)", inline(session))
	case s.Denials > 0:
		end.WriteString(" (tool calls the session was refused; the run record lists each)")
	}
	end.WriteString("\n")
	fmt.Fprintf(&end, "- model `%s`, effort `%s`, %d turns, %s\n", inline(s.Model), inline(s.Effort), s.Turns, costSaid(s.CostUSD, s.CostEquivalent))
	ticketLevel := "its ticket has none"
	if s.TicketLevel > 0 {
		ticketLevel = fmt.Sprintf("its ticket's is %d", s.TicketLevel)
	}
	if s.Level > 0 {
		fmt.Fprintf(&end, "- level %d, as the Builder reported it (`ticket_level`); %s\n", s.Level, ticketLevel)
	} else {
		fmt.Fprintf(&end, "- level: the Builder reported none (`ticket_level`); %s\n", ticketLevel)
	}
	if s.Ended != "" {
		fmt.Fprintf(&end, "- the session that made the commit ended `%s`, not in success: the commit may be unfinished work\n", inline(s.Ended))
	}
	if s.Weaker != "" {
		fmt.Fprintf(&end, "- weaker mode: `%s`\n", inline(s.Weaker))
	}
	if s.Apple {
		fmt.Fprintf(&end, "- %s\n", policy.AppleToolsSaid(func(name string) string { return "`" + name + "`" }))
	}
	if len(s.Uncommitted) > 0 {
		spans := make([]string, 0, len(s.Uncommitted))
		for _, path := range s.Uncommitted {
			spans = append(spans, "`"+inline(path)+"`")
		}
		fmt.Fprintf(&end, "- left uncommitted by the session, and not in this pull request: %s\n", strings.Join(spans, ", "))
	}
	fmt.Fprintf(&end, "\nTicket: %s\nRun: %s\n", inline(s.Ticket), inline(s.RunID))
	switch {
	case again && s.Shadow:
		// A shadow opens no pull request: its copy for its grade says so.
		fmt.Fprintf(&end, "Session: run %s made the commit; this run judged it again, and a shadow opens no pull request\n", inline(session))
	case again:
		fmt.Fprintf(&end, "Session: run %s made the commit; this run judged it again and opened the pull request\n", inline(session))
	}

	return bounded(b.String(), end.String())
}

// statements is the body's section of the Builder's statements report: saasy's
// table of it, a statement a row with its tests or its state and why, each a
// code span, where it holds items; then, for the merge's check, each New and
// Changed ID of the ticket's spec change the report does not name, which
// refuses nothing. It is "" where there is neither.
func (s Summary) statements() string {
	var lacking []string
	for _, id := range s.Change {
		if !slices.ContainsFunc(s.Statements, func(r ticket.RunStatement) bool { return r.ID == id }) && !slices.Contains(lacking, id) {
			lacking = append(lacking, id)
		}
	}
	if len(s.Statements) == 0 && len(lacking) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Statements\n\n")
	if len(s.Statements) == 0 {
		b.WriteString("The Builder reported no statements (`ticket_statements`).\n\n")
	} else {
		b.WriteString("The statements the Builder reported (`ticket_statements`), each with the tests it named or why none, shown as text:\n\n| Statement | Tests, or why none |\n|---|---|\n")
		for _, r := range s.Statements {
			said := make([]string, 0, len(r.Tests))
			for _, test := range r.Tests {
				said = append(said, cell(test))
			}
			if len(r.Tests) == 0 {
				said = append(said, strings.ReplaceAll(r.State, "-", " ")+": "+cell(s.placeless(r.Why)))
			}
			fmt.Fprintf(&b, "| %s | %s |\n", cell(r.ID), strings.Join(said, ", "))
		}
		b.WriteString("\n")
	}
	if len(lacking) > 0 {
		spans := make([]string, 0, len(lacking))
		for _, id := range lacking {
			spans = append(spans, "`"+inline(id)+"`")
		}
		fmt.Fprintf(&b, "The ticket's spec change names statements the report does not, for the merge's check: %s.\n\n", strings.Join(spans, ", "))
	}
	return b.String()
}

// cell is text as a code span in a table's cell: inline's, with each pipe
// escaped, which would end the cell inside a code span too.
func cell(text string) string {
	return "`" + strings.ReplaceAll(inline(text), "|", `\|`) + "`"
}

// Title is a pull request's title: the ticket's title and its ID.
func Title(t *ticket.Ticket) string {
	title := strings.Join(strings.Fields(printable(t.Title)), " ")
	return clipRunes(title, 200, "...") + " (" + t.ID + ")"
}

// BuilderSummary finds the summary a Builder posted on its ticket during a
// run: its last comment that carries the run's ID. A comment of an earlier
// run, or anyone else's, is not this run's summary.
func BuilderSummary(t *ticket.Ticket, builder, runID string) string {
	author := ticket.BuilderAuthor(builder)
	for i := len(t.Comments) - 1; i >= 0; i-- {
		if c := t.Comments[i]; c.Author == author && c.Run == runID && runID != "" {
			return c.Text
		}
	}
	return ""
}

// status names a change's kind for a reader.
func status(code string) string {
	switch code {
	case "M":
		return "modified"
	case "D":
		return "deleted"
	case "T":
		return "type changed"
	case "A":
		return "added"
	}
	return "changed"
}

// inline makes text safe inside a code span: one printable line with no
// backtick in it, so the span cannot be ended from inside, cut to spanMax
// runes.
func inline(s string) string { return clipRunes(oneLine(s), spanMax, "...") }

// spanMax bounds the runes of a code span's text.
const spanMax = 400

// oneLine is inline before its cut: text that has its secrets taken out
// between the two goes through oneLine first, since it takes characters out
// and could join the halves of a secret, and is cut last.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(printable(s), "`", "'")), " ")
}

// fenced puts text in a fenced block whose fence is longer than any run of
// backticks in what it writes, the text made printable first, so no line of
// it can close the block: a carriage return that printableLines takes out
// would otherwise join two runs into one the count never saw.
func fenced(text string) string {
	text = printableLines(text)
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + "text\n" + text + "\n" + fence + "\n"
}

// printable replaces every rune a reader does not see as a character of its
// own (cli.Unseen) with a space. Made a space, such a rune inside a held
// secret leaves the secret broken by white space, which the redaction and
// the scan find.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if cli.Unseen(r) {
			return ' '
		}
		return r
	}, s)
}

// Printable is printable, for a command that shows a host's text on a
// terminal (`saasy review`).
func Printable(s string) string { return printable(s) }

// PrintableLines is printableLines, for the same.
func PrintableLines(s string) string { return printableLines(s) }

// printableLines is printable, keeping line ends and tabs.
func printableLines(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r':
			return -1
		case cli.Unseen(r):
			return ' '
		}
		return r
	}, s)
}

// clipRunes cuts s to at most n runes and says so with tail.
func clipRunes(s string, n int, tail string) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + tail
}

// bounded keeps a body inside what the code host takes: body is cut, end is
// always kept. The Builder's summary comes first and is bounded far below the
// limit, so a cut never lands inside its fenced block; it lands in a list of
// paths, whose names can be long.
func bounded(body, end string) string {
	const cut = "\n\n[cut here: the body passed the code host's limit]\n\n"
	room := codehost.MaxBody - len([]rune(end))
	if len([]rune(body)) <= room {
		return body + end
	}
	return clipRunes(body, room-len([]rune(cut)), cut) + end
}
