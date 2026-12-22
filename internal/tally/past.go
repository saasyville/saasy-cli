package tally

import "slices"

// This file holds a row's own past, where the units a percentage counted are
// split at the last evaluation's day and the later half is assessed against
// the earlier; and the flag, which finds where a row of an entry that takes
// work is behind its own past, its leader, or half, or ahead of the worst of
// the tier above, once from today's counts and once from the units up to the
// evaluation's day, and prints what only today's count finds, or finds on
// enough counts where the evaluation's found it on too few alone. Neither is
// stored: each tally works both out again.

// unit is one unit a percentage counted: n toward its total, 1 for a read's
// finding, a build, or a shadow try, and the held highs to mediums of a pair
// for a shadow's part; count toward its count, a share of one for a split
// shadow's matched or beaten; of, the pull request, build, shadow try, or
// ticket it is of; and day, the day the own past and the flag split it by, ""
// for none.
type unit struct {
	count float64
	n     int
	of    string
	day   string
}

// oneOf is a unit of one toward a total, and toward its count where yes, of
// of on day.
func oneOf(yes bool, of, day string) unit {
	u := unit{n: 1, of: of, day: day}
	if yes {
		u.count = 1
	}
	return u
}

// units are a row's units, by the percentage they counted toward.
type units map[string][]unit

// percentageOf is the percentage of the units of us whose day keep holds: the
// sum of their counts out of the sum of their totals, over the distinct pull
// requests, builds, shadow tries, or tickets they are of, its span's From the
// earliest of their days.
func percentageOf(us []unit, keep func(day string) bool) Percentage {
	var count float64
	n, from := 0, ""
	of := map[string]bool{}
	for _, u := range us {
		if !keep(u.day) {
			continue
		}
		count += u.count
		n += u.n
		of[u.of] = true
		from = earliest(u.day, from)
	}
	return percentage(count, n, len(of), Span{From: from})
}

// halves split us at the day at: after, the units dated after it and, where
// upTo is not "", on or before upTo; before, those dated on or before at; and
// how many have no day, in neither.
func halves(us []unit, at, upTo string) (after, before Percentage, undated int) {
	after = percentageOf(us, func(day string) bool { return day > at && (upTo == "" || day <= upTo) })
	before = percentageOf(us, func(day string) bool { return day != "" && day <= at })
	for _, u := range us {
		if u.day == "" {
			undated++
		}
	}
	return after, before, undated
}

// Past is a percentage of a row set against its own past: Assessment, its
// units dated after the last evaluation's day, After, against those dated on
// or before it, Before, as one percentage is against another (assessAgainst),
// and Early, marked where either half rests on too few, its standing given
// all the same; and Undated, how many units it counted have no day, in
// neither half. NoEvaluation marks one with no evaluation to split at, which
// has no halves, no assessment, and no mark. Its JSON says the assessment as
// its standing, apart from the row's assessments against a leader.
type Past struct {
	Metric       string      `json:"metric"`
	Assessment   Standing    `json:"standing"`
	Early        bool        `json:"early"`
	NoEvaluation bool        `json:"no_evaluation,omitempty"`
	After        *Percentage `json:"after,omitempty"`
	Before       *Percentage `json:"before,omitempty"`
	Undated      int         `json:"undated"`
}

// pastOf is the own past of the percentage metric over its units us, split at
// ev's day.
func pastOf(metric string, us []unit, ev Evaluation) Past {
	if ev.Day == "" {
		return Past{Metric: metric, NoEvaluation: true}
	}
	after, before, undated := halves(us, ev.Day, "")
	p := Past{Metric: metric, After: &after, Before: &before, Undated: undated}
	p.Assessment, p.Early = assessAgainst(directions[metric], after, before)
	return p
}

// ownPasts sets the own past of each row of rows on each percentage of
// assessed it holds, the percentages its assessments are on, split at ev's
// day. A row with no place for an own past has none.
func ownPasts(rows []rated, assessed []string, ev Evaluation) {
	for _, r := range rows {
		if r.past == nil {
			continue
		}
		for _, metric := range assessed {
			if _, ok := r.percentages[metric]; ok {
				*r.past = append(*r.past, pastOf(metric, r.units[metric], ev))
			}
		}
	}
}

// Versus is the comparison a case of the flag holds: behind its own past;
// behind its tier's leader; ahead of the worst entry of the tier above; or,
// for a shadow's part of its paired findings, behind half.
type Versus int

const (
	VersusOwnPast Versus = iota + 1
	VersusLeader
	VersusWorstAbove
	VersusHalf
)

// String is the comparison's word, as the JSON prints it.
func (v Versus) String() string {
	switch v {
	case VersusOwnPast:
		return "own-past"
	case VersusLeader:
		return "leader"
	case VersusWorstAbove:
		return "worst-above"
	case VersusHalf:
		return "half"
	}
	return ""
}

// MarshalText writes the comparison as its word.
func (v Versus) MarshalText() ([]byte, error) { return []byte(v.String()), nil }

// Case is a case of the flag that fires: an entry, by its key and its tier,
// that takes work; a level; a kind, reader, assigned, or shadow; a core
// percentage; and the comparison it holds, Versus, with its assessment,
// Early, marked where the comparison is marked early, and Other, the key of
// the leader or of the worst of the tier above it is set against, "" for its
// own past and half.
type Case struct {
	Key        string   `json:"key"`
	Tier       int      `json:"tier"`
	Level      int      `json:"level"`
	Kind       string   `json:"kind"`
	Metric     string   `json:"metric"`
	Versus     Versus   `json:"versus"`
	Assessment Standing `json:"assessment"`
	Early      bool     `json:"early"`
	Other      string   `json:"other,omitempty"`
}

// caseKey names a case whatever its assessment, its mark, and the entry it
// is set against: its entry, level, kind, percentage, and comparison.
type caseKey struct {
	key, kind, metric string
	level             int
	versus            Versus
}

// name is the case's caseKey.
func (c Case) name() caseKey {
	return caseKey{key: c.Key, kind: c.Kind, metric: c.Metric, level: c.Level, versus: c.Versus}
}

// flagRows are every row of entries the flag judges, a Builder's and a
// reader's, in the order of entries.
func flagRows(entries []Entry) []rated {
	var rows []rated
	for i := range entries {
		rows = append(rows, builderRowsOf(&entries[i])...)
		rows = append(rows, readerRowsOf(&entries[i])...)
	}
	return rows
}

// flagOf are the cases of the flag that fire among rows against ev, the last
// evaluation. It works the cases out twice through holding: now, from the
// percentages the rows print, and then, from their units dated on or before
// ev's day alone, whose own past splits at ev.Before and is none where ev has
// no evaluation before it. It keeps the cases of now that then lacks, and
// those of now not early that then holds only early, so that a case first
// seen on too few counts is seen again once its counts are enough; or every
// case of now where there is no evaluation; in the order of rows, then of the
// core percentages, then of the comparisons.
func flagOf(rows []rated, ev Evaluation) []Case {
	now := holding(rows, func(r rated, metric string) Percentage { return r.percentages[metric] }, func(r rated, metric string) (Percentage, Percentage, bool) {
		if ev.Day == "" {
			return Percentage{}, Percentage{}, false
		}
		after, before, _ := halves(r.units[metric], ev.Day, "")
		return after, before, true
	})
	fired := []Case{}
	if ev.Day == "" {
		return append(fired, now...)
	}
	then := holding(rows, func(r rated, metric string) Percentage {
		return percentageOf(r.units[metric], func(day string) bool { return day != "" && day <= ev.Day })
	}, func(r rated, metric string) (Percentage, Percentage, bool) {
		if ev.Before == "" {
			return Percentage{}, Percentage{}, false
		}
		after, before, _ := halves(r.units[metric], ev.Before, ev.Day)
		return after, before, true
	})
	// sure is each case that held then, by its name: true where it held not
	// early, false where it held only early.
	sure := map[caseKey]bool{}
	for _, c := range then {
		sure[c.name()] = sure[c.name()] || !c.Early
	}
	for _, c := range now {
		if was, held := sure[c.name()]; !held || !was && !c.Early {
			fired = append(fired, c)
		}
	}
	return fired
}

// flagged are the core percentages the flag judges: the readers', then the
// Builders'. A row is judged on those it holds.
var flagged = slices.Concat(CorePercentages, BuilderCorePercentages)

// holding are the cases that hold among rows, each row's percentages read by
// pct and the halves of its own past by past, which reports false where there
// are none. Only a row of an entry that takes work has cases, on the core
// percentages it holds: behind its own past on any of them; behind half on a
// shadow's part; and on the others, behind the leader of its tier, level, and
// kind (lead), or ahead of the worst of the tier above at that level and kind
// (worstOf), each picked from the rows of entries that take work. A case
// holds whether or not its comparison is marked early, and carries the mark.
func holding(rows []rated, pct func(r rated, metric string) Percentage, past func(r rated, metric string) (after, before Percentage, ok bool)) []Case {
	type place struct {
		tier, level  int
		kind, metric string
	}
	pool := map[place][]candidate{}
	for _, r := range rows {
		if !takesWork(*r.e) {
			continue
		}
		for _, metric := range flagged {
			if _, ok := r.percentages[metric]; ok && metric != ShadowPart {
				at := place{r.e.Tier, r.level, r.kind, metric}
				pool[at] = append(pool[at], candidate{r.e.Key, pct(r, metric)})
			}
		}
	}
	var out []Case
	for _, r := range rows {
		if !takesWork(*r.e) {
			continue
		}
		kind := r.kind
		if kind == "" {
			kind = KindReader
		}
		for _, metric := range flagged {
			if _, ok := r.percentages[metric]; !ok {
				continue
			}
			d, p := directions[metric], pct(r, metric)
			// holds adds the case of comparison v where it came out as want,
			// marked early as its comparison is.
			holds := func(v Versus, want, s Standing, marked bool, other string) {
				if s == want {
					out = append(out, Case{Key: r.e.Key, Tier: r.e.Tier, Level: r.level, Kind: kind, Metric: metric, Versus: v, Assessment: s, Early: marked, Other: other})
				}
			}
			if after, before, ok := past(r, metric); ok {
				s, marked := assessAgainst(d, after, before)
				holds(VersusOwnPast, Behind, s, marked, "")
			}
			if metric == ShadowPart {
				s, marked := againstHalf(p)
				holds(VersusHalf, Behind, s, marked, "")
				continue
			}
			if cands := pool[place{r.e.Tier, r.level, r.kind, metric}]; len(cands) > 0 {
				if leader, _ := lead(d, cands); leader.key != r.e.Key {
					s, marked := assessAgainst(d, p, leader.p)
					holds(VersusLeader, Behind, s, marked, leader.key)
				}
			}
			if worst, ok := worstOf(d, pool[place{r.e.Tier + 1, r.level, r.kind, metric}]); ok {
				s, marked := assessAgainst(d, p, worst.p)
				holds(VersusWorstAbove, Ahead, s, marked, worst.key)
			}
		}
	}
	return out
}

// worstOf is the worst of cands by direction d: lead's pick under the
// opposite direction, among those not early where any is and the worst of
// them all where every one is early, so a tie is broken as lead breaks one;
// false where cands holds none. An assessment against an early worst is
// marked early, as one against an early leader is.
func worstOf(d Direction, cands []candidate) (candidate, bool) {
	if len(cands) == 0 {
		return candidate{}, false
	}
	other := Higher
	if d == Higher {
		other = Lower
	}
	worst, _ := lead(other, cands)
	return worst, true
}
