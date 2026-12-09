package studioindex

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// The size and name limits a sync's commit is held to: each file it adds or
// changes within its tier's lines and characters in the budgets, and each
// name new to the studio within MaxName characters. What the last synced
// commit holds is not judged, so a file pushed past its limit, or a limit
// lowered, is judged at the file's next change.

// MaxName is the most characters a name new to the studio holds: a file's
// counted without its extension, a folder's whole.
const MaxName = 64

// maxJudged bounds a file the size check reads; one larger is refused unread.
const maxJudged = 8 << 20

// remoteCopy ends the name of the copy of origin's version a pull keeps
// beside a file both sides changed, which a person settles by hand. Limits
// skips every path ending in it, a pull's copy or any other file, judging
// neither its name nor its size; the pull's merge commits the copy, so it
// reaches origin unjudged.
const remoteCopy = ".remote"

// syncWrites is each file the sync writes, which holds nothing a person can
// shrink: the indexes, and the board, judged once written (BoardLimit).
var syncWrites = map[string]bool{
	path.Join(config.StudioDecisionsDir, config.StudioIndexFile): true,
	specsIndex: true,
	path.Join(config.StudioResearchDir, config.StudioIndexFile): true,
	path.Join(config.StudioTracksDir, config.StudioIndexFile):   true,
	boardFile: true,
}

// Limits judges each path of change still on disk, but one ending in
// remoteCopy: its name, and each folder's on its way, where the last synced
// commit does not hold them, a LongName problem past MaxName; and, a regular
// file the sync does not write whose path a tier of the budgets matches and
// whose bytes the last synced commit does not hold, its lines and
// characters, a PastLimit problem past either, its mend by the file's kind
// (config.SizeMend). budgets is read once, at the first file to judge; one
// that cannot be read refuses the sync. Read is each file judged by its
// size, which the staging is held to (Unchecked); Folder is the studio's top.
func Limits(studio string, change Change, budgets func() (templates.Budgets, error)) Result {
	judged := map[string]bool{}
	res := Result{Folder: ".", judges: func(p string) bool { return judged[p] }}
	root, err := openStudio(studio)
	if err != nil {
		res.skip(".", unopened(studio, err))
		return res
	}
	defer root.Close()
	var (
		b          templates.Budgets
		budgetsErr error
		read       bool
		named      = map[string]bool{}
	)
	for _, p := range change.Paths {
		if strings.HasSuffix(p, remoteCopy) {
			continue
		}
		info, err := root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		res.Problems = append(res.Problems, change.longNames(p, named)...)
		if err != nil {
			res.skip(p, unreadable(err))
			continue
		}
		if syncWrites[p] || !info.Mode().IsRegular() {
			continue
		}
		if !read {
			b, budgetsErr = budgets()
			read = true
			if budgetsErr != nil {
				res.skip(p, problem(Unreadable, "make the project's charter open (`saasy charter status` says why it does not), then sync again", "the size limits it is held to could not be read: %s", budgetsErr))
			}
		}
		if budgetsErr != nil {
			continue
		}
		tier := b.TierFor(p)
		if tier == nil {
			continue
		}
		if info.Size() > maxJudged {
			res.skip(p, problem(PastLimit, sizeMend(p), "it is %d bytes, more than the %d the sync reads of a file, and so past the %s tier's limits", info.Size(), maxJudged, tier.Name))
			continue
		}
		raw, pr := readJudged(studio, p)
		if pr != nil {
			res.skip(p, pr)
			continue
		}
		object := blobID(raw)
		if held, ok := change.Held[p]; ok && held == object && !change.Folders[p] {
			continue
		}
		judged[p] = true
		res.Read = append(res.Read, File{Path: p, Object: object})
		if lines, chars, past := pastTier(raw, tier); past {
			res.skip(p, problem(PastLimit, sizeMend(p), "it is %s, past %s", size(lines, chars), limits(tier)))
		}
	}
	return res
}

// BoardLimit judges the board the tracks' builder made (tracks, its Result),
// where it holds other bytes than the last synced commit's, by the tier its
// path matches: one past it is a PastLimit problem naming the plan, the file
// a person shrinks. None where the builder made no board, or where budgets
// cannot be read: Limits refuses budgets that cannot be read only where the
// change holds a file it reads them for, a regular file the sync does not
// write whose path does not end in remoteCopy, which Limits passes before
// that read, and where it holds none the board passes unjudged.
func BoardLimit(tracks Result, change Change, budgets func() (templates.Budgets, error)) []Problem {
	if tracks.Board == "" {
		return nil
	}
	if held, ok := change.Held[tracks.Board]; ok && held == blobID(tracks.board) {
		return nil
	}
	b, err := budgets()
	if err != nil {
		return nil
	}
	tier := b.TierFor(tracks.Board)
	if tier == nil {
		return nil
	}
	lines, chars, past := pastTier(tracks.board, tier)
	if !past {
		return nil
	}
	return []Problem{{Kind: PastLimit, File: planFile,
		Text: fmt.Sprintf("the board the sync writes from it, %s, is %s, past %s", tracks.Board, size(lines, chars), limits(tier)),
		Mend: sizeMend(planFile)}}
}

// longNames is a LongName problem for p's name and each folder's on its way
// that the last synced commit does not hold and that is longer than MaxName,
// each path judged once across calls (named).
func (c Change) longNames(p string, named map[string]bool) []Problem {
	var found []Problem
	parts := strings.Split(p, "/")
	for i := range parts {
		at := strings.Join(parts[:i+1], "/")
		_, held := c.Held[at]
		if held || named[at] {
			continue
		}
		named[at] = true
		name, what := parts[i], "folder's name, counted whole,"
		if i == len(parts)-1 {
			name, what = strings.TrimSuffix(name, path.Ext(name)), "file's name, counted without its extension,"
		}
		if n := utf8.RuneCountInString(name); n > MaxName {
			found = append(found, Problem{Kind: LongName, File: at,
				Text: fmt.Sprintf("its %s is %d characters, past the %d a name new to the studio may hold", what, n, MaxName),
				Mend: fmt.Sprintf("rename it within %d characters, then sync again", MaxName)})
		}
	}
	return found
}

// readJudged reads file, a path from the studio's top, as readFile does,
// every folder on the way opened as a plain one, at most maxJudged bytes.
func readJudged(studio, file string) ([]byte, *Problem) {
	folder, p, _ := openFolder(studio, path.Dir(file))
	if folder == nil {
		if p == nil {
			p = problem(Unreadable, "make it a plain file that can be read, or take it out", "its folder is gone")
		}
		return nil, p
	}
	defer folder.Close()
	raw, err := safefs.ReadIn(folder, path.Base(file), maxJudged)
	if err != nil {
		return nil, unreadable(err)
	}
	return raw, nil
}

// pastTier counts content's lines, as the size hook counts them, and its
// characters, each a Unicode code point, and reports whether either is past
// tier's limit; a tier with no limit in characters is past in lines alone.
func pastTier(content []byte, tier *templates.Tier) (lines, chars int, past bool) {
	lines = bytes.Count(content, []byte("\n"))
	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		lines++
	}
	chars = utf8.RuneCount(content)
	return lines, chars, lines > tier.Lines || tier.Characters > 0 && chars > tier.Characters
}

// size names a file's lines and characters.
func size(lines, chars int) string {
	unit := func(n int, word string) string {
		if n == 1 {
			return "1 " + word
		}
		return fmt.Sprintf("%d %ss", n, word)
	}
	return unit(lines, "line") + " and " + unit(chars, "character")
}

// limits names a tier and its limits.
func limits(tier *templates.Tier) string {
	if tier.Characters == 0 {
		return fmt.Sprintf("the %s tier's %d lines (it has no limit in characters)", tier.Name, tier.Lines)
	}
	return fmt.Sprintf("the %s tier's %d lines and %d characters", tier.Name, tier.Lines, tier.Characters)
}

// sizeMend is how a file of the studio past its tier is mended, by its kind
// (config.SizeMend), before the sync is run again.
func sizeMend(file string) string {
	return config.SizeMend(file, false) + ", then sync again"
}
