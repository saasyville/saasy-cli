package studioindex

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// The tracks' format: each track a folder named by its ID, its track.md's
// front matter its fields; the plan, a TOML file, the one hand-kept order
// every live track has a place in, and the board the sync writes from it for
// people to read; and the ended list, a TOML file, the entry each ended track
// leaves, which outlives its folder.

var (
	trackFields   = []string{"title", "status", "owner", "standing", "created", "opened", "builds-on", "depends-on"}
	trackStatuses = []string{"exploratory", "roadmapped", "staged", "opened", "closed", "dropped"}
	endings       = []string{"closed", "dropped", "merged"}
	// fixedSections close the plan, in this order: each a table of the plan
	// named by its word in lower case, and a heading of the board.
	fixedSections = []string{"Standing", "Roadmap", "Explorations"}
)

var (
	planFile  = path.Join(config.StudioTracksDir, config.StudioPlanFile)
	boardFile = path.Join(config.StudioTracksDir, config.StudioBoardFile)
	endedFile = path.Join(config.StudioTracksDir, config.StudioEndedFile)
)

const (
	trackIDMend = "rename it to a track ID, lowercase letters and digits in words joined by single hyphens, within 64 characters, as example-track"
	dateMend    = "write it as the studio writes dates, 2026-01-02, a real day"
	planMend    = "write the plan as [[release]] tables, each a title and its [[release.stage]] tables, or as [[stage]] tables alone, each stage a title, a goal, a gate, and its tracks, a list of track IDs; then [standing], [roadmap], and [explorations], each its tracks"
	endedMend   = "write the ended list as one [[track]] table per ended track, each its id, title, how (closed, merged, or dropped), date (unquoted, as 2026-01-02), note, and, for a merged track, into, sorted by id"
	oneLineMend = "write it on one line, with no line break or other character that draws nothing but a space"
	// syncedUnreadMend is how a plan or an ended list of the last synced
	// commit that does not read is mended: by the file as it stands, which
	// the next sync compares with once this one commits it.
	syncedUnreadMend = "keep the file as it stands reading as its TOML: once this sync commits it, the next sync compares against it"
)

// track is what the links between tracks and the plan are checked by.
type track struct {
	status    string
	standing  bool
	buildsOn  string
	dependsOn []string
}

func (t track) live() bool { return t.status != "closed" && t.status != "dropped" }

// TracksAt is what the last synced commit holds of the tracks, the input
// the tracks' checks compare with: the name of each folder of the tracks'
// folder, the ID of each entry of its ended list (EndedIDs), and its plan's
// bytes, nil where it holds none. EndedUnread is set where it holds an ended
// list that does not read as its TOML (EndedReads), whose entries are then
// unknown: Ended holds none of them, and the check warns that nothing of the
// list is compared, as it does of a plan that does not read.
type TracksAt struct {
	IDs         []string
	Ended       []string
	Plan        []byte
	EndedUnread bool
}

// Move is a track whose place in the plan changed since the last synced
// commit's plan: From and To are its sections, a stage by its title and the
// others by their words, "" where it was not placed or is placed no more; a
// move inside one section has the same From and To.
type Move struct {
	Track string `json:"track"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// IsTrackID reports whether s has a track ID's form, the one rule of it: the
// sync's for a track's folder, a ticket's for the track it names.
func IsTrackID(s string) bool { return len(s) <= maxID && shortNameRe.MatchString(s) }

// trackLists are track.md's fields that hold a list.
var trackLists = []string{"depends-on"}

// TrackFields reads a track.md's front matter by the strict reader the
// tracks' check reads it with, its list fields as lists: each field's value as
// written. Front matter that does not read is its problem, with its mend.
func TrackFields(raw []byte) (map[string]string, *Problem) {
	doc, p := frontMatter(raw, trackLists...)
	if p != nil {
		return nil, p
	}
	return doc.fields, nil
}

func isDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// oneLine reports whether s is one line of plain text: no character that
// draws nothing (cli.Unseen) but a space, a line end among them.
func oneLine(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r != ' ' && cli.Unseen(r) }) < 0
}

func trackFile(id string) string {
	return path.Join(config.StudioTracksDir, id, config.StudioTrackFile)
}

// judgesTracks is the files the tracks' builder judges: each folder's
// track.md, the plan, the ended list, the board, and the index.
func judgesTracks(p string) bool {
	rest, ok := strings.CutPrefix(p, config.StudioTracksDir+"/")
	if !ok {
		return false
	}
	switch rest {
	case config.StudioIndexFile, config.StudioPlanFile, config.StudioBoardFile, config.StudioEndedFile:
		return true
	}
	name, file, ok := strings.Cut(rest, "/")
	return ok && name != "" && file == config.StudioTrackFile
}

// shown is what the board shows of a track: its fields as its track.md
// gives them.
type shown struct {
	title, status, owner string
}

// Tracks makes the live tracks' index, sorted by folder name, and the board,
// and finds every way the tracks break their format: each track.md's own
// problems, the links between tracks, the plan's form and each placement,
// the ended list's form and entries, and what synced holds that the folder
// has lost, a track's folder with no ended entry or an ended entry. Its Moves
// are the plan's since synced's. A missing folder is no problem but for what
// synced holds, and one without an ended list holds no ended entries; an
// ended list that cannot be read, or does not read as its TOML, is its one
// problem, nothing that needs its entries being judged beside it. A folder
// with no plan is refused, whatever its tracks. A plan or an ended list of
// synced's that does not read is a SyncedUnread warning, and nothing of it
// is compared. The board is made where the folder was listed and the plan
// read; a missing plan is not read, so it gives no board and no move.
func Tracks(studio string, synced TracksAt) Result {
	read := map[string]track{}
	fields := map[string]shown{}
	res, ids, listed := build(studio, format{
		dir: config.StudioTracksDir, heading: "Tracks", columns: "ID | Title | Status | Owner", tracks: true,
		lists: trackLists,
		name: func(id string) *Problem {
			if IsTrackID(id) {
				return nil
			}
			return problem(NotAnID, trackIDMend, "its folder's name is not a track's ID")
		},
		row: func(id string, doc document) ([]string, []Problem) {
			t, found := trackOf(doc)
			fields[id] = shown{title: doc.fields["title"], status: doc.fields["status"], owner: doc.fields["owner"]}
			if len(found) == 0 && IsTrackID(id) {
				read[id] = t
			}
			if !t.live() {
				return nil, found
			}
			return []string{doc.fields["title"], t.status, doc.fields["owner"]}, found
		},
	})
	res.judges = judgesTracks
	if !listed {
		return res
	}
	// Where the ended list cannot be read, its entries are unknown: nothing
	// that needs them is judged, so that its one problem stands alone.
	entries, endedRead := map[string]endedEntry{}, true
	if raw, p, missing := readFile(studio, endedFile); p != nil {
		res.Problems = append(res.Problems, *p)
		endedRead = false
	} else if !missing {
		res.Read = append(res.Read, File{Path: endedFile, Object: blobID(raw)})
		var list []endedEntry
		var found []Problem
		list, found, endedRead = endedList(raw)
		res.Problems = append(res.Problems, found...)
		for _, e := range list {
			entries[e.id] = e
		}
	}
	res.Problems = append(res.Problems, trackLinks(ids, read, entries, endedRead)...)
	var p plan
	readable := true
	switch raw, bad, missing := readFile(studio, planFile); {
	case bad != nil:
		res.Problems = append(res.Problems, *bad)
		readable = false
	case missing && res.Index != "":
		// The folder is there: the board is written from a plan alone.
		res.Problems = append(res.Problems, Problem{Kind: MissingFile, File: planFile,
			Text: "there is no plan, and the tracks' folder exists",
			Mend: "write " + config.StudioPlanFile + ", listing each live track's ID in the tracks of the section its status takes; with no live track, an empty file is the plan"})
		readable = false
	case missing:
		readable = false
	default:
		res.Read = append(res.Read, File{Path: planFile, Object: blobID(raw)})
		var found []Problem
		p, found, readable = planOf(raw)
		res.Problems = append(res.Problems, found...)
		if readable {
			res.Problems = append(res.Problems, placements(p.placed, ids, read)...)
		}
	}
	if endedRead {
		res.Problems = append(res.Problems, lostSinceSynced(ids, entries, synced)...)
	}
	if synced.EndedUnread {
		res.Problems = append(res.Problems, Problem{Kind: SyncedUnread, File: endedFile,
			Text: "the last synced commit's ended list does not read as its TOML, so nothing of it is compared: an entry removed since then, or its ID used again, goes unchecked in this sync",
			Mend: syncedUnreadMend})
	}
	if synced.Plan != nil {
		switch old, _, ok := planOf(synced.Plan); {
		case !ok:
			res.Problems = append(res.Problems, Problem{Kind: SyncedUnread, File: planFile,
				Text: "the last synced commit's plan does not read as its TOML, so nothing of it is compared: no track's move since then is named in this sync",
				Mend: syncedUnreadMend})
		case readable:
			res.Moves = moves(old.placed, p.placed)
		}
	}
	if res.Index != "" && readable {
		res.Board, res.board = boardFile, board(p, fields)
	}
	slices.SortStableFunc(res.Problems, func(a, b Problem) int { return strings.Compare(a.File, b.File) })
	return res
}

// trackOf reads a track.md's fields and finds each of their problems.
func trackOf(doc document) (track, []Problem) {
	var found []Problem
	for key := range doc.fields {
		if !slices.Contains(trackFields, key) {
			found = append(found, *problem(UnknownField, "take it out: a track's fields are title, status, owner, standing, created, opened, builds-on, and depends-on", "field %q is not a track's", key))
		}
	}
	slices.SortFunc(found, func(a, b Problem) int { return strings.Compare(a.Text, b.Text) })
	found = append(found, missing(doc, "title", "status", "owner", "created")...)
	t := track{status: doc.fields["status"], standing: doc.fields["standing"] == "yes", buildsOn: doc.fields["builds-on"], dependsOn: doc.lists["depends-on"]}
	if t.status != "" && !slices.Contains(trackStatuses, t.status) {
		found = append(found, *problem(UnknownValue, "use exploratory, roadmapped, staged, opened, closed, or dropped", "unknown track status %q", t.status))
	}
	if t.status == "opened" && doc.fields["opened"] == "" {
		found = append(found, *problem(MissingField, "add opened: <date> to the front matter, the day it opened", "missing field %q, which an opened track takes", "opened"))
	}
	switch standing, ok := doc.fields["standing"]; {
	case ok && standing != "yes" && standing != "no":
		found = append(found, *problem(UnknownValue, "use yes or no, or leave the key out for no", "field %q is %q", "standing", standing))
	case t.standing && t.status != "" && t.status != "opened":
		found = append(found, *problem(UnknownValue, "a standing track is opened and never closes: set its status to opened, or its standing to no", "a standing track's status is %q", t.status))
	}
	for _, key := range []string{"created", "opened"} {
		if v := doc.fields[key]; v != "" && !isDate(v) {
			found = append(found, *problem(UnknownValue, dateMend, "field %q is %q, which is no date", key, v))
		}
	}
	return t, found
}

// trackLinks is a problem for each link between tracks that does not hold:
// a depends-on naming the track itself, no live track, or a track in a
// cycle of dependencies, an opened track with any depends-on left, a
// builds-on with no ended entry, and a closed or dropped folder with no
// matching ended entry, which is warned of with one, as waiting for its
// deletion. A track of the folder with a problem of its own is left to it.
// Where the ended list could not be read (ended false), its entries are
// unknown, and neither a builds-on nor an ended folder is judged by them.
func trackLinks(ids []string, read map[string]track, entries map[string]endedEntry, ended bool) []Problem {
	var found []Problem
	next := map[string][]string{}
	for _, id := range sortedKeys(read) {
		t, file := read[id], trackFile(id)
		next[id] = t.dependsOn
		for _, d := range t.dependsOn {
			target, known := read[d]
			entry, hasEntry := entries[d]
			switch {
			case d == id:
				found = append(found, Problem{Kind: NamesItself, File: file, Text: "its depends-on names its own ID",
					Mend: "take its own ID out of depends-on: it names the unfinished tracks this one may not open before"})
			case known && target.live(), !known && slices.Contains(ids, d):
			case hasEntry && entry.ending == "merged" && entry.into != "":
				found = append(found, Problem{Kind: BadDependency, File: file, Text: fmt.Sprintf("its depends-on names %q, which was merged into %q", d, entry.into),
					Mend: fmt.Sprintf("name %s, the track that took %s over, in its place", entry.into, d)})
			case hasEntry && entry.ending == "merged":
				found = append(found, Problem{Kind: BadDependency, File: file, Text: fmt.Sprintf("its depends-on names %q, which was merged into another track", d),
					Mend: fmt.Sprintf("name the track that took %s over, as its ended entry's into says, in its place", d)})
			case known || hasEntry:
				found = append(found, Problem{Kind: BadDependency, File: file, Text: fmt.Sprintf("its depends-on names %q, which has ended", d),
					Mend: fmt.Sprintf("take %s out of depends-on: an ended track is no longer waited for", d)})
			default:
				found = append(found, Problem{Kind: BadDependency, File: file, Text: fmt.Sprintf("its depends-on names %q, which is no track of the folder", d),
					Mend: "name each live track it may not open before by its folder's name, or take the ID out"})
			}
		}
		if t.status == "opened" && len(t.dependsOn) > 0 {
			found = append(found, Problem{Kind: OpenedDependsOn, File: file, Text: fmt.Sprintf("it is opened, and its depends-on still names %s", quoted(t.dependsOn)),
				Mend: "set its status back to staged until each track it depends on has ended, or take the key out once they have"})
		}
		if _, ok := entries[t.buildsOn]; ended && t.buildsOn != "" && !ok {
			found = append(found, Problem{Kind: NoEndedRow, File: file, Text: fmt.Sprintf("its builds-on names %q, which has no entry in the ended list", t.buildsOn),
				Mend: "name the ended track it carries on by its ID, as its entry in the ended list has it, or take the key out"})
		}
		if ended && !t.live() {
			entry, ok := entries[id]
			switch {
			case !ok || t.status == "dropped" && entry.ending != "dropped" || t.status == "closed" && entry.ending != "closed" && entry.ending != "merged":
				found = append(found, Problem{Kind: NoEndedRow, File: file, Text: fmt.Sprintf("it is %s, and the ended list has no entry of a matching ending for it", t.status),
					Mend: "add its entry to the ended list, how closed or merged for a closed track and dropped for a dropped one; the folder is deleted once the entry is there"})
			default:
				found = append(found, Problem{Kind: WaitingDeletion, File: file, Text: fmt.Sprintf("it is %s, and its entry is in the ended list: the folder waits for its deletion", t.status),
					Mend: "delete the folder; git keeps it"})
			}
		}
	}
	in := cycles(sortedKeys(read), next)
	for _, id := range sortedKeys(in) {
		found = append(found, Problem{Kind: Cycle, File: trackFile(id), Text: fmt.Sprintf("its depends-on leads back to it through %s", quoted(in[id])),
			Mend: "take one ID out of a depends-on in the cycle: the tracks of a cycle could never open"})
	}
	for _, id := range sortedKeys(entries) {
		if t, ok := read[id]; ok && t.live() {
			found = append(found, Problem{Kind: NameTaken, File: endedFile, Text: fmt.Sprintf("its entry for %q has the ID of a live track", id),
				Mend: "a track's ID is never reused: give the live track another ID, or take out an entry written for a track that has not ended"})
		}
	}
	return found
}

// lostSinceSynced is a problem for each track folder synced holds that the
// folder lacks with no ended entry, and each ended entry synced holds that
// the ended list lacks, by their bare IDs.
func lostSinceSynced(ids []string, entries map[string]endedEntry, synced TracksAt) []Problem {
	var found []Problem
	for _, id := range synced.IDs {
		if _, ok := entries[id]; IsTrackID(id) && !ok && !slices.Contains(ids, id) {
			found = append(found, Problem{Kind: Removed, File: trackFile(id),
				Text: fmt.Sprintf("the last synced commit holds the track %q, and the folder lacks it with no entry in the ended list", id),
				Mend: "put its folder back under its ID, which is final once synced; to end the track, set its status to closed or dropped and add its entry to the ended list, then delete the folder"})
		}
	}
	for _, id := range synced.Ended {
		if _, ok := entries[id]; !ok {
			found = append(found, Problem{Kind: Removed, File: endedFile,
				Text: fmt.Sprintf("the last synced commit's ended list holds an entry for %q, and this one lacks it", id),
				Mend: "put the entry back: an ended track's entry outlives its folder, so that its ID is never used again"})
		}
	}
	return found
}

// endedEntry is an entry of the ended list: the track's ID, how it ended,
// and, for a merged track, the track that took it over.
type endedEntry struct {
	id, ending, into string
}

// endedDoc is the ended list as TOML holds it. A date is a TOML value of its
// own, read here as whatever TOML made of it; a note and an into are told
// apart from an empty one where they are missing.
type endedDoc struct {
	Track []struct {
		ID    string  `toml:"id"`
		Title string  `toml:"title"`
		How   string  `toml:"how"`
		Date  any     `toml:"date"`
		Note  *string `toml:"note"`
		Into  *string `toml:"into"`
	} `toml:"track"`
}

// EndedIDs is the ID of each entry of an ended list, as raw holds it, read
// as the tracks' check reads it: for a caller that hands the check the last
// synced commit's entries (TracksAt).
func EndedIDs(raw []byte) []string {
	list, _, _ := endedList(raw)
	ids := make([]string, 0, len(list))
	for _, e := range list {
		ids = append(ids, e.id)
	}
	return ids
}

// EndedReads reports whether raw reads as an ended list's TOML, whatever its
// entries hold: one that does not holds no entry anyone can know, so a
// caller sets TracksAt.EndedUnread in place of taking its IDs.
func EndedReads(raw []byte) bool {
	_, _, read := endedList(raw)
	return read
}

// localDate reports whether v is what TOML makes of an unquoted local date,
// 2026-01-02: the TOML reader marks the time it gives with a zone of that
// name, and one of a date and a time, or a time alone, with another.
func localDate(v any) bool {
	t, ok := v.(time.Time)
	return ok && t.Location().String() == "date-local"
}

// endedList reads the ended list into its entries and finds each problem of
// its form: a file that is not the list's TOML, a key it does not have, and
// each entry's missing or wrong ID, title, how, date, note, or into, one ID
// in two entries, and an entry after one whose ID sorts first. An entry
// whose ID is missing or no track's is not returned. read is false where the
// file is not the list's TOML, and nothing of it was read.
func endedList(raw []byte) (list []endedEntry, found []Problem, read bool) {
	var doc endedDoc
	md, err := toml.Decode(string(raw), &doc)
	if err != nil {
		return nil, []Problem{{Kind: Shape, File: endedFile, Text: fmt.Sprintf("it does not read as the ended list: %v", err), Mend: endedMend}}, false
	}
	found = unknownKeys(endedFile, md, endedMend)
	last := ""
	for i, e := range doc.Track {
		add := func(kind Kind, mend, text string, args ...any) {
			found = append(found, Problem{Kind: kind, File: endedFile, Text: fmt.Sprintf("entry %d: ", i+1) + fmt.Sprintf(text, args...), Mend: mend})
		}
		if e.ID == "" {
			add(MissingField, "give the entry its id, the track's ID", "it has no id")
			continue
		}
		if !IsTrackID(e.ID) {
			add(NotAnID, "write the track's ID as its folder was named", "its id %q is not a track's ID", e.ID)
			continue
		}
		if strings.TrimSpace(e.Title) == "" {
			add(MissingField, "give the entry its title, the track's title", "the entry for %q has no title", e.ID)
		}
		switch {
		case e.How == "":
			add(MissingField, "write how it ended: closed, merged, or dropped", "the entry for %q does not say how it ended", e.ID)
		case !slices.Contains(endings, e.How):
			add(UnknownValue, "write closed, merged, or dropped", "the entry for %q ended %q", e.ID, e.How)
		}
		switch {
		case e.Date == nil:
			add(MissingField, "give the entry its date, unquoted, as date = 2026-01-02", "the entry for %q has no date", e.ID)
		case !localDate(e.Date):
			add(UnknownValue, "write the date alone and unquoted, as date = 2026-01-02, with no time and no quotes", "the entry for %q is dated %v, which is no date alone", e.ID, e.Date)
		}
		note := ""
		if e.Note != nil {
			note = *e.Note
		}
		switch {
		case !oneLine(note):
			add(NotPlain, oneLineMend, "the note of the entry for %q is not one line of plain text", e.ID)
		case e.How == "dropped" && strings.TrimSpace(note) == "":
			add(MissingField, "give a dropped track's entry its note, why it was dropped", "the entry for %q is dropped, and has no note", e.ID)
		}
		into := ""
		if e.Into != nil {
			into = *e.Into
		}
		switch {
		case e.How == "merged" && into == "":
			add(MissingField, "give a merged track's entry its into, the ID of the track that took it over", "the entry for %q is merged, and does not say into what", e.ID)
		case e.How == "merged" && !IsTrackID(into):
			add(NotAnID, "write the ID of the track that took it over as its folder is named", "the entry for %q is merged into %q, which is not a track's ID", e.ID, into)
		case e.How != "merged" && e.Into != nil:
			add(UnknownField, "take into out: only a merged track's entry says the track that took it over", "the entry for %q is not merged, and has an into", e.ID)
		}
		switch {
		case slices.ContainsFunc(list, func(x endedEntry) bool { return x.id == e.ID }):
			add(Twice, "keep one entry per ended track", "a second entry for %q", e.ID)
			continue
		case e.ID < last:
			add(OutOfOrder, "sort the entries by id", "the entry for %q comes after the entry for %q", e.ID, last)
		}
		last = max(last, e.ID)
		list = append(list, endedEntry{id: e.ID, ending: e.How, into: into})
	}
	return list, found, true
}

// unknownKeys is a problem for each key of a TOML file that is not in lower
// case, and each its form does not have, which the decode left undecoded.
func unknownKeys(file string, md toml.MetaData, mend string) []Problem {
	var found []Problem
	for _, k := range md.Keys() {
		if last := k[len(k)-1]; last != strings.ToLower(last) {
			found = append(found, Problem{Kind: UnknownField, File: file, Text: fmt.Sprintf("its key %q is not in lower case", k.String()), Mend: mend})
		}
	}
	for _, k := range md.Undecoded() {
		found = append(found, Problem{Kind: UnknownField, File: file, Text: fmt.Sprintf("its key %q is not one of its form's", k.String()), Mend: mend})
	}
	return found
}

// The kinds of section a placement stands in.
const (
	stage = iota
	standingSection
	roadmapSection
	explorationsSection
)

// placement is a track the plan places: its ID, the section it stands in by
// its words, a stage's title or a fixed section's, and its kind, where it
// stands as a refusal names it, and its place in the plan's order, top to
// bottom.
type placement struct {
	id, section, where string
	kind, at           int
}

// plan is the plan as read: its form, and each placement in its order.
type plan struct {
	doc    planDoc
	placed []placement
}

// planDoc is the plan as TOML holds it.
type planDoc struct {
	Release      []releaseDoc `toml:"release"`
	Stage        []stageDoc   `toml:"stage"`
	Standing     sectionDoc   `toml:"standing"`
	Roadmap      sectionDoc   `toml:"roadmap"`
	Explorations sectionDoc   `toml:"explorations"`
}

type releaseDoc struct {
	Title string     `toml:"title"`
	Stage []stageDoc `toml:"stage"`
}

type stageDoc struct {
	Title  string   `toml:"title"`
	Goal   string   `toml:"goal"`
	Gate   string   `toml:"gate"`
	Tracks []string `toml:"tracks"`
}

type sectionDoc struct {
	Tracks []string `toml:"tracks"`
}

// planOf reads the plan and its placements, top to bottom, and finds each
// problem of its form: a file that is not the plan's TOML, a key it does not
// have, releases and stages at its top at once, a release with no title or
// no stage, a stage with no title, goal, or gate, a title, a goal, or a gate
// that is not one line, and Explorations out of ID order. readable is false
// where the file is not the plan's TOML, and nothing of it was read.
func planOf(raw []byte) (p plan, found []Problem, readable bool) {
	md, err := toml.Decode(string(raw), &p.doc)
	if err != nil {
		return plan{}, []Problem{{Kind: Shape, File: planFile, Text: fmt.Sprintf("it does not read as the plan: %v", err), Mend: planMend}}, false
	}
	found = unknownKeys(planFile, md, planMend)
	add := func(kind Kind, mend, text string, args ...any) {
		found = append(found, Problem{Kind: kind, File: planFile, Text: fmt.Sprintf(text, args...), Mend: mend})
	}
	if md.IsDefined("release") && md.IsDefined("stage") {
		add(Shape, "keep the stages in their releases, as [[release.stage]] tables, or take the releases out and keep [[stage]] tables alone", "it holds both [[release]] tables and [[stage]] tables at its top")
	}
	place := func(ids []string, section, where string, kind int) {
		for i, id := range ids {
			p.placed = append(p.placed, placement{id: id, section: section, where: fmt.Sprintf("%s, item %d", where, i+1), kind: kind, at: len(p.placed)})
		}
	}
	stages := func(list []stageDoc, release string) {
		for i, s := range list {
			where := fmt.Sprintf("stage %d", i+1)
			if s.Title != "" {
				where = fmt.Sprintf("stage %q", s.Title)
			}
			if release != "" {
				where = release + ", " + where
			}
			for _, field := range []struct{ key, value string }{{"title", s.Title}, {"goal", s.Goal}, {"gate", s.Gate}} {
				switch {
				case strings.TrimSpace(field.value) == "":
					add(MissingField, fmt.Sprintf("give the stage its %s, one line", field.key), "%s has no %s", where, field.key)
				case !oneLine(field.value):
					add(NotPlain, oneLineMend, "%s's %s is not one line of plain text", where, field.key)
				}
			}
			place(s.Tracks, s.Title, where, stage)
		}
	}
	for i, r := range p.doc.Release {
		where := fmt.Sprintf("release %d", i+1)
		switch {
		case strings.TrimSpace(r.Title) == "":
			add(MissingField, "give the release its title, one line", "%s has no title", where)
		case !oneLine(r.Title):
			add(NotPlain, oneLineMend, "%s's title is not one line of plain text", where)
		default:
			where = fmt.Sprintf("release %q", r.Title)
		}
		if len(r.Stage) == 0 {
			add(MissingField, "give the release its stages, [[release.stage]] tables, or take it out", "%s holds no stage", where)
		}
		stages(r.Stage, where)
	}
	stages(p.doc.Stage, "")
	for i, s := range []sectionDoc{p.doc.Standing, p.doc.Roadmap, p.doc.Explorations} {
		place(s.Tracks, fixedSections[i], "["+strings.ToLower(fixedSections[i])+"]", standingSection+i)
	}
	explorations := p.doc.Explorations.Tracks
	for i := 1; i < len(explorations); i++ {
		if explorations[i] < explorations[i-1] {
			add(OutOfOrder, "keep Explorations' tracks in ID order", "[explorations], item %d: %q comes after %q", i+1, explorations[i], explorations[i-1])
		}
	}
	return p, found, true
}

// placements is a problem for each placement that names no track's folder
// or a track placed already, each live track the plan does not place, each
// placement whose section does not take its track's status, and each track
// placed above one it depends on, but in Explorations, which has no order.
func placements(placed []placement, ids []string, read map[string]track) []Problem {
	var found []Problem
	add := func(kind Kind, p placement, mend, text string, args ...any) {
		found = append(found, Problem{Kind: kind, File: planFile, Text: p.where + ": " + fmt.Sprintf(text, args...), Mend: mend})
	}
	at := map[string]placement{}
	for _, p := range placed {
		_, twice := at[p.id]
		switch {
		case !slices.Contains(ids, p.id):
			add(PlacesNothing, p, "write each track's ID as its folder is named, or take it out", "%q names no track's folder", p.id)
		case twice:
			add(Twice, p, "keep the track's one placement, in the section its status takes", "%q is placed again, after %s", p.id, at[p.id].where)
		default:
			at[p.id] = p
		}
	}
	for _, id := range sortedKeys(read) {
		t := read[id]
		p, ok := at[id]
		if !ok {
			if t.live() {
				found = append(found, Problem{Kind: NotPlaced, File: planFile, Text: fmt.Sprintf("the live track %q is not placed", id), Mend: sectionMend(t)})
			}
			continue
		}
		if !fits(t, p.kind) {
			add(WrongSection, p, sectionMend(t), "%q is placed in %q, which does not take a %s track", id, p.section, statusWord(t))
		}
		for _, d := range t.dependsOn {
			if q, ok := at[d]; ok && p.at < q.at && !(p.kind == explorationsSection && q.kind == explorationsSection) {
				add(OutOfOrder, p, "place each track below every track it depends on", "%q is placed above %q, at %s, which it depends on", id, d, q.where)
			}
		}
	}
	return found
}

// fits reports whether a section of kind takes t's status.
func fits(t track, kind int) bool {
	switch kind {
	case stage:
		return (t.status == "staged" || t.status == "opened") && !t.standing
	case standingSection:
		return t.standing && t.status == "opened"
	case roadmapSection:
		return t.status == "roadmapped"
	case explorationsSection:
		return t.status == "exploratory"
	}
	return false
}

func statusWord(t track) string {
	if t.standing {
		return "standing"
	}
	return t.status
}

// sectionMend is where a track of t's status is placed.
func sectionMend(t track) string {
	switch {
	case !t.live():
		return "take its ID out of the plan: an ended track is placed in no section"
	case t.standing:
		return "list its ID in the tracks of [standing]"
	case t.status == "staged" || t.status == "opened":
		return "list its ID in the tracks of a stage"
	case t.status == "roadmapped":
		return "list its ID in the tracks of [roadmap]"
	}
	return "list its ID in the tracks of [explorations], in ID order"
}

// board is the plan as people read it, written whole from the plan's form
// and each track's fields: a heading per release, with its stages under it,
// or a heading per stage where there are no releases, each stage's goal and
// gate, then Standing, Roadmap, and Explorations, the last in ID order; each
// track an item linking its folder, with its title, ID, status, and owner.
// Each text is escaped as an index's cell is.
func board(p plan, fields map[string]shown) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Plan\n\n`saasy studio sync` writes this board from %s and each track's %s; edits by hand are lost.\n", config.StudioPlanFile, config.StudioTrackFile)
	items := func(ids []string) {
		if len(ids) > 0 {
			b.WriteString("\n")
		}
		for _, id := range ids {
			t := fields[id]
			title := t.title
			if title == "" {
				title = id
			}
			fmt.Fprintf(&b, "- [%s](%s/) %s: %s, %s\n", cell(title), linkPath(id), cell("`"+id+"`"), cell(t.status), cell(t.owner))
		}
	}
	stages := func(level string, list []stageDoc) {
		for _, s := range list {
			fmt.Fprintf(&b, "\n%s %s\n\nGoal: %s\n\nGate: %s\n", level, headingText(s.Title), cell(s.Goal), cell(s.Gate))
			items(s.Tracks)
		}
	}
	for _, r := range p.doc.Release {
		fmt.Fprintf(&b, "\n## %s\n", headingText(r.Title))
		stages("###", r.Stage)
	}
	stages("##", p.doc.Stage)
	for i, s := range []sectionDoc{p.doc.Standing, p.doc.Roadmap, p.doc.Explorations} {
		fmt.Fprintf(&b, "\n## %s\n", fixedSections[i])
		ids := s.Tracks
		if i == len(fixedSections)-1 {
			ids = slices.Sorted(slices.Values(ids))
		}
		items(ids)
	}
	return []byte(b.String())
}

// headingText is text in a heading of the board: a cell's text, a run of
// hashes closing it, which the heading would take off, escaped.
func headingText(s string) string {
	s = cell(s)
	body := strings.TrimRight(s, "#")
	if body != s && (body == "" || strings.HasSuffix(body, " ")) {
		return body + `\` + s[len(body):]
	}
	return s
}

// moves is each track whose section changed from old's to now's, each
// placement added or removed, and, inside a section, the fewest tracks whose
// moves explain its new order: the tracks it holds in both keep the longest
// run of their old order, and the rest moved. A track placed twice counts
// by its first placement.
func moves(old, now []placement) []Move {
	first := func(placed []placement) ([]placement, map[string]string) {
		var once []placement
		at := map[string]string{}
		for _, p := range placed {
			if _, ok := at[p.id]; !ok {
				at[p.id] = p.section
				once = append(once, p)
			}
		}
		return once, at
	}
	old, was := first(old)
	now, is := first(now)
	kept := map[string]bool{}
	for _, section := range slices.Compact(slices.Sorted(maps.Values(is))) {
		both := func(placed []placement) []string {
			var ids []string
			for _, p := range placed {
				if p.section == section && was[p.id] == section && is[p.id] == section {
					ids = append(ids, p.id)
				}
			}
			return ids
		}
		for _, id := range longestCommon(both(old), both(now)) {
			kept[id] = true
		}
	}
	var out []Move
	for _, p := range now {
		from, ok := was[p.id]
		switch {
		case !ok:
			out = append(out, Move{Track: p.id, To: p.section})
		case from != p.section || !kept[p.id]:
			out = append(out, Move{Track: p.id, From: from, To: p.section})
		}
	}
	for _, p := range old {
		if _, ok := is[p.id]; !ok {
			out = append(out, Move{Track: p.id, From: p.section})
		}
	}
	return out
}

// longestCommon is a longest run of a's IDs that b holds in the same order.
func longestCommon(a, b []string) []string {
	n := make([][]int, len(a)+1)
	for i := range n {
		n[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				n[i][j] = n[i+1][j+1] + 1
			} else {
				n[i][j] = max(n[i+1][j], n[i][j+1])
			}
		}
	}
	var out []string
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] == b[j]:
			out = append(out, a[i])
			i, j = i+1, j+1
		case n[i+1][j] >= n[i][j+1]:
			i++
		default:
			j++
		}
	}
	return out
}

// sortedKeys is a map's keys, sorted.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
