package tally

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// EvaluationsDir is the studio's folder of the evaluations' records, each a
// Markdown file named by the day its counts were taken, which the tally reads
// by their names alone and never opens.
const EvaluationsDir = config.StudioEvaluationsDir

// Evaluation is the last evaluation the studio's records name: Day, the latest
// day a record of EvaluationsDir is named by, "" for none; Names, every record
// of that day, one evaluation together; Before, the latest day of a record
// before Day, "" for none; and NoFolder, where the studio holds no such
// folder, which is no evaluation too.
type Evaluation struct {
	Day      string   `json:"day"`
	Names    []string `json:"names"`
	Before   string   `json:"before"`
	NoFolder bool     `json:"no_folder,omitempty"`
}

// unread is why a name in EvaluationsDir is no evaluation's record and is
// named: unreadLink, a link; unreadFolder, a folder; unreadKind, neither a
// regular file nor either of those; and unreadName, a regular file whose
// name is not a record's (recordDay).
type unread int

const (
	unreadLink unread = iota + 1
	unreadFolder
	unreadKind
	unreadName
)

// words are the reason's words, the one place they are built.
func (why unread) words() string {
	switch why {
	case unreadLink:
		return "it is a link, and a record is a file the folder holds itself, so it is not read"
	case unreadFolder:
		return "it is a folder, and a record is a file, so it is not read"
	case unreadKind:
		return "it is not a regular file, so it is no evaluation's record and is not read"
	case unreadName:
		return "its name is not <YYYY-MM-DD>-<words>.md with a date that is a day, so it is no evaluation's record and is not read"
	}
	return ""
}

// recordDay is the day of the evaluation's record named name: the date its
// name leads with, where it is <YYYY-MM-DD>-<words>.md, its words not empty
// and its date a day on the calendar; "" for any other name.
func recordDay(name string) string {
	stem, md := strings.CutSuffix(name, ".md")
	if !md || len(stem) <= len(time.DateOnly)+1 || stem[len(time.DateOnly)] != '-' {
		return ""
	}
	day := stem[:len(time.DateOnly)]
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return ""
	}
	return day
}

// isRecord reports whether path, from the studio's top, names an
// evaluation's record: a name directly in EvaluationsDir that recordDay
// reads.
func isRecord(path string) bool {
	name, in := strings.CutPrefix(path, EvaluationsDir+"/")
	return in && !strings.Contains(name, "/") && recordDay(name) != ""
}

// readEvaluations is the last evaluation the studio at studio names, read
// from the names in its EvaluationsDir alone, never a file's content, and the
// words of each name it does not read. The folder is reached through a root
// of the studio, as the tables are: a link on the way that stays inside the
// studio is followed, and one that leads out of it refuses the tally. Each
// regular file named <YYYY-MM-DD>-<words>.md, its date a day, is a record of
// that day; the folder's index.md is passed over unnamed; and any other name,
// a link, a folder, or another kind of file is named and not read. A missing
// folder is no evaluation, said by NoFolder; one that cannot be listed refuses
// the tally.
func readEvaluations(studio string) (Evaluation, []string, error) {
	root, err := os.OpenRoot(studio)
	if err != nil {
		return Evaluation{}, nil, err
	}
	defer root.Close()
	dir, err := root.Open(EvaluationsDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Evaluation{Names: []string{}, NoFolder: true}, nil, nil
	case err != nil:
		return Evaluation{}, nil, fmt.Errorf("the studio's %s: %w", EvaluationsDir, err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return Evaluation{}, nil, fmt.Errorf("the studio's %s is not a folder the tally can list: %w", EvaluationsDir, err)
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	byDay := map[string][]string{}
	var named []string
	for _, e := range entries {
		name := e.Name()
		if name == config.StudioIndexFile {
			continue
		}
		why := unread(0)
		switch t := e.Type(); {
		case t&fs.ModeSymlink != 0:
			why = unreadLink
		case t.IsDir():
			why = unreadFolder
		case !t.IsRegular():
			why = unreadKind
		case recordDay(name) == "":
			why = unreadName
		}
		if why != 0 {
			named = append(named, fmt.Sprintf("%s/%s: %s", EvaluationsDir, printable(name), why.words()))
			continue
		}
		byDay[recordDay(name)] = append(byDay[recordDay(name)], name)
	}
	ev := Evaluation{}
	for day := range byDay {
		ev.Day = max(ev.Day, day)
	}
	for day := range byDay {
		if day < ev.Day {
			ev.Before = max(ev.Before, day)
		}
	}
	ev.Names = append([]string{}, byDay[ev.Day]...)
	return ev, named, nil
}
