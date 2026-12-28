package run

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What a status says of the fail-to-pass check: what a night did, by the
// check's own files alone, and what waits, by a look at the merged tickets.
// Both only read, and take no lock.

// FailToPassLastNight is what the night that began last did. A night may have
// begun before its hours, at a person's request, and may go on.
type FailToPassLastNight struct {
	// Night is the date it starts on, and BeganAt when its first call began.
	Night   string    `json:"night"`
	BeganAt time.Time `json:"began_at"`
	// Unfinished means the file marks work whose end is still outstanding.
	// The mark can outlive the process, so only the lock says what is running.
	Unfinished bool `json:"unfinished,omitempty"`
	// MachineTests are the groups' tests made this night, and Verdicts those
	// given since its work began, the one that ended first ahead.
	MachineTests []FailToPassTested `json:"machine_tests"`
	Verdicts     []FailToPassGiven  `json:"verdicts"`
	// Lost are the tickets whose check the machine kept from a verdict.
	Lost []string `json:"lost"`
}

// FailToPassTested is a group's machine test of a night: what the group shares,
// its extra variables by their names, and how the test ended.
type FailToPassTested struct {
	Repository      string               `json:"repository"`
	Preset          string               `json:"preset"`
	ExtraEnv        []string             `json:"extra_env"`
	AppleBuildTools bool                 `json:"apple_build_tools"`
	End             FailToPassMachineEnd `json:"end"`
}

// FailToPassGiven is a verdict with its cause: Skip for one skipped, and for one
// not judged Cannot with its Reason, or how each of Commands ended.
type FailToPassGiven struct {
	Ticket        string              `json:"ticket"`
	Verdict       FailToPassEnd       `json:"verdict"`
	Skip          gate.BaseSkip       `json:"skipped_for,omitempty"`
	Cannot        FailToPassCannot    `json:"cannot_judge,omitempty"`
	Reason        string              `json:"reason,omitempty"`
	ReasonTooLong bool                `json:"reason_too_long,omitempty"`
	Commands      []FailToPassCommand `json:"commands"`
	EndedAt       time.Time           `json:"ended_at"`
}

// Began tells whether work of the night of a date began, of the last two nights
// in which any did. No night at all is nil.
func (n *FailToPassNights) Began(night string) bool {
	return n != nil && (n.Night == night || n.NightBefore == night)
}

// LastNight is what the night of the project's nights n did, with why each
// verdict's file that could not be read is not in it.
func (n *FailToPassNights) LastNight(p config.Paths, project string) (FailToPassLastNight, []error) {
	last := FailToPassLastNight{Night: n.Night, BeganAt: n.BeganAt, Unfinished: n.Working != nil, MachineTests: []FailToPassTested{}, Verdicts: []FailToPassGiven{}, Lost: []string{}}
	for _, g := range n.Groups {
		if g.Test == "" {
			// Kept from an earlier night, for a note or against a second one.
			continue
		}
		env := slices.AppendSeq([]string{}, maps.Keys(g.ExtraEnv))
		slices.Sort(env)
		last.MachineTests = append(last.MachineTests, FailToPassTested{Repository: g.Repository, Preset: g.Preset, ExtraEnv: env, AppleBuildTools: g.AppleBuildTools, End: g.Test})
	}
	for id, nights := range n.Tickets {
		if slices.Contains(nights, n.Night) {
			last.Lost = append(last.Lost, id)
		}
	}
	slices.Sort(last.Lost)
	names, err := recordNames(p.FailToPass(project))
	if err != nil {
		return last, []error{fmt.Errorf("the fail-to-pass check's folder: %w", err)}
	}
	// The file holds a command's line as the gate ran it, a token in it too.
	redact := FailToPassRedact(Secrets{}.Redact)
	var unread []error
	for _, id := range names {
		if !ticket.ValidID(id) {
			continue
		}
		v, err := ReadFailToPassVerdict(p, project, id)
		if err != nil {
			unread = append(unread, err)
			continue
		}
		if v == nil || v.EndedAt.Before(n.BeganAt) {
			continue
		}
		commands := append([]FailToPassCommand{}, v.Commands...)
		for i := range commands {
			commands[i].Line = redact.whole(commands[i].Line)
		}
		last.Verdicts = append(last.Verdicts, FailToPassGiven{
			Ticket: id, Verdict: v.Verdict, Skip: v.Skip, Cannot: v.Cannot, Reason: redact.whole(v.Reason), ReasonTooLong: v.ReasonTooLong,
			Commands: commands, EndedAt: v.EndedAt,
		})
	}
	slices.SortFunc(last.Verdicts, func(a, b FailToPassGiven) int {
		return cmp.Or(a.EndedAt.Compare(b.EndedAt), cmp.Compare(a.Ticket, b.Ticket))
	})
	return last, unread
}

// Said is the verdict as a list names it, with what decided it, in the words
// that a ticket is told it in, and how each test command ended.
func (g FailToPassGiven) Said() string {
	said := string(g.Verdict)
	if by := (&FailToPassVerdict{Verdict: g.Verdict, Skip: g.Skip, Cannot: g.Cannot}).decidedBy(); by != "" {
		said += ": " + by
	}
	if g.Reason != "" || g.ReasonTooLong {
		said += " On the last night: " + FailToPassRedact(nil).keptSpan(g.Reason, g.ReasonTooLong) + "."
	}
	if len(g.Commands) > 0 {
		said += " Test commands: " + FailToPassRedact(nil).commandsSaid(g.Commands, "the verdict's file") + "."
	}
	return said
}

// Said is the machine test's group and its end as a list names it.
func (t FailToPassTested) Said() string {
	said := oneLine(t.Repository) + ", preset " + oneLine(t.Preset)
	if len(t.ExtraEnv) > 0 {
		said += ", with " + FailToPassRedact(nil).spans(t.ExtraEnv)
	}
	if t.AppleBuildTools {
		said += ", with Apple's build tools"
	}
	if t.End == MachineTestNone {
		return said + ": none passed, so its tickets wait for the next night"
	}
	return said + ": " + string(t.End)
}

// FailToPassWaiting counts a project's merged tickets that have no verdict.
type FailToPassWaiting struct {
	// Waiting are those that the check is to judge here, and LostANight those of
	// them that the machine kept from their verdict on a night so far, nil where
	// the file that says so could not be read.
	Waiting    int  `json:"waiting"`
	LostANight *int `json:"lost_a_night,omitempty"`
	// NotKnown are those a read of which failed, the first for NotKnownWhy, and
	// Elsewhere those whose merged commit another machine's run made.
	NotKnown    int    `json:"not_known"`
	NotKnownWhy string `json:"not_known_why,omitempty"`
	Elsewhere   int    `json:"elsewhere"`
}

// CountFailToPass looks at the merged tickets of the charter's project, as a
// night's call does, and counts them, by nights, the project's file of the
// nights, where it was read. unread are the records' files that could not be.
// The error is a context that ended, or records that cannot be listed.
func CountFailToPass(ctx context.Context, p config.Paths, cfg *config.Config, ch *charter.Charter, nights *FailToPassNights, nightsRead bool) (count FailToPassWaiting, unread []FailToPassUnread, err error) {
	f := &FailToPass{Paths: p, Config: cfg, Charter: ch, Records: ticket.Store{Dir: p.Records(ch.Project)}, Machine: config.Machine(), Redact: Secrets{}.Redact}
	night, err := f.Night(ctx)
	if err != nil {
		return count, nil, err
	}
	return night.count(nights, nightsRead, f.Redact), night.Unread, nil
}

func (n FailToPassNight) count(nights *FailToPassNights, nightsRead bool, redact FailToPassRedact) FailToPassWaiting {
	c := FailToPassWaiting{Waiting: len(n.Due) + len(n.Unrun), NotKnown: len(n.NotKnown), Elsewhere: len(n.Elsewhere)}
	if nightsRead {
		lost := 0
		for _, t := range slices.Concat(n.Due, n.Unrun) {
			if nights != nil && len(nights.Tickets[t.Ticket.ID]) > 0 {
				lost++
			}
		}
		c.LostANight = &lost
	}
	for _, u := range n.Unread {
		if u.merged {
			c.NotKnown++
		}
	}
	if err := n.notKnown(); err != nil {
		c.NotKnownWhy = redact.line(err.Error())
	}
	return c
}
