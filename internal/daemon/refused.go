package daemon

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Why a refused start waits (backoff.go), from the child's end to the reason that
// its ticket is told and serve status shows (waits.go).

// waitRefusedStart is the kind of every refusal that has no code. One that has a
// code has it for its kind.
const waitRefusedStart = "refused_start"

// refusedMark follows a start's key in that of the reason its refusal is told by,
// which stands beside whatever else the pick passes the same start over for.
const refusedMark = "#refused"

// What a person reads of a refused start: what the machine did not start, why, and
// that it is tried again by itself.
const (
	sayNoRun            = "did not start this ticket's run"
	sayNoShadow         = "did not start this ticket's shadow"
	sayRunRefused       = "its run was refused before its claim: "
	sayRunNotStarted    = "its run could not be started: "
	sayShadowRefused    = "its shadow was refused before it started: "
	sayShadowNotStarted = "its shadow could not be started: "
	// How a child ended that gave no error of its own.
	sayEndedBySignal = "it was ended by a signal, "
	sayEndedWithExit = "it ended with exit status "
	saySaidLast      = ", and said last: "
	saySaidNothing   = ", and said nothing"
	// Why, where the kind alone is known, as in the Architect's session.
	sayRefusedByCode = "the last start was refused with the code "
	sayRefusedNoCode = "the last start was refused, or could not be made, for a reason that has no code"
	sayTicketIsTold  = ", and the ticket is told the run's own words"
	sayTriedAgain    = "; it is tried again by itself, after a wait of one minute that grows to 15"
)

var (
	// fileAddress is what stands before the path in a file's address.
	fileAddress = regexp.MustCompile("(?i)\\bfile://[^/\\s'\"`]*")
	// otherFolder is where a path from the root on begins, with the character
	// before it. The path of a URL is none, since what stands before it is neither
	// a space nor a mark.
	otherFolder = regexp.MustCompile("(?:^|[\\s'\"`(\\[{<=:,;|+])/[^\\s/]")
)

func refusedKey(key string) string { return key + refusedMark }

// refusal is why a start of builder's was refused: its kind, and in words what was
// refused and why, the run's own.
type refusal struct {
	builder string
	kind    string
	words   string
}

func isRefusal(kind string) bool {
	return kind == waitRefusedStart || cli.KnownCode(kind)
}

// refusalOf is why child c, which has claimed nothing, was refused or not started.
func (s *server) refusalOf(c *child) *refusal {
	c.mu.Lock()
	code := string(c.errCode)
	c.mu.Unlock()
	r := &refusal{builder: printableBuilder(c.Builder), kind: waitRefusedStart}
	if cli.KnownCode(code) {
		r.kind = code
	}
	switch started := c.wait != nil; {
	case c.Shadow && started:
		r.words = sayShadowRefused
	case c.Shadow:
		r.words = sayShadowNotStarted
	case started:
		r.words = sayRunRefused
	default:
		r.words = sayRunNotStarted
	}
	r.words += s.tellable(c.whyRefused())
	return r
}

// whyRefused is why a child that claimed nothing did not start or ended: its error
// whole, or how it ended and only then its last line, which may be one of progress.
func (c *child) whyRefused() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.wait == nil:
		return c.lastErr
	case c.wholeErr != "":
		return c.wholeErr
	}
	ended := sayEndedWithExit + c.exitCode()
	if by := c.endSignal(); by != "" {
		ended = sayEndedBySignal + by
	}
	if c.lastErr == "" {
		return ended + saySaidNothing
	}
	return ended + saySaidLast + c.lastErr
}

// tellable is a run's words as a ticket may have them, on one line. The secrets go
// first, while they are whole, and an address's login with them, then this
// machine's folders, and the cut is last.
func (s *server) tellable(words string) string {
	words = vcs.WithoutURLLogin(s.o.Secrets.RedactPrintable(words))
	words = run.Placeless(fileAddress.ReplaceAllString(words, ""), s.foldersHere())
	return vcs.Printable(strings.TrimSuffix(strings.TrimSpace(withoutFolders(words)), "."), againReasonMax)
}

// withoutFolders is words with each path from the root on by its last part alone.
// Such a path goes up to a space, and one in quotes to the one that closes them.
func withoutFolders(words string) string {
	said := ""
	for {
		at := otherFolder.FindStringIndex(words)
		if at == nil {
			return said + words
		}
		from := at[0] + strings.Index(words[at[0]:], "/")
		before, found := words[:from], words[from:]
		to := strings.IndexFunc(found, unicode.IsSpace)
		if from > 0 && strings.Contains("'\"`", before[from-1:]) {
			if closes := closing(found, before[from-1]); closes >= 0 {
				to = closes
			}
		}
		if to < 0 {
			to = len(found)
		}
		said += before + "…/" + path.Base(found[:to])
		words = found[to:]
	}
}

// closing is where quote closes in text, past one that a backslash escapes, and -1
// where it does not.
func closing(text string, quote byte) int {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case quote:
			return i
		}
	}
	return -1
}

// foldersHere are saasy's root and the user's home, each also by the path that its
// files really have.
func (s *server) foldersHere() []run.Hidden {
	here := []run.Hidden{{Path: s.o.Paths.Root, As: "<root>"}}
	if home, err := os.UserHomeDir(); err != nil {
		s.log.Warn("the home folder is not known, so a ticket is told a path in it by its last part alone", "error", err.Error())
	} else {
		here = append(here, run.Hidden{Path: home, As: "~"})
	}
	for _, h := range here {
		if real, err := filepath.EvalSymlinks(h.Path); err != nil {
			s.log.Warn("where a folder's files really are is not known, so a ticket is told a path there by its last part alone", "folder", h.Path, "error", err.Error())
		} else if real != h.Path {
			here = append(here, run.Hidden{Path: real, As: h.As})
		}
	}
	return here
}

// takeRefusals brings the reasons that stand in line with the refusals that the
// children's ends left. A start whose run has claimed got past its own. The words
// of a reason stay those of its comment once that is said.
func (s *server) takeRefusals() {
	var claimed []string
	for _, c := range s.children.all() {
		if c.RunID() != "" {
			claimed = append(claimed, c.key())
		}
	}
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	for _, key := range claimed {
		delete(s.backoffs, key)
	}
	for key, w := range s.standing {
		if isRefusal(w.kind) && s.backoffs[strings.TrimSuffix(key, refusedMark)].why == nil {
			delete(s.standing, key)
		}
	}
	for key, last := range s.backoffs {
		if last.why == nil {
			continue
		}
		r := reason{builder: last.why.builder, kind: last.why.kind, refused: last.why.words}
		w := s.standing[refusedKey(key)]
		if w == nil || !w.same(r) {
			w = &standing{ticket: strings.TrimSuffix(key, shadowKey), start: startTurn, since: s.now()}
			if isShadowKey(key) {
				w.start = startShadow
			}
			if s.standing == nil {
				s.standing = map[string]*standing{}
			}
			s.standing[refusedKey(key)] = w
		}
		if !w.said {
			w.reason = r
		}
	}
}

// judgeRefused has the tick say each such reason that is not said yet, on its
// ticket as the pick read it. One whose next start goes already waits, since that
// start may get past it.
func (s *server) judgeRefused(candidates []*ticket.Ticket, shadows []shadowOwed) {
	judge := func(t *ticket.Ticket, shadow bool) {
		key := keyOf(t.ID, shadow)
		w := s.standing[refusedKey(key)]
		if w == nil || s.children.running(key) {
			return
		}
		w.version, w.judged, w.heldBack = t.Version, true, shadow && s.heldBack(t)
		s.judgedOrder = append(s.judgedOrder, refusedKey(key))
	}
	for _, t := range candidates {
		judge(t, false)
	}
	for _, o := range shadows {
		judge(o.t, true)
	}
}

// refusedWords are the words of a refusal's reason: the run's own, or, where the
// kind alone is known, that the ticket is told them.
func (r reason) refusedWords() string {
	switch {
	case r.refused != "":
		return r.refused + sayTriedAgain
	case r.kind == waitRefusedStart:
		return sayRefusedNoCode + sayTicketIsTold + sayTriedAgain
	}
	return sayRefusedByCode + r.kind + sayTicketIsTold + sayTriedAgain
}
