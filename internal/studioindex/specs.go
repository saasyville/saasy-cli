package studioindex

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/config"
)

var (
	specsDir     = path.Join(config.StudioBlueprintsDir, config.StudioSpecsDir)
	specsIndex   = path.Join(config.StudioBlueprintsDir, config.StudioSpecsIndexFile)
	retiredFile  = path.Join(config.StudioBlueprintsDir, config.StudioRetiredFile)
	retiredMend  = "write the retired codes as one [[retired]] table per code, each its code, its date (unquoted, as 2026-01-02), and into, the list of the specs' names it split into, each code once"
	specNameMend = "a spec's name and its code are final once synced"
)

func specFile(name string) string { return path.Join(specsDir, name+".md") }

// livingSpec reports whether a path from the studio's top is a living spec's
// file: a Markdown file directly in the specs' folder, but its index and an
// old spec.
func livingSpec(p string) bool {
	rest, ok := strings.CutPrefix(p, specsDir+"/")
	return ok && !strings.Contains(rest, "/") && strings.HasSuffix(rest, ".md") && rest != config.StudioIndexFile && !OldSpec(rest)
}

// SpecsAt is what the last synced commit holds of the living specs, the input
// the specs' checks compare with: each living spec's Held, and the codes its
// retired codes' list holds (RetiredCodes).
type SpecsAt struct {
	Specs   []Held
	Retired []string
}

// strayMend says what the specs' folder holds in place of a folder no
// S-number names.
const strayMend = "a living spec is one Markdown file, " + config.StudioSpecsDir + "/<name>.md: make the folder's text one, or take the folder out"

// Specs makes the living specs' index, sorted by name, each its name, its
// title, its code, and its layer, and finds every way they break their
// format: each spec's own problems (CheckSpec, against the form, read only
// where a living spec stands, and once), a statement ID or a code two specs
// hold, the retired codes' list, and what synced, what the last synced commit
// holds of the living specs, makes final. An old spec, a folder or a file
// named by its S-number, is neither listed nor judged, and any other folder
// there is refused; a folder with no living spec writes no index. A
// statement whose Test: line names a backlog ticket is a TestOwed problem,
// for the caller to warn of.
func Specs(studio string, form func() (SpecForm, error), synced SpecsAt) Result {
	var (
		read     = map[string]Spec{}
		owed     []Problem
		got      SpecForm
		formErr  error
		formRead bool
	)
	res, names, listed := build(studio, format{
		dir: specsDir, heading: "Specs", columns: "Name | Title | Code | Layer", skip: OldSpec, lined: true,
		folder: func(name string) *Problem {
			return problem(Shape, strayMend, "it is a folder, and its name is no S-number, which an old spec's folder is named by")
		},
		row: func(name string, doc document) ([]string, []Problem) {
			if !formRead {
				got, formErr = form()
				formRead = true
				if formErr != nil {
					return nil, []Problem{*problem(Unreadable, "make the project's charter open (`saasy charter status` says why it does not), then sync again", "the spec template it is held to could not be read: %s", formErr)}
				}
			}
			if formErr != nil {
				return nil, nil
			}
			spec, found := checkSpec(doc, got)
			read[name] = spec
			found = slices.DeleteFunc(found, func(p Problem) bool {
				if p.Kind == TestOwed {
					p.File = specFile(name)
					owed = append(owed, p)
				}
				return p.Kind == TestOwed
			})
			return []string{spec.Title, spec.Code, spec.Layer}, found
		},
	})
	writes := len(names) > 0
	res.judges = func(p string) bool { return livingSpec(p) || p == retiredFile || writes && p == specsIndex }
	if !writes {
		res.Index, res.content = "", nil
	}
	if !listed || formErr != nil {
		return res
	}
	retired, listRead := map[string]bool{}, true
	if raw, p, missing := readFile(studio, retiredFile); p != nil {
		res.Problems = append(res.Problems, *p)
		listRead = false
	} else if !missing {
		res.Read = append(res.Read, File{Path: retiredFile, Object: blobID(raw)})
		var found []Problem
		retired, found, listRead = retiredCodes(raw)
		res.Problems = append(res.Problems, found...)
	}
	// A code the last synced commit's list retired stays retired, whatever
	// the list holds now; a list that does not read is its own problem.
	for _, code := range synced.Retired {
		if !retired[code] && listRead {
			res.Problems = append(res.Problems, Problem{Kind: Removed, File: retiredFile,
				Text: fmt.Sprintf("the last synced commit lists the retired code %q, and the list lacks it", code),
				Mend: "put its entry back: a retired code stays retired, and is never given again"})
		}
		retired[code] = true
	}
	res.Problems = append(res.Problems, betweenSpecs(read, names, retired, synced.Specs)...)
	res.Problems = append(res.Problems, owed...)
	slices.SortStableFunc(res.Problems, func(a, b Problem) int { return strings.Compare(a.File, b.File) })
	return res
}

// betweenSpecs is a problem for each way the living specs read break the
// rules between specs and against synced: a code two hold, refused on the
// one the last synced commit does not hold with it, or a statement ID two
// hold; a retired code taken; a statement of another code that did not move
// there, or whose code is neither a spec's nor retired; a synced spec's name
// or code changed, its last-number lowered, or a number at or below it given
// to a new statement; and a synced spec removed with a statement standing
// nowhere else, or with its code not retired. present are the names of every
// living spec of the folder, one that could not be read among them, which
// its own problem refuses.
func betweenSpecs(read map[string]Spec, present []string, retired map[string]bool, synced []Held) []Problem {
	var found []Problem
	add := func(kind Kind, file string, line int, mend, text string, args ...any) {
		found = append(found, Problem{Kind: kind, File: file, Text: lineText(line, fmt.Sprintf(text, args...)), Mend: mend})
	}
	names := sortedKeys(read)
	byCode, standing, wasHeld, syncedCode := map[string]string{}, map[string]string{}, map[string]bool{}, map[string]string{}
	for _, h := range synced {
		syncedCode[h.Name] = h.Code
		for _, id := range h.IDs {
			wasHeld[id] = true
		}
	}
	// A code is the spec's that holds it at the last synced commit, whichever
	// name sorts first.
	byClaim := slices.Clone(names)
	slices.SortStableFunc(byClaim, func(a, b string) int {
		held := func(name string) bool { return read[name].Code != "" && syncedCode[name] == read[name].Code }
		switch {
		case held(a) == held(b):
			return 0
		case held(a):
			return -1
		}
		return 1
	})
	for _, name := range byClaim {
		spec := read[name]
		switch other, taken := byCode[spec.Code]; {
		case spec.Code == "":
		case taken:
			add(NameTaken, specFile(name), 0, "give each area a code of its own", "its code %q is the spec %q's too", spec.Code, other)
		default:
			byCode[spec.Code] = name
		}
		if retired[spec.Code] {
			add(NameTaken, specFile(name), 0, "give the spec a code of its own: a retired code is never given again", "its code %q is retired in %s", spec.Code, config.StudioRetiredFile)
		}
	}
	for _, name := range names {
		for _, st := range read[name].Statements {
			if at, twice := standing[st.ID]; twice && !strings.HasPrefix(at, specFile(name)+",") {
				add(Twice, specFile(name), st.Line, "an ID stands once across the studio: take out the copy a move left behind, or give one of them the number after its spec's last-number and raise last-number to it", "the statement %s stands at %s too", st.ID, at)
				continue
			}
			standing[st.ID] = fmt.Sprintf("%s, line %d", specFile(name), st.Line)
		}
	}
	for _, name := range names {
		spec := read[name]
		for _, st := range spec.Statements {
			switch {
			case st.Code == spec.Code || spec.Code == "":
			case !wasHeld[st.ID]:
				add(OtherCode, specFile(name), st.Line, fmt.Sprintf("number it of the spec's own code, %s, after its last-number, and raise last-number to it: a statement of another code stands here only where it moved here from that code's spec", spec.Code), "the statement %s is of another code, and the last synced commit holds no statement %s", st.ID, st.ID)
			case byCode[st.Code] == "" && !retired[st.Code]:
				add(OtherCode, specFile(name), st.Line, "retire the code it moved from in "+config.StudioRetiredFile+", or give it a number of the spec's own code after its last-number, and raise last-number to it", "the statement %s is of the code %s, which is no spec's and is not retired", st.ID, st.Code)
			}
		}
	}
	for _, h := range synced {
		spec, kept := read[h.Name]
		file := specFile(h.Name)
		switch {
		case !kept && slices.Contains(present, h.Name):
		case kept && h.Code != "" && spec.Code != "" && spec.Code != h.Code:
			add(Renamed, file, 0, fmt.Sprintf("%s: put back code: %s", specNameMend, h.Code), "its code is %q, and %q at the last synced commit", spec.Code, h.Code)
		case kept:
			if spec.LastNumber < h.LastNumber {
				add(NumberReused, file, 0, fmt.Sprintf("put last-number back to %d at least: a number once given is never given again", h.LastNumber), "its last-number %d is lower than %d at the last synced commit", spec.LastNumber, h.LastNumber)
			}
			for _, st := range spec.Statements {
				if st.Code == spec.Code && !wasHeld[st.ID] && st.Number <= h.LastNumber {
					add(NumberReused, file, st.Line, fmt.Sprintf("number it after %d, the last-number there, and raise last-number to it", h.LastNumber), "the statement %s is new since the last synced commit, and numbered no higher than the last-number %d there", st.ID, h.LastNumber)
				}
			}
		case byCode[h.Code] != "" && h.Code != "" && !retired[h.Code]:
			// Where the code is retired, the spec that holds it now is refused
			// for taking a retired code alone, and this one as removed.
			add(Renamed, file, 0, fmt.Sprintf("%s: name its file %s.md again", specNameMend, h.Name), "the last synced commit holds the spec %q of the code %s, and the folder holds that code as %q", h.Name, h.Code, byCode[h.Code])
		default:
			var lost []string
			for _, id := range h.IDs {
				if _, ok := standing[id]; !ok {
					lost = append(lost, id)
				}
			}
			if len(lost) > 0 {
				add(Removed, file, 0, "put the spec back: a spec is removed only once every statement it held stands in another, its code retired", "the last synced commit holds the spec %q, and the folder lacks it while its statements %s stand in no other spec", h.Name, strings.Join(lost, ", "))
			}
			if h.Code != "" && !retired[h.Code] {
				add(Removed, file, 0, fmt.Sprintf("list its code in %s, with the date and the specs it split into, or put the spec back", config.StudioRetiredFile), "the last synced commit holds the spec %q, and the folder lacks it while its code %s is not retired", h.Name, h.Code)
			}
		}
	}
	return found
}

// retiredDoc is the retired codes' list as TOML holds it.
type retiredDoc struct {
	Retired []struct {
		Code string   `toml:"code"`
		Date any      `toml:"date"`
		Into []string `toml:"into"`
	} `toml:"retired"`
}

// RetiredCodes are the codes of a retired codes' list, as raw holds it, read
// as the specs' check reads it, sorted: for a caller that hands the check the
// last synced commit's (SpecsAt).
func RetiredCodes(raw []byte) []string {
	codes, _, _ := retiredCodes(raw)
	return sortedKeys(codes)
}

// retiredCodes reads the retired codes' list into its codes, read false where
// it is not the list's TOML, and finds each problem of its form: a file that
// is not the list's TOML, a key it does not have, and each entry's code
// missing, in no code's form, or listed twice, its date missing or no date
// alone, and its into empty.
func retiredCodes(raw []byte) (codes map[string]bool, found []Problem, read bool) {
	var doc retiredDoc
	md, err := toml.Decode(string(raw), &doc)
	if err != nil {
		return map[string]bool{}, []Problem{{Kind: Shape, File: retiredFile, Text: fmt.Sprintf("it does not read as the retired codes' list: %v", err), Mend: retiredMend}}, false
	}
	found = unknownKeys(retiredFile, md, retiredMend)
	codes = map[string]bool{}
	for i, e := range doc.Retired {
		add := func(kind Kind, text string, args ...any) {
			found = append(found, Problem{Kind: kind, File: retiredFile, Text: fmt.Sprintf("entry %d: ", i+1) + fmt.Sprintf(text, args...), Mend: retiredMend})
		}
		switch {
		case e.Code == "":
			add(MissingField, "it has no code")
		case !isCode(e.Code):
			add(NotAnID, "its code %q is no spec's code, capital letters alone", e.Code)
		case codes[e.Code]:
			add(Twice, "a second entry for %q", e.Code)
		default:
			codes[e.Code] = true
		}
		switch {
		case e.Date == nil:
			add(MissingField, "the entry for %q has no date", e.Code)
		case !localDate(e.Date):
			add(UnknownValue, "the entry for %q is dated %v, which is no date alone", e.Code, e.Date)
		}
		if len(e.Into) == 0 {
			add(MissingField, "the entry for %q does not say the specs it split into", e.Code)
		}
	}
	return codes, found, true
}
