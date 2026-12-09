package studioindex

import (
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/scan"
)

// ScanList is the studio's exact list for the leak scan (scan.List), read
// from its folder as it stands on disk, so that a decision written since the
// last sync is in it:
//   - the names, without .md, of the entries directly in the decisions'
//     folder, a folder left out, that are decisions' IDs (isID), so that the
//     index, a half-written name, and a conflict's .remote file are not;
//   - the code of each living spec (livingSpec), read from its front matter
//     as the sync reads it (HeldIn), and each code the retired codes' list
//     holds (retiredCodes).
//
// A decision whose short name begins with example, and the code EX, are kept
// for examples and left out. A studio with no decisions' folder gives no
// decision ID, and one with no living spec and no retired list no code. The
// problem names what could not be read: the studio's own folder, missing or
// a link among it; a folder that cannot be listed; a living spec that cannot
// be read, or whose front matter does not read or names no code; and a
// retired list that cannot be read or does not parse.
func ScanList(studio string) (scan.List, *Problem) {
	var list scan.List
	decisions, entries, p := listedIn(studio, config.StudioDecisionsDir)
	if p != nil {
		return scan.List{}, p
	}
	if decisions != nil {
		decisions.Close()
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".md")
		if ok && !e.IsDir() && isID(id) && !strings.HasPrefix(shortName(id), exampleName) {
			list.Decisions = append(list.Decisions, id)
		}
	}

	codes := map[string]bool{}
	specs, entries, p := listedIn(studio, specsDir)
	if p != nil {
		return scan.List{}, p
	}
	if specs != nil {
		defer specs.Close()
	}
	for _, e := range entries {
		file := path.Join(specsDir, e.Name())
		if e.IsDir() || !livingSpec(file) {
			continue
		}
		raw, p := readEntry(specs, e.Name(), false)
		if p != nil {
			p.File = file
			return scan.List{}, p
		}
		code := HeldIn(strings.TrimSuffix(e.Name(), ".md"), raw).Code
		if code == "" {
			return scan.List{}, &Problem{Kind: MissingField, File: file,
				Text: "its front matter does not read, or names no code, and the leak scan refuses its statements' IDs by their code",
				Mend: "give it front matter that reads, with code: and the area's code in capital letters, as `saasy studio sync` checks it"}
		}
		codes[code] = true
	}
	switch raw, p, missing := readFile(studio, retiredFile); {
	case p != nil:
		return scan.List{}, p
	case !missing:
		retired, found, read := retiredCodes(raw)
		if !read {
			return scan.List{}, &found[0]
		}
		for code := range retired {
			codes[code] = true
		}
	}
	delete(codes, exampleCode)
	if len(codes) > 0 {
		list.Codes = sortedKeys(codes)
	}
	return list, nil
}

// listedIn opens dir, a folder from the studio's top, as the sync opens it,
// and lists what it holds: nil and no problem where it is missing.
func listedIn(studio, dir string) (*os.Root, []fs.DirEntry, *Problem) {
	folder, p, _ := openFolder(studio, dir)
	if folder == nil {
		return nil, nil, p
	}
	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		folder.Close()
		p := unreadable(err)
		p.File = dir
		return nil, nil, p
	}
	return folder, entries, nil
}
