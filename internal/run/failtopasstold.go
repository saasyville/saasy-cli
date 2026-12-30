package run

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What is told of the fail-to-pass check, and to whom. Every word a person
// reads of it is built here, from the values.

// FailToPassTelling is what a verdict has saasy write: Comment, on the merged
// ticket, "" for none, and Note, to the Architect, nil for none.
type FailToPassTelling struct {
	Comment string
	Note    *FailToPassNote
}

// FailToPassNote is a note to the Architect.
type FailToPassNote struct{ Title, Body string }

// tells is whether a verdict brings a comment, and whether it can bring a
// note, which a finding's ticket may still say it does not (TellFailToPass). A
// note is for what the Architect may act on: tests that prove nothing, a time
// limit to raise, a machine to mend.
func (v *FailToPassVerdict) tells() (comment, note bool) {
	switch v.Verdict {
	case FailToPassMet:
		return true, false
	case FailToPassFinding:
		return true, true
	case FailToPassNotJudged:
		timedOut := slices.ContainsFunc(v.Commands, func(c FailToPassCommand) bool { return c.End == gate.BaseTimedOut })
		return true, v.Cannot == CannotMachine || timedOut
	case FailToPassSkipped, FailToPassMachine, FailToPassBound, FailToPassCaller, FailToPassNone:
	}
	return false, false
}

// TellFailToPass is what verdict v of merged ticket t has saasy write. A
// ticket whose tests are for code that existed already has them pass there, so
// a finding of it brings no note.
func TellFailToPass(v *FailToPassVerdict, t *ticket.Ticket, redact FailToPassRedact) FailToPassTelling {
	comment, note := v.tells()
	existing := v.Verdict == FailToPassFinding && t.TestsForExistingCode
	var out FailToPassTelling
	if comment {
		out.Comment = "Fail-to-pass check: " + v.said()
		if existing {
			out.Comment += " The ticket says that its tests are for code that existed already, which this fits."
		}
		if facts := v.facts(redact); facts != "" {
			out.Comment += "\n\n" + strings.TrimSuffix(facts, "\n")
		}
	}
	if note && !existing {
		var b strings.Builder
		fmt.Fprintf(&b, "The fail-to-pass check of merged ticket %s, %s: %s\n\n", v.Ticket, redact.span(t.Title), v.said())
		if v.Pull == "" {
			b.WriteString("- Pull request: the records name none\n")
		} else {
			fmt.Fprintf(&b, "- Pull request: %s\n", redact.span(v.Pull))
		}
		b.WriteString(v.facts(redact))
		if v.Folder != "" {
			fmt.Fprintf(&b, "- The commands' output: %s, on the machine that ran them\n", redact.span(v.Folder))
		}
		out.Note = &FailToPassNote{Title: "Fail-to-pass check of " + v.Ticket + ": " + v.heading(), Body: b.String()}
	}
	return out
}

// Untold is what of a verdict's telling was not written yet; the zero value
// where nothing is left.
func (v *FailToPassVerdict) Untold(t *ticket.Ticket, redact FailToPassRedact) FailToPassTelling {
	left := TellFailToPass(v, t, redact)
	if !v.CommentedAt.IsZero() {
		left.Comment = ""
	}
	if !v.NotedAt.IsZero() {
		left.Note = nil
	}
	return left
}

// Owes is whether something of the verdict may be left to tell, by its file
// alone. Its ticket may still say that no note is (Untold).
func (v *FailToPassVerdict) Owes() bool {
	comment, note := v.tells()
	return comment && v.CommentedAt.IsZero() || note && v.NotedAt.IsZero()
}

// Commented keeps in ticket id's verdict that its comment was written now, and
// Noted that its note was, as the note of the ID note.
func (f *FailToPass) Commented(id string) error {
	return f.tell(id, func(v *FailToPassVerdict) { v.CommentedAt = f.clock() })
}

func (f *FailToPass) Noted(id, note string) error {
	return f.tell(id, func(v *FailToPassVerdict) { v.NotedAt, v.Note = f.clock(), note })
}

// tell makes a change to what ticket id's verdict says was told of it.
func (f *FailToPass) tell(id string, change func(v *FailToPassVerdict)) error {
	v, err := ReadFailToPassVerdict(f.Paths, f.Charter.Project, id)
	switch {
	case err != nil:
		return err
	case v == nil:
		return fmt.Errorf("ticket %s has no verdict of the fail-to-pass check, so nothing of it was told", id)
	}
	change(v)
	return f.writeVerdict(v)
}

// MachineNote builds the outstanding note from the group's saved facts.
func (g FailToPassGroupNight) MachineNote(redact FailToPassRedact) *FailToPassNote {
	if len(g.Pending) == 0 {
		return nil
	}
	share := g.FailToPassShare
	var b strings.Builder
	fmt.Fprintf(&b, "The machine test of repository %s did not pass, so none of its merged tickets with these settings was checked, and they wait. A machine test runs the repository's test commands on a merged ticket's own commit, where its gate saw them pass, so the machine may no longer be able to run them. It is made again each night. ", redact.span(share.Repository))
	if onlyCut(g.Pending) {
		b.WriteString("Another interruption brings no note. A failure with a known cause will be reported.\n\n")
	} else {
		b.WriteString("There will be no further note until one with these settings has passed.\n\n")
	}
	fmt.Fprintf(&b, "- The builders' preset: %s\n", redact.span(share.Preset))
	if len(share.ExtraEnv) > 0 {
		b.WriteString("- Their extra variables: " + redact.spans(slices.Sorted(maps.Keys(share.ExtraEnv))) + "\n")
	}
	if share.AppleBuildTools {
		b.WriteString("- Apple's build tools are on (`apple_build_tools`)\n")
	}
	for _, try := range g.Pending {
		fmt.Fprintf(&b, "- In the night of %s, on ticket %s's commit `%s`: ", try.Night, try.Ticket, shortCommit(try.Commit))
		if len(try.Commands) > 0 {
			b.WriteString(redact.commandsSaid(try.Commands, "nights.json"))
		} else if try.Cut {
			b.WriteString("the process ended before the test did, so how its commands ended is not known")
		} else {
			b.WriteString("no test command was run")
			if try.Reason != "" || try.ReasonTooLong {
				b.WriteString(", for " + redact.keptSpan(try.Reason, try.ReasonTooLong))
			}
		}
		if try.Folder != "" || try.FolderTooLong {
			b.WriteString("; its output is in " + redact.keptSpan(try.Folder, try.FolderTooLong) + " on that machine")
		}
		b.WriteString("\n")
	}
	return &FailToPassNote{Title: "Fail-to-pass check: a machine test did not pass, and merged tickets wait", Body: b.String()}
}

// MachineNoted keeps that the note of a group's failed machine tests was
// written (MachineNote).
func (f *FailToPass) MachineNoted(share FailToPassShare) error {
	n, err := f.begun()
	if err != nil {
		return err
	}
	g := n.group(share)
	if g == nil || len(g.Pending) == 0 {
		return errors.New("the group has no failed machine test awaiting a note")
	}
	g.Told, g.ToldCut, g.Pending = true, onlyCut(g.Pending), nil
	return n.write(f.Paths, f.Charter.Project)
}

// FailToPassTold is one comment or one note that was written, with what it told
// as the check's files held it then.
type FailToPassTold struct {
	// Verdict is the verdict that was told, nil where Group's failed machine
	// tests were.
	Verdict *FailToPassVerdict
	Group   *FailToPassGroupNight
	// Note is the note's ID, "" where a verdict's comment was written.
	Note string
}

// FailToPassMarked is what became of the mark of something told.
type FailToPassMarked string

const (
	// ToldMarked is a mark that stands in the file.
	ToldMarked FailToPassMarked = "marked"
	// ToldLockHeld is the machine's lock held by another: nothing is marked, and
	// a later try may.
	ToldLockHeld FailToPassMarked = "the machine's lock is held"
	// ToldReplaced is a file that no longer holds what was told, so that there
	// is nothing to mark.
	ToldReplaced FailToPassMarked = "what was told is not there any more"
)

// MarkFailToPassTold marks in a project's files of the check that told was
// written. It takes the machine's lock for an instant, since a call of Work
// writes the same files, and leaves the lock's text as it is, which goes on
// naming the last call. It marks the file as it stands then, and only where
// that holds what was told: another failure that took its place is still to be
// told.
func MarkFailToPassTold(p config.Paths, project string, told FailToPassTold) (FailToPassMarked, error) {
	lock, _, err := locks.Take(p.FailToPassLock(), workLockWhat, locks.FewTries(lockWait))
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ToldLockHeld, nil
	}
	if err != nil {
		return "", err
	}
	defer lock.Close()
	f := &FailToPass{Paths: p, Charter: &charter.Charter{Project: project}}
	if told.Verdict == nil {
		return f.markGroup(*told.Group)
	}
	return f.markVerdict(told.Verdict, told.Note)
}

func (f *FailToPass) markGroup(told FailToPassGroupNight) (FailToPassMarked, error) {
	n, err := ReadFailToPassNights(f.Paths, f.Charter.Project)
	if err != nil {
		return "", err
	}
	if n == nil {
		return ToldReplaced, nil
	}
	g := n.group(told.FailToPassShare)
	if g == nil || len(g.Pending) == 0 || (FailToPassTold{Group: g}).Facts() != (FailToPassTold{Group: &told}).Facts() {
		return ToldReplaced, nil
	}
	return ToldMarked, f.MachineNoted(told.FailToPassShare)
}

func (f *FailToPass) markVerdict(told *FailToPassVerdict, note string) (FailToPassMarked, error) {
	v, err := ReadFailToPassVerdict(f.Paths, f.Charter.Project, told.Ticket)
	if err != nil {
		return "", err
	}
	if v == nil || (FailToPassTold{Verdict: v}).Facts() != (FailToPassTold{Verdict: told}).Facts() {
		return ToldReplaced, nil
	}
	if note == "" {
		return ToldMarked, f.Commented(told.Ticket)
	}
	return ToldMarked, f.Noted(told.Ticket, note)
}

// FailToPassFacts are the facts of something told, as the check's files hold
// them: a verdict but for what its file says was told of it, or a group with
// its failed machine tests. What has the same facts is the same thing, whatever
// words it was told in, and what took its place has others.
type FailToPassFacts string

// Facts are what a mark compares.
func (t FailToPassTold) Facts() FailToPassFacts {
	var facts any
	if t.Verdict != nil {
		v := *t.Verdict
		v.CommentedAt, v.NotedAt, v.Note = time.Time{}, time.Time{}, ""
		facts = v
	} else {
		facts = FailToPassGroupNight{FailToPassShare: t.Group.FailToPassShare, Pending: t.Group.Pending}
	}
	raw, err := encodeKept(facts)
	if err != nil {
		// Both were read from a file that holds them so: neither can fail.
		panic(err)
	}
	return FailToPassFacts(raw)
}

// The bounds of what a comment or a note names. A comment and a note go into
// the records of every machine, and a branch can lay over any number of files
// by names of any length.
const (
	toldRunes = 200
	toldItems = 20
)

// FailToPassRedact removes secrets from a text. A nil function leaves the text
// alone. It is given each text whole, as it was found: a cut leaves the first
// part of a secret, which nothing knows for one, and a token that stands over
// two lines is known by its form only while it does.
type FailToPassRedact func(string) string

// whole is text with its secrets removed and its line breaks kept. A text that
// holds one still once it is one line, broken by what oneLine takes out, is
// that line with the secret removed.
func (redact FailToPassRedact) whole(text string) string {
	if redact == nil {
		return text
	}
	text = redact(text)
	if line := oneLine(text); redact(line) != line {
		return redact(line)
	}
	return text
}

// line is text for a person: its secrets removed, then made one line that
// prints, then cut.
func (redact FailToPassRedact) line(text string) string {
	return clipRunes(oneLine(redact.whole(text)), toldRunes, "...")
}

func boundedLine(text string) string { return FailToPassRedact(nil).line(text) }

// keptRunes is how long a text that saasy did not write may be for the check's
// files to keep it, and tooLongToKeep the words for a longer one where it is
// told. The files hold no such words, which a text could hold too, but a value
// beside the text.
const (
	keptRunes     = 4096
	tooLongToKeep = "(too long to keep, over 4096 characters)"
)

// kept is text as a file of the check's keeps it until it is told: whole, or
// nothing of it and tooLong, since the end of a part could be the start of a
// secret. A text with nothing that prints is kept as none.
func (redact FailToPassRedact) kept(text string) (kept string, tooLong bool) {
	// Asked of the text as it came, and again without its secrets, since what
	// stands in a secret's place can be longer.
	if utf8.RuneCountInString(text) > keptRunes {
		return "", true
	}
	// JSON's text is not any bytes, as an error's may be.
	text = strings.ToValidUTF8(redact.whole(text), string(utf8.RuneError))
	switch {
	case utf8.RuneCountInString(text) > keptRunes:
		return "", true
	case oneLine(text) == "":
		return "", false
	}
	return text, false
}

// isKept is whether text and tooLong are what kept gives.
func isKept(text string, tooLong bool) bool {
	if tooLong {
		return text == ""
	}
	kept, over := FailToPassRedact(nil).kept(text)
	return kept == text && !over
}

// keptSpan is what kept gave as it is told (span).
func (redact FailToPassRedact) keptSpan(text string, tooLong bool) string {
	if tooLong {
		return tooLongToKeep
	}
	return redact.span(text)
}

// span is text that saasy did not write as a code span: one printable line
// with no backtick, cut to a bound, so that it reads as a name and never as
// saasy's own words. Text with nothing left to show is said so, since two
// backticks with nothing between them would open a span and not make one.
func (redact FailToPassRedact) span(text string) string {
	text = redact.line(text)
	if text == "" {
		return "(a name with nothing that prints)"
	}
	return "`" + text + "`"
}

// spans is list as code spans, cut to a bound with how many more there are.
func (redact FailToPassRedact) spans(list []string) string {
	said := make([]string, 0, toldItems+1)
	for i, text := range list {
		if i == toldItems {
			said = append(said, fmt.Sprintf("and %d more", len(list)-toldItems))
			break
		}
		said = append(said, redact.span(text))
	}
	return strings.Join(said, ", ")
}

// said is a verdict in a sentence or two.
func (v *FailToPassVerdict) said() string {
	name := string(v.Verdict)
	if v.Verdict == FailToPassFinding {
		name = "a finding"
	}
	if cause := v.decidedBy(); cause != "" {
		return name + ". " + cause
	}
	return name
}

// decidedBy is what decided a verdict, in a sentence or two of its own, "" for
// a verdict that is none of them.
func (v *FailToPassVerdict) decidedBy() string {
	const base = "on the code from before the change, with the ticket's test files laid over it"
	switch v.Verdict {
	case FailToPassMet:
		return "At least one test command failed " + base + ", as tests of the change should. A build that fails there counts too."
	case FailToPassFinding:
		return "Every test command passed " + base + ", so nothing shows that the tests need the change."
	case FailToPassSkipped:
		return "There was nothing to judge: " + string(v.Skip) + "."
	case FailToPassNotJudged:
		if v.Cannot == "" {
			return "No test command failed " + base + ", and not every one ran to its end."
		}
		return v.Cannot.said()
	case FailToPassMachine, FailToPassBound, FailToPassCaller, FailToPassNone:
	}
	return ""
}

// heading is a verdict that brings a note, in a few words for the note's
// title.
func (v *FailToPassVerdict) heading() string {
	switch {
	case v.Verdict == FailToPassFinding:
		return "nothing shows that its tests need the change"
	case v.Cannot == CannotMachine:
		return fmt.Sprintf("not judged, the machine's faults on %d nights", nightsAllowed)
	}
	return "not judged, a test command timed out"
}

// said is why a merged ticket cannot be judged, as a comment says it.
func (c FailToPassCannot) said() string {
	switch c {
	case CannotMergedUnknown:
		return "The records do not say which commit was merged, so no run's commit is known to be it."
	case CannotEarlierMerged:
		return "The commit that was merged is an earlier run's, not the last one whose gate passed, and only the last is kept to be checked."
	case CannotUngatedMerged:
		return "The commit that was merged is of a run whose gate failed or never ended."
	case CannotNoRunMade:
		return "The commit that was merged was made by no run."
	case CannotCopyGone:
		return "This machine's own copy of the run's record is gone, and no commit to run is taken from the shared records."
	case CannotNotHeld:
		return "The commit that was merged is no longer held on this machine as one its gate passed."
	case CannotNoBuilder:
		return "The run's Builder is no longer in the charter, so its commands' settings are not known."
	case CannotSettings:
		return "The gate's settings on the code from before the change cannot be used."
	case CannotMachine:
		return fmt.Sprintf("On %d nights the machine's own faults, or the check's time limit, kept the check from an answer, and it is not tried again.", nightsAllowed)
	}
	return string(c)
}

// said is how a test command ended.
func (c FailToPassCommand) said() string {
	switch {
	case c.End == gate.BaseFailed:
		return "failed"
	case c.End == gate.BasePassed:
		return "passed"
	case c.End == gate.BaseTimedOut:
		return "timed out at the time limit of one check, which the Chief can raise"
	case c.End == gate.BaseUnjudged && c.Mend == gate.MenderWork:
		return "was ended by a signal"
	case c.End == gate.BaseUnjudged:
		return "could not be judged, for a cause of the machine's"
	case c.End == gate.BaseNotRun:
		return "was never started, for a cause of the machine's"
	}
	return string(c.End)
}

// commandsOf is a gate's test commands as a verdict holds them, nil for none.
func commandsOf(commands []gate.BaseCommand) []FailToPassCommand {
	var out []FailToPassCommand
	for _, c := range commands {
		out = append(out, FailToPassCommand{Line: c.Line, End: c.End, Mend: c.Mender()})
	}
	return out
}

// Keep every command that could explain the verdict. Only passes can be
// omitted, even where the failures alone outnumber the usual limit.
func (redact FailToPassRedact) commandsSaid(commands []FailToPassCommand, file string) string {
	var said []string
	for _, c := range commands {
		if c.End != gate.BasePassed {
			said = append(said, redact.keptSpan(c.Line, c.LineTooLong)+" "+c.said())
		}
	}
	for _, c := range commands {
		if len(said) >= toldItems {
			break
		}
		if c.End == gate.BasePassed {
			said = append(said, redact.keptSpan(c.Line, c.LineTooLong)+" "+c.said())
		}
	}
	if left := len(commands) - len(said); left > 0 {
		said = append(said, fmt.Sprintf("and %d more (the full list is in %s)", left, file))
	}
	return strings.Join(said, "; ")
}

// facts are what a verdict's file holds of the run on the base, a line each: a
// verdict with no command run has none of them.
func (v *FailToPassVerdict) facts(redact FailToPassRedact) string {
	var b strings.Builder
	if v.Reason != "" || v.ReasonTooLong {
		fmt.Fprintf(&b, "- On the last night: %s\n", redact.keptSpan(v.Reason, v.ReasonTooLong))
	}
	if len(v.LaidOver) > 0 {
		fmt.Fprintf(&b, "- Test files: %s", redact.spans(v.LaidOver))
		if len(v.LaidOver) > toldItems {
			b.WriteString(" (the full list is in the verdict's file)")
		}
		b.WriteByte('\n')
	}
	if len(v.Commands) > 0 {
		fmt.Fprintf(&b, "- Test commands: %s\n", redact.commandsSaid(v.Commands, "the verdict's file"))
	}
	if len(v.AppleBuildTools) > 0 {
		fmt.Fprintf(&b, "- %s\n", policy.AppleToolsSaid(redact.span))
	}
	return b.String()
}
