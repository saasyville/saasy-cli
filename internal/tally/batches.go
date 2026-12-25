package tally

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The batches the tally counts: each [[shadow_batch]] of the charter, a
// Builder batch, by the count the daemon owes shadows by
// (ticket.CountedUnder), its days UTC days as the charter's are; and each
// [[batch]] of the studio's reader batches' file, a reader batch, by the rows
// of reads.csv its batch column marks, its days the studio's own, the
// machine's local days. Each says its count and its state, and what no batch
// holds is named; nothing here refuses the tally but the file's guards, which
// are the tables'.

// ReaderShadowsFile is the reader batches' file, in the studio.
const ReaderShadowsFile = config.StudioReaderShadowsFile

// oldReaderShadowsFile is where a studio that has not moved its criteria to
// its top still keeps the file, which is never read there.
var oldReaderShadowsFile = path.Join(config.StudioOldCriteriaDir, path.Base(ReaderShadowsFile))

// A batch's states, the first that holds: cancelled, its ended its from; not
// begun, its from after today; full, its count reached or passed; stopped,
// room left at an ended on or before today (StoppedByEnded) or at a move of
// its entry, its since after its from (StoppedByMove), whichever came first,
// the move where its since is on or before the ended; and open.
const (
	StateCancelled = "cancelled"
	StateNotBegun  = "not begun"
	StateFull      = "full"
	StateStopped   = "stopped"
	StateOpen      = "open"

	StoppedByEnded = "ended"
	StoppedByMove  = "move"
)

// Batches are the batches counted: the charter's Builder batches in its
// order, the studio's reader batches in their file's, and Named, what no batch
// holds: each shadow run no batch of its Builder holds; what is said of the
// reader batches' file itself, what kept it from holding any batch, or the
// keys beside its batches it does not know, its batches still read; and each
// read whose batch names no batch of its entry.
type Batches struct {
	Builder []BuilderBatch `json:"builder"`
	Reader  []ReaderBatch  `json:"reader"`
	Named   []string       `json:"named"`
}

// Batch is one batch's keys, what it counted, and its state. Levels, Count,
// From, and Ended are its keys, its days written YYYY-MM-DD, Ended "" where
// it has none; Counted are the tickets, or the pull requests, counted under
// it; State is its state, "" for a reader batch given none, which counts
// nothing; StoppedBy says what stopped one stopped; FullDay is, for one full,
// the day after its latest counted claim or read, the day its ended is to be
// written as, whatever ended it has; and Named are its own problems, then the
// reads named under it.
type Batch struct {
	Levels    []int    `json:"levels"`
	Count     int      `json:"count"`
	From      string   `json:"from"`
	Ended     string   `json:"ended,omitempty"`
	Counted   []string `json:"counted"`
	State     string   `json:"state,omitempty"`
	StoppedBy string   `json:"stopped_by,omitempty"`
	FullDay   string   `json:"full_day,omitempty"`
	Named     []string `json:"named"`
}

// BuilderBatch is a [[shadow_batch]] of the charter, by its Builder.
type BuilderBatch struct {
	Builder string `json:"builder"`
	Batch
}

// ReaderBatch is a [[batch]] of the reader batches' file, by its entry as
// written, and who okayed it.
type ReaderBatch struct {
	Entry  string `json:"entry"`
	Okayed string `json:"okayed"`
	Batch
}

// batchesOf are the batches at at, the tally's clock: charter ch's Builder
// batches counted from the run records all, by ticket, today a day in UTC, as
// the charter's days are; and the reader batches read, counted from reads,
// the rows of reads.csv left after the tables' own checks and their match,
// today the machine's own day, as the studio's are. Named holds the shadow
// runs no batch holds, then what fileNamed says of the reader batches' file,
// then the reads whose batch names none.
func batchesOf(ch *charter.Charter, all map[string][]*ticket.RunRecord, readers []*readerBatch, fileNamed []string, reads []Read, at time.Time) Batches {
	builder, shadowsNamed := builderBatches(ch, all, charter.DayOf(at.UTC()))
	reader, readsNamed := readerBatches(readers, reads, ch.Roster, charter.DayOf(at.Local()))
	return Batches{Builder: builder, Reader: reader, Named: append(append(append([]string{}, shadowsNamed...), fileNamed...), readsNamed...)}
}

// judge sets the batch's state, the first that holds, from its from and its
// ended, today, the since of its entry, zero where the roster lacks it, and
// latest, the day of its latest counted claim or read. Where both an ended on
// or before today and a move after its from stop it, the one whose day came
// first stopped it, the move where its since is on or before the ended: an
// ended is written after a move has closed a batch, to record its end.
func (b *Batch) judge(from, ended, today, since, latest charter.Day) {
	moved := !since.IsZero() && since.Start().After(from.Start())
	switch {
	case !ended.IsZero() && ended.Start().Equal(from.Start()):
		b.State = StateCancelled
	case from.Start().After(today.Start()):
		b.State = StateNotBegun
	case len(b.Counted) >= b.Count:
		b.State, b.FullDay = StateFull, charter.DayOf(latest.Start().AddDate(0, 0, 1)).String()
	case !ended.IsZero() && !ended.Start().After(today.Start()) && (!moved || ended.Start().Before(since.Start())):
		b.State, b.StoppedBy = StateStopped, StoppedByEnded
	case moved:
		b.State, b.StoppedBy = StateStopped, StoppedByMove
	default:
		b.State = StateOpen
	}
}

// builderBatches are charter ch's [[shadow_batch]] tables in its order, each
// counted from the run records all, by ticket, as the daemon counts it
// (ticket.CountedUnder), with none of the starts a daemon keeps until their
// records land, and judged on today, a day in UTC; and the names of the
// shadow runs no batch of their Builder holds (unheld).
func builderBatches(ch *charter.Charter, all map[string][]*ticket.RunRecord, today charter.Day) ([]BuilderBatch, []string) {
	out := []BuilderBatch{}
	for _, b := range ch.ShadowBatches {
		counted := ticket.CountedUnder(b, all, nil)
		bb := BuilderBatch{Builder: b.Builder, Batch: Batch{Levels: b.Levels, Count: b.Count, From: b.From.String(), Counted: append([]string{}, slices.Sorted(maps.Keys(counted))...), Named: []string{}}}
		if !b.Ended.IsZero() {
			bb.Ended = b.Ended.String()
		}
		var latest time.Time
		for _, at := range counted {
			if at.After(latest) {
				latest = at
			}
		}
		var since charter.Day
		if e, ok := ch.Roster.Find(ch.Builders[b.Builder].Key()); ok {
			since = e.Since
		}
		bb.judge(b.From, b.Ended, today, since, charter.DayOf(latest.UTC()))
		out = append(out, bb)
	}
	return out, unheld(ch.ShadowBatches, out, all)
}

// unheld names each shadow run of all that no batch of its Builder holds by
// its claim (ticket.ShadowClaim), oldest claim first, with why (whyUnheld).
// batches are the charter's, and judged the same batches as builderBatches
// judged them.
func unheld(batches []charter.ShadowBatch, judged []BuilderBatch, all map[string][]*ticket.RunRecord) []string {
	type name struct {
		at          time.Time
		run, reason string
	}
	var names []name
	for _, runs := range all {
		for _, r := range runs {
			if !r.IsShadow() {
				continue
			}
			level, at, found := ticket.ShadowClaim(r, runs)
			var of []int
			for i, b := range batches {
				if b.Builder == r.Builder {
					of = append(of, i)
				}
			}
			if slices.ContainsFunc(of, func(i int) bool { return batches[i].Holds(level, at) }) {
				continue
			}
			names = append(names, name{at: at, run: r.RunID, reason: fmt.Sprintf("shadow run %s (%s) of builder %s, %s: %s", r.RunID, r.Ticket, r.Builder, claimSaid(level, at, found), whyUnheld(r.Builder, level, at, batches, of, judged))})
		}
	}
	slices.SortFunc(names, func(a, b name) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return strings.Compare(a.run, b.run)
	})
	said := []string{}
	for _, n := range names {
		said = append(said, n.reason)
	}
	return said
}

// whyUnheld says why no batch of builder holds a shadow claimed at at by a
// real run of level, of being the indexes of builder's batches among batches,
// the first that holds: builder has no batch; the claim is before the
// earliest from of its batches; it is on the ended day of one at its level
// judged stopped, a stop that leaves a real run claimed earlier that day
// outside its batch; or none of these, its batch changed or taken out of the
// charter.
func whyUnheld(builder string, level int, at time.Time, batches []charter.ShadowBatch, of []int, judged []BuilderBatch) string {
	if len(of) == 0 {
		return fmt.Sprintf("builder %s has no [[shadow_batch]] in the charter", builder)
	}
	earliest := batches[of[0]].From
	for _, i := range of[1:] {
		if batches[i].From.Start().Before(earliest.Start()) {
			earliest = batches[i].From
		}
	}
	if at.Before(earliest.Start()) {
		return fmt.Sprintf("its claim is before %s, the earliest from of builder %s's batches", earliest, builder)
	}
	for _, i := range of {
		b := batches[i]
		if judged[i].State == StateStopped && slices.Contains(b.Levels, level) && !b.Ended.IsZero() && charter.DayOf(at.UTC()).Start().Equal(b.Ended.Start()) {
			return fmt.Sprintf("its claim is on the ended day of the %s, stopped with room left, which holds its level", b)
		}
	}
	return fmt.Sprintf("no batch of builder %s holds its level and claim, so its batch changed or was taken out of the charter", builder)
}

// claimSaid says a shadow's claim: its real run's level and start, or, where
// that run's record is not found, its own.
func claimSaid(level int, at time.Time, found bool) string {
	if !found {
		return fmt.Sprintf("its real run's record not found, by its own level %d and start %s", level, at.UTC().Format(time.RFC3339))
	}
	return fmt.Sprintf("its real run at level %d claimed %s", level, at.UTC().Format(time.RFC3339))
}

// readerBatch is one [[batch]] of the reader batches' file as read: its keys,
// each zero where it is missing or of another type, and its count where it is
// below 1, its entry as written and its key where it was read as one (keyed),
// its levels as written; its place in the file from 0; wrong, what gives it
// no state; and named, what else is said of it.
type readerBatch struct {
	place       int
	entry       string
	key         config.Key
	keyed       bool
	levels      []int
	count       int
	from, ended charter.Day
	okayed      string
	wrong       []string
	named       []string
}

// readerBatchKeys are the keys a [[batch]] takes, all but the last required.
var readerBatchKeys = []string{"entry", "levels", "count", "from", "okayed", "ended"}

// String names the batch by its entry and its from where both were read, and
// else by its place in the file.
func (b *readerBatch) String() string {
	if b.keyed && !b.from.IsZero() {
		return fmt.Sprintf("[[batch]] of entry %s from %s", b.key, b.from)
	}
	return fmt.Sprintf("[[batch]] numbered %d in %s", b.place+1, ReaderShadowsFile)
}

// readReaderBatches reads the reader batches' file from the studio's folder,
// as it stands, under the guards the tables have (safefs.ReadIn), refusing
// the tally where one refuses it; where the file is missing it holds no
// batch, which named says, and otherwise it is read by parseReaderBatches. A
// missing file that the studio still keeps where its layout once had it is
// said to be there, with where to move it, and is not read: read from either
// place, it would leave no one place to look for the batches.
func readReaderBatches(studio string) ([]*readerBatch, []string, error) {
	root, err := os.OpenRoot(studio)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	raw, err := safefs.ReadIn(root, ReaderShadowsFile, maxTable)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, err := root.Lstat(oldReaderShadowsFile); err == nil {
			return nil, []string{fmt.Sprintf("the studio still keeps the reader batches' file at %s, and no batch was read from it: move it to %s", oldReaderShadowsFile, ReaderShadowsFile)}, nil
		}
		return nil, []string{fmt.Sprintf("%s is not in the studio, so it holds no reader batch", ReaderShadowsFile)}, nil
	case err != nil:
		return nil, nil, fmt.Errorf("the studio's %s: %w", ReaderShadowsFile, err)
	}
	batches, named := parseReaderBatches(raw)
	return batches, named, nil
}

// parseReaderBatches reads the reader batches' file's text one [[batch]] at a
// time, each judged key by key (readBatch), and then each two of one entry
// against each other (apart); named says what is wrong with the file itself:
// text that is no TOML, or whose batch is no list of tables, which holds no
// batch, and a key beside the batches the file does not take.
func parseReaderBatches(raw []byte) ([]*readerBatch, []string) {
	var doc map[string]any
	if _, err := toml.Decode(string(raw), &doc); err != nil {
		return nil, []string{fmt.Sprintf("%s is no TOML the tally can read, so it holds no batch: %s", ReaderShadowsFile, oneLine(err.Error()))}
	}
	var named, unknown []string
	for _, key := range slices.Sorted(maps.Keys(doc)) {
		if key != "batch" {
			unknown = append(unknown, strconv.Quote(printable(key)))
		}
	}
	if len(unknown) > 0 {
		named = append(named, fmt.Sprintf("%s has keys the tally does not know beside its batches: %s; it holds [[batch]] tables alone", ReaderShadowsFile, strings.Join(unknown, ", ")))
	}
	var tables []map[string]any
	switch list := doc["batch"].(type) {
	case nil:
	case []map[string]any:
		tables = list
	case []any:
		for _, item := range list {
			table, ok := item.(map[string]any)
			if !ok {
				return nil, append(named, fmt.Sprintf("%s writes batch as no list of tables, so it holds no batch: each batch is a [[batch]] table", ReaderShadowsFile))
			}
			tables = append(tables, table)
		}
	default:
		return nil, append(named, fmt.Sprintf("%s writes batch as no list of tables, so it holds no batch: each batch is a [[batch]] table", ReaderShadowsFile))
	}
	batches := make([]*readerBatch, len(tables))
	for i, table := range tables {
		batches[i] = readBatch(i, table)
	}
	apart(batches)
	return batches, named
}

// readBatch reads one [[batch]] table, the place-th of the file, taking any
// value and keeping what is wrong with it, as a charter's [[shadow_batch]] is
// read: a required key missing, a key the table does not take, a value of
// another type, an entry that is no roster key of the Inspector's review
// kind, levels empty or holding a level outside 1 to 5 or one level twice, a
// count below 1, an okayed that is no text, and an ended before its from.
func readBatch(place int, table map[string]any) *readerBatch {
	b := &readerBatch{place: place}
	var missing, unknown []string
	for _, key := range readerBatchKeys[:len(readerBatchKeys)-1] {
		if _, ok := table[key]; !ok {
			missing = append(missing, key)
		}
	}
	wrong := func(format string, args ...any) { b.wrong = append(b.wrong, fmt.Sprintf(format, args...)) }
	for _, key := range slices.Sorted(maps.Keys(table)) {
		value := table[key]
		switch key {
		case "entry":
			text, ok := value.(string)
			if !ok {
				wrong("it writes entry as no text: it is the roster key of an entry of the %s's %s kind, in quotes", config.RoleInspector, config.KindReview)
				continue
			}
			b.entry = text
			k, err := config.ParseKey(text)
			if err != nil || k.Role != config.RoleInspector || k.Kind != config.KindReview {
				wrong("its entry %q is no roster key of the %s's %s kind: %s;%s;<harness>;<model>;<effort>", printable(text), config.RoleInspector, config.KindReview, config.RoleInspector, config.KindReview)
				continue
			}
			b.key, b.keyed = k, true
		case "levels":
			levels, ok := charter.LevelsOf(value)
			if !ok {
				wrong("it writes levels as no list of whole numbers: it is a list of risk levels, each %d to %d, such as levels = [4]", charter.MinThreatLevel, charter.MaxThreatLevel)
				continue
			}
			b.levels = levels
			seen := map[int]bool{}
			for _, level := range levels {
				switch {
				case level < charter.MinThreatLevel || level > charter.MaxThreatLevel:
					wrong("it holds level %d: a level is a risk level, %d to %d", level, charter.MinThreatLevel, charter.MaxThreatLevel)
				case seen[level]:
					wrong("it holds level %d twice: name each level once", level)
				}
				seen[level] = true
			}
			if len(levels) == 0 {
				wrong("it holds no level: levels names at least one, each %d to %d", charter.MinThreatLevel, charter.MaxThreatLevel)
			}
		case "count":
			n, ok := value.(int64)
			switch {
			case !ok:
				wrong("it writes count as no whole number: it is 1 or more, the first reads the batch counts")
			case n < 1:
				wrong("it has count %d: it is 1 or more, the first reads the batch counts; a batch that is to count no more takes an ended", n)
			default:
				b.count = int(n)
			}
		case "from", "ended":
			day, ok := charter.LocalDay(value)
			switch {
			case !ok:
				wrong("it writes %s as no date: a date is written as 2026-01-31, with no quotes and no time", key)
			case key == "from":
				b.from = day
			default:
				b.ended = day
			}
		case "okayed":
			text, ok := value.(string)
			if !ok {
				wrong("it writes okayed as no text: it says who okayed the batch, and when, in quotes")
				continue
			}
			b.okayed = text
		default:
			unknown = append(unknown, strconv.Quote(printable(key)))
		}
	}
	if len(unknown) > 0 {
		wrong("it has keys the tally does not know: %s (a typo, or a file written for a newer saasy); a [[batch]] takes %s", strings.Join(unknown, ", "), strings.Join(readerBatchKeys, ", "))
	}
	if len(missing) > 0 {
		wrong("it has no %s: every [[batch]] holds entry, levels, count, from, and okayed, and may hold ended", strings.Join(missing, ", "))
	}
	if !b.ended.IsZero() && !b.from.IsZero() && b.ended.Start().Before(b.from.Start()) {
		wrong("it has ended %s, before its from: a batch closes on or after the day it opens, and an ended equal to its from cancels it before it opens", b.ended)
	}
	return b
}

// apart judges each two batches of one entry, each with its entry and its
// from read: two that share a level, neither with an ended on or before the
// other's from, so that a read could fall inside both, are each given no
// state, named with the fix; and two that share a from, which a read's batch
// cannot tell apart, are each named.
func apart(batches []*readerBatch) {
	for i, a := range batches {
		for _, b := range batches[i+1:] {
			if !a.keyed || !b.keyed || a.key != b.key || a.from.IsZero() || b.from.IsZero() {
				continue
			}
			shared := slices.IndexFunc(a.levels, func(level int) bool { return slices.Contains(b.levels, level) })
			if shared >= 0 && !endedBefore(a, b) && !endedBefore(b, a) {
				earlier, later := a, b
				if b.from.Start().Before(a.from.Start()) {
					earlier, later = b, a
				}
				fix := fmt.Sprintf("neither has an ended on or before the other's from, so a read could fall inside both: write ended on the one from %s, on or before %s", earlier.from, later.from)
				a.wrong = append(a.wrong, fmt.Sprintf("it shares level %d with the %s, and %s", a.levels[shared], b, fix))
				b.wrong = append(b.wrong, fmt.Sprintf("it shares level %d with the %s, and %s", a.levels[shared], a, fix))
				continue
			}
			if a.from.Start().Equal(b.from.Start()) {
				a.named = append(a.named, fmt.Sprintf("it shares its from with the %s, numbered %d in the file, so a read's batch cannot tell the two apart and no read counts under either: give the next batch of an entry another from", b, b.place+1))
				b.named = append(b.named, fmt.Sprintf("it shares its from with the %s, numbered %d in the file, so a read's batch cannot tell the two apart and no read counts under either: give the next batch of an entry another from", a, a.place+1))
			}
		}
	}
}

// endedBefore reports whether batch a has an ended on or before b's from,
// which keeps the two apart whatever their levels.
func endedBefore(a, b *readerBatch) bool {
	return !a.ended.IsZero() && !a.ended.Start().After(b.from.Start())
}

// pullOf is a read's pull request as a reader batch counts it once: its repo
// in any letter case, and its number.
type pullOf struct {
	repo string
	pr   int
}

// readerBatches are the reader batches read, in the file's order, each
// counted from reads, the rows of reads.csv the tables' own checks and their
// match left (Tables.match), in the file's order, and judged on today, the
// machine's local day, a move of its entry read from roster; and the names of
// the reads whose batch names no batch of their entry. A read whose batch
// names one counts under it where it holds the read (holds), each pull
// request once, the first such read counting and a later one of the same pull
// request neither counted again nor named, until its count is reached; every
// other is named under it.
func readerBatches(batches []*readerBatch, reads []Read, roster *charter.Roster, today charter.Day) ([]ReaderBatch, []string) {
	out := make([]ReaderBatch, len(batches))
	since := make([]charter.Day, len(batches))
	latest := make([]charter.Day, len(batches))
	pulls := make([]map[pullOf]bool, len(batches))
	for i, b := range batches {
		out[i] = ReaderBatch{Entry: b.entry, Okayed: b.okayed, Batch: Batch{Levels: b.levels, Count: b.count, From: dayString(b.from), Ended: dayString(b.ended), Counted: []string{}, Named: append(append([]string{}, b.wrong...), b.named...)}}
		if out[i].Levels == nil {
			out[i].Levels = []int{}
		}
		if e, ok := roster.Find(b.key); b.keyed && ok {
			since[i] = e.Since
		}
		pulls[i] = map[pullOf]bool{}
	}
	var named []string
	for _, r := range reads {
		m := r.Mark
		if m == nil {
			continue
		}
		row := fmt.Sprintf("%s row %d", ReadsFile, r.Line)
		var of []int
		for i, b := range batches {
			if b.keyed && b.key == r.Key && !b.from.IsZero() && b.from.String() == m.Batch {
				of = append(of, i)
			}
		}
		switch len(of) {
		case 0:
			cell := m.Batch
			if _, err := time.Parse(time.DateOnly, cell); err != nil {
				cell = strconv.Quote(printable(cell))
			}
			named = append(named, fmt.Sprintf("%s: batch %s names no batch of entry %s in %s, so the read counts under none", row, cell, r.Key, ReaderShadowsFile))
			continue
		case 1:
		default:
			for _, i := range of {
				out[i].Named = append(out[i].Named, fmt.Sprintf("%s: batch %s is the from of %d batches of entry %s, so the read counts under none of them", row, m.Batch, len(of), r.Key))
			}
			continue
		}
		i := of[0]
		b, o := batches[i], &out[i]
		if len(b.wrong) > 0 {
			o.Named = append(o.Named, fmt.Sprintf("%s: its batch is given no state, so the read counts under none", row))
			continue
		}
		if why := b.holds(r, since[i]); why != "" {
			o.Named = append(o.Named, row+": "+why)
			continue
		}
		pull := pullOf{strings.ToLower(r.Repo), r.PR}
		if pulls[i][pull] {
			continue
		}
		if len(o.Counted) >= b.count {
			o.Named = append(o.Named, fmt.Sprintf("%s: the batch's count, %d, was reached before it, so the read counts under none", row, b.count))
			continue
		}
		pulls[i][pull] = true
		o.Counted = append(o.Counted, pullName(r))
		if m.Day.Start().After(latest[i].Start()) {
			latest[i] = m.Day
		}
	}
	for i, b := range batches {
		if len(b.wrong) == 0 {
			out[i].judge(b.from, b.ended, today, since[i], latest[i])
		}
	}
	return out, named
}

// holds says why batch b does not hold read r, which names it, or "" where it
// does, the first that holds: r is not a first read; not of round 1; its day
// is before b's from, or on or after its ended; or its day is on or after
// since, its entry's, where that is after b's from, the entry's move closing
// the batch. A read's level is never a reason: one opted up or down to
// another level's readers carries the batch of the row it is opted into, so
// its mark alone says which batch it is of.
func (b *readerBatch) holds(r Read, since charter.Day) string {
	m := r.Mark
	switch {
	case m.Kind != "first":
		return fmt.Sprintf("read_kind %q is not first, and a batch counts first reads alone, so the read counts under none", printable(m.Kind))
	case m.Round != "1":
		return fmt.Sprintf("round %q is not 1, and a batch counts first reads alone, so the read counts under none", printable(m.Round))
	case m.Day.Start().Before(b.from.Start()):
		return fmt.Sprintf("its day, %s, is before the batch's from, so the read counts under none", m.Day)
	case !b.ended.IsZero() && !m.Day.Start().Before(b.ended.Start()):
		return fmt.Sprintf("its day, %s, is on or after the batch's ended, %s, so the read counts under none", m.Day, b.ended)
	case !since.IsZero() && since.Start().After(b.from.Start()) && !m.Day.Start().Before(since.Start()):
		return fmt.Sprintf("its day, %s, is on or after its entry's move, its since %s, after the batch's from, so the read counts under none", m.Day, since)
	}
	return ""
}

// pullName names a read's pull request as a reader batch's counted list
// holds it: its repo and number, or its number alone where it gives none.
func pullName(r Read) string {
	if r.Repo == "" {
		return "#" + strconv.Itoa(r.PR)
	}
	return printable(r.Repo) + "#" + strconv.Itoa(r.PR)
}

// levelsSaid are levels as a person reads them: 3, 4, and 5.
func levelsSaid(levels []int) string {
	said := make([]string, len(levels))
	for i, level := range levels {
		said[i] = strconv.Itoa(level)
	}
	switch len(said) {
	case 0:
		return "none"
	case 1:
		return said[0]
	case 2:
		return said[0] + " and " + said[1]
	}
	return strings.Join(said[:len(said)-1], ", ") + ", and " + said[len(said)-1]
}

// dayString is a day written YYYY-MM-DD, "" for none.
func dayString(d charter.Day) string {
	if d.IsZero() {
		return ""
	}
	return d.String()
}

// oneLine is text on one line, each line break a space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
