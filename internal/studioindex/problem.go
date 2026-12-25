package studioindex

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// Kind names what a problem is, so that a caller decides what to refuse and
// what to warn of without reading its words.
type Kind string

const (
	// Unreadable is a file or folder that could not be read or opened as a
	// plain one: gone, special, over the size read, a SKILL.md that is a
	// folder, or a folder that is a link, the studio's own among them.
	Unreadable Kind = "unreadable"
	// Link is a link where an entry, a plain file or folder, belongs, a skill,
	// its SKILL.md, or a folder of skills among them.
	Link Kind = "link"
	// UnprintableName is an entry whose name holds a character that draws
	// nothing (cli.Unseen).
	UnprintableName Kind = "unprintable-name"
	// NotAnID is a decision's file or a track's folder whose name is not its
	// ID, or an ended entry's, a merged track's successor's, or a rule's ID
	// in a broken form; a living spec's code, or a retired entry's, in no
	// code's form, a candidate's ID in a living spec; or a spec change's ID
	// in a broken form, a candidate's where a statement's belongs among them.
	NotAnID Kind = "not-an-id"
	// NotPlain is text another reader would take otherwise than saasy does:
	// not UTF-8, a control character, front matter missing, not closed, or not
	// plain key: value lines, a key given twice, a value written in YAML's
	// syntax for anything but one plain scalar, a list that is not one line of
	// plain values, a living spec's naming its line; a text of the plan or
	// the ended list that is not one line; or a SKILL.md the skill parser
	// refuses for its form, a key it does not take or a shell block among it.
	NotPlain Kind = "not-plain"
	// UnknownField is a field or a key the format does not have, a key of a
	// TOML file in capitals among them, a living spec's field or a retired
	// codes' list's key; a sub-item of a spec change's item that is none of
	// its labels, or one its word does not take; or a table or a key of the
	// project's rules' roles that is not of its form.
	UnknownField Kind = "unknown-field"
	// MissingField is a field the format requires, missing or empty: a
	// living spec's field or level-two heading, a retired entry's part, or a
	// spec change item's sub-item or the text after its label; the ID of one
	// of the project's rules; or the ID or the roles of a rule's table.
	MissingField Kind = "missing-field"
	// UnknownValue is a value outside the ones its field takes: a status, an
	// ending, yes or no, a date that is no real day or no date alone, a
	// field the track's status does not take, a living spec's last-number
	// that is no whole number, or, in a rule's table, an ID that is no text,
	// roles that are no list of one or more, or a role saasy does not have.
	UnknownValue Kind = "unknown-value"
	// NoHeading is a file with no first heading to take its title from, or a
	// living spec whose first heading is no title, of level one.
	NoHeading Kind = "no-heading"
	// NameTaken is an ID another one has: a decision's short name another
	// decision's, an ended entry's a live track's, or a rule's one that a rule
	// of saasy's own has or had, or in their form, opening with their prefix;
	// a living spec's code another spec's, the examples', or a retired one; or
	// a skill's name another skill handed to the same role has, a built-in one
	// among them.
	NameTaken Kind = "name-taken"
	// Twice is one thing given twice: a track placed twice in the plan, or
	// an ID in two ended entries or on two rules; a rule's table, or a role in
	// one; a living spec's heading or a statement's ID, in one spec or across
	// the studio, or a code in the retired codes' list; or a spec change's ID
	// or an item's sub-item.
	Twice Kind = "twice"
	// NamesItself is a decision whose revises, or a track whose depends-on,
	// names its own ID.
	NamesItself Kind = "names-itself"
	// Cycle is a decision or a track in a cycle of revisions or of
	// dependencies.
	Cycle Kind = "cycle"
	// BadDependency is an ID in a track's depends-on that is no live track.
	BadDependency Kind = "bad-dependency"
	// OpenedDependsOn is an opened track whose depends-on still names one.
	OpenedDependsOn Kind = "opened-depends-on"
	// NoEndedRow is a track's builds-on, or a closed or dropped track's
	// folder, with no matching entry in the ended list.
	NoEndedRow Kind = "no-ended-row"
	// WaitingDeletion is a closed or dropped track's folder whose ended entry
	// is there, waiting for the folder's deletion.
	WaitingDeletion Kind = "waiting-deletion"
	// MissingFile is a file the format requires that is missing: the plan,
	// where the tracks' folder exists.
	MissingFile Kind = "missing-file"
	// SyncedUnread is a plan or an ended list of the last synced commit that
	// does not read as its TOML, so that nothing of it is compared, which the
	// sync warns of.
	SyncedUnread Kind = "synced-unread"
	// Shape is a file laid out otherwise than its format: a plan or an ended
	// list that does not read as its TOML, a plan holding releases and
	// stages at its top at once, a rule item's opening; a living spec's
	// level-two heading none of the template's or out of its order, a block
	// out of place before it, a retired codes' list that does not read as its
	// TOML, a folder of the specs' folder no S-number names; a spec change
	// that is no list; a project's rule that no longer reads as its one item
	// once it is apart from its file; the rules' roles that do not read as
	// their TOML; or a skill whose name is not its folder's.
	Shape Kind = "shape"
	// PlacesNothing is a placement in the plan naming no track's folder.
	PlacesNothing Kind = "places-nothing"
	// NotPlaced is a live track the plan does not place.
	NotPlaced Kind = "not-placed"
	// WrongSection is a track placed in a section that does not take its
	// status.
	WrongSection Kind = "wrong-section"
	// OutOfOrder is a track placed above one it depends on, Explorations'
	// tracks out of ID order, or an ended entry before one whose ID sorts
	// first.
	OutOfOrder Kind = "out-of-order"
	// RevisesNothing is an ID in a decision's revises that names no decision
	// of the folder.
	RevisesNothing Kind = "revises-nothing"
	// NotMarkedRevised is a decision another one revises whose status is
	// intact.
	NotMarkedRevised Kind = "not-marked-revised"
	// ReviserUnnamed is a decision another one revises whose status line
	// does not name its reviser.
	ReviserUnnamed Kind = "reviser-unnamed"
	// NoReviser is a decision revised or superseded that no decision's
	// revises names.
	NoReviser Kind = "no-reviser"
	// Removed is an ID the last synced commit holds and the studio lacks: a
	// decision's, a track's folder with no ended entry, or an ended entry's;
	// a living spec removed before its statements moved and its code was
	// retired, or a code its retired codes' list holds.
	Removed Kind = "removed"
	// WriteFailed is an index or the board that could not be written.
	WriteFailed Kind = "write-failed"
	// StagedOtherwise is a file a check read that git stages otherwise than
	// it stands, the file still holding the bytes the check read: a rule of
	// .gitattributes changed them, or an ignore rule left the file out.
	StagedOtherwise Kind = "staged-otherwise"
	// ChangedSince is a file a check judges added, removed, or changed
	// between the check and the staging, or a skill it read for its name
	// alone changed there.
	ChangedSince Kind = "changed-since"
	// TooManyEntries is a folder holding more entries than a read of it from
	// a commit takes: committed so, it could not be read back.
	TooManyEntries Kind = "too-many-entries"
	// StatementForm is a living spec's statement, or a block among or inside
	// its statements, outside the statements' form: an item under a heading
	// that holds statements that is none, a statement's ID in bold outside
	// the statements, a statement holding a block but its paragraph and its
	// sub-items, a Test: line missing or in no test's form; or a spec
	// change's item, or the statement its Text: holds, outside theirs.
	StatementForm Kind = "statement-form"
	// NumberReused is a statement number given again: a spec's last-number
	// lowered since the last synced commit, a statement of its code numbered
	// above its last-number, or one new since that commit numbered at or
	// below its last-number there.
	NumberReused Kind = "number-reused"
	// Renamed is a living spec the last synced commit holds whose name or code
	// changed since.
	Renamed Kind = "renamed"
	// OtherCode is a statement of a code not its spec's that did not move
	// there at a split: one the last synced commit lacks, or whose code is
	// neither a spec's nor a retired one; or a spec change's candidate of
	// another code than its spec's.
	OtherCode Kind = "other-code"
	// TestOwed is a statement whose Test: line names the backlog ticket that
	// adds its test, which the sync warns of.
	TestOwed Kind = "test-owed"
	// OldPlace is something still kept where the studio's layout no longer has
	// it: files in the criteria's old folder, or the heading the project's
	// rules once stood under in the handbook.
	OldPlace Kind = "old-place"
	// NoRoles is a rule of the project's with no table in the roles' file, so
	// that no role is given it.
	NoRoles Kind = "no-roles"
	// NoRule is a table of the roles' file whose ID no rule of the project's
	// has.
	NoRule Kind = "no-rule"
	// PastLimit is a file a sync's commit adds or changes that is past its
	// tier's lines or characters in the budgets, a SKILL.md it adds or changes
	// past the bytes saasy reads of one, or the board the sync wrote past its
	// tier, named by the plan it is made from.
	PastLimit Kind = "past-limit"
	// LongName is a file's or a folder's name the last synced commit does not
	// hold that is longer than a name new to the studio may be.
	LongName Kind = "long-name"
	// CitesHistory is a file of the studio's current text that holds a commit
	// hash or a pull request number (Citations), which the sync warns of.
	CitesHistory Kind = "cites-history"
	// NotInSpec is what a spec change names that its living spec never gave:
	// a Changed or Removed statement of the spec's code numbered above its
	// last-number, or of another code standing nowhere in it; or an Under:
	// naming no heading that holds statements or stands beneath one, or one
	// two such headings share.
	NotInSpec Kind = "not-in-spec"
)

// Problem is one thing a builder found wrong: its kind, the file it is in by
// its path from the studio's top ("." for the studio's own folder), what is
// wrong, and how to mend it. Text quotes, as Go's %q does, each name and
// value it takes from the studio; the words of an error it repeats are the
// error's. A caller writes every part out (cli.WrittenOut) as it prints it.
type Problem struct {
	Kind Kind   `json:"kind"`
	File string `json:"file"`
	Text string `json:"problem"`
	Mend string `json:"mend"`
}

// String is the problem on one line, its file quoted and every part written
// out (cli.WrittenOut), so that no character of a name reaches a terminal
// raw.
func (p Problem) String() string {
	return cli.WrittenOut(fmt.Sprintf("%q: %s; %s", p.File, p.Text, p.Mend))
}

// problem is a problem with no file yet: the builder that finds it in an
// entry sets the entry's.
func problem(kind Kind, mend, format string, args ...any) *Problem {
	return &Problem{Kind: kind, Text: fmt.Sprintf(format, args...), Mend: mend}
}

// unreadable is the problem of a file or folder that could not be read, in
// its error's own words, the path an error names taken off: the problem
// names its file, quoted.
func unreadable(err error) *Problem {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return problem(Unreadable, "make it a plain file or folder that can be read, or take it out", "it could not be read: %v", err)
}

// unopened is the problem of a studio whose own folder could not be opened
// as a plain one, whichever builder met it: the studio's, named by dir.
func unopened(dir string, err error) *Problem {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	p := problem(Unreadable, fmt.Sprintf("make the studio's folder, %s, a plain folder saasy can open, not a link", cli.WrittenOut(dir)), "the studio's folder could not be opened as a plain folder: %s", cli.WrittenOut(err.Error()))
	p.File = "."
	return p
}
