package studioindex

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
)

// The places the studio's layout has left: the criteria once stood in a folder
// under the blueprints, and the project's rules in the handbook, under a
// heading of their own. saasy reads neither place, so a studio that still uses
// one would lose its criteria or its rules in silence. It is refused instead,
// and told what to move where.

// oldRulesHeading is the handbook's level-two heading, in any letter case, the
// project's rules once stood under.
const oldRulesHeading = "Rules"

// judgesOldPlaces is the files OldPlaces judges: the handbook, its one file
// and each Markdown file directly in its folder of parts, and whatever stands
// at the criteria's old folder or in it.
func judgesOldPlaces(p string) bool {
	return p == config.StudioHandbookFile || path.Dir(p) == config.StudioHandbookDir && strings.HasSuffix(p, ".md") ||
		p == config.StudioOldCriteriaDir || strings.HasPrefix(p, config.StudioOldCriteriaDir+"/")
}

// OldPlaces finds what the studio still keeps where the layout no longer has
// it: a file at any depth of the criteria's old folder, one problem for the
// folder; and the old heading of the project's rules in a file of the
// handbook, one problem for each file. Folders that hold no file are no
// problem, since git keeps none and a move may leave them. Nothing else of the
// handbook is judged but that each of its files can be read as a plain one,
// for a heading in a file that cannot be read would go unsaid. Its Folder is
// the one that holds both places, and it writes no index.
func OldPlaces(studio string) Result {
	res := Result{Folder: config.StudioBlueprintsDir, judges: judgesOldPlaces}
	criteria, p, _ := openFolder(studio, config.StudioOldCriteriaDir)
	switch {
	case criteria != nil:
		defer criteria.Close()
		p = oldCriteria(criteria)
	case p != nil && p.File == ".":
		res.Problems = append(res.Problems, *p)
		return res
	case p != nil:
		// Made a plain folder, it would be refused next for what it holds.
		p.Mend = fmt.Sprintf("take it out, or make it a plain folder and move what it holds to %s/, at the studio's top", config.StudioCriteriaDir)
	}
	if p != nil {
		res.Problems = append(res.Problems, *p)
	}
	judge := func(file string, raw []byte) {
		res.Read = append(res.Read, File{Path: file, Object: blobID(raw)})
		for _, s := range markdown.Parse(raw).Sections() {
			if s.Level != 2 || !strings.EqualFold(s.Text, oldRulesHeading) {
				continue
			}
			res.Problems = append(res.Problems, inLines([]lined{{s.Line, Problem{Kind: OldPlace, File: file,
				Text: fmt.Sprintf("the level-two heading %q is where the project's rules once stood, and saasy reads no rule from the handbook", s.Text),
				Mend: fmt.Sprintf("move its rules to %s, each with its table in %s, and take the heading out, with any other of that name in the file", rulesFile, rolesFile)}}})...)
			return
		}
	}
	raw, p, missing := readFile(studio, config.StudioHandbookFile)
	switch {
	case p != nil:
		res.Problems = append(res.Problems, *p)
	case !missing:
		judge(config.StudioHandbookFile, raw)
	}
	folder, p, _ := openFolder(studio, config.StudioHandbookDir)
	if p != nil {
		res.Problems = append(res.Problems, *p)
	}
	if folder == nil {
		return res
	}
	defer folder.Close()
	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		p := unreadable(err)
		p.File = config.StudioHandbookDir
		res.Problems = append(res.Problems, *p)
	}
	for _, e := range entries {
		name, file := e.Name(), path.Join(config.StudioHandbookDir, e.Name())
		if !strings.HasSuffix(name, ".md") || e.IsDir() {
			continue
		}
		var raw []byte
		var p *Problem
		if strings.IndexFunc(name, cli.Unseen) >= 0 {
			p = problem(UnprintableName, "rename it with no character that draws nothing: no control, format, or blank character but a plain space", "its name holds a character that draws nothing")
		} else {
			raw, p = readEntry(folder, name, false)
		}
		if p != nil {
			p.File = file
			res.Problems = append(res.Problems, *p)
			continue
		}
		judge(file, raw)
	}
	return res
}

// oldCriteria is the problem of the criteria's old folder, folder: nil where
// it holds no file at any depth. A link is a file here, since git keeps it as
// one, and so is anything else that is no folder. The first one found is
// named, so that a file no listing shows, a hidden one, is not looked for in
// vain.
func oldCriteria(folder *os.Root) *Problem {
	var found *Problem
	_ = fs.WalkDir(folder.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			found = unreadable(err)
			found.File = path.Join(config.StudioOldCriteriaDir, p)
		case !d.IsDir():
			found = problem(OldPlace, fmt.Sprintf("move the folder to %s/, at the studio's top, each file in it keeping its path there", config.StudioCriteriaDir),
				"the folder still holds files, %q the first of them, and saasy reads the criteria from %s/ alone", p, config.StudioCriteriaDir)
			found.File = config.StudioOldCriteriaDir
		default:
			return nil
		}
		return fs.SkipAll
	})
	return found
}
