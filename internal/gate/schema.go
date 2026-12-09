package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The breaking-change check built into the gate, for JSON Schema files: where
// the Builder's contract_check is config.ContractJSONSchema, each changed
// `.json` file under a contract path is read at the base and at the verified
// commit from the daemon's checkout, compiled at each, and the tip's held to
// take every value the base's took. It runs in this process: no code of the
// branch runs, and nothing reaches the disk or the network but git's reads.

// Bounds of the check's reads: one schema file, and the schema files under
// the contract paths that cover a changed one, at one commit.
const (
	schemaMax      = 1 << 20
	schemaFilesMax = 500
)

// schemaScheme is the scheme of the URL a schema file is compiled under, its
// path in the repository: a $ref names another file by that path, relative
// to its own where it names no $id, or by the other file's $id.
const schemaScheme = "saasy-contract"

// schemaURL is the URL of the file at path p of the repository.
func schemaURL(p string) string { return (&url.URL{Scheme: schemaScheme, Path: "/" + p}).String() }

// urlKey is a URL as the sets hold it: parsed, written again, and with no
// fragment.
func urlKey(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return u
	}
	parsed.Fragment, parsed.RawFragment = "", ""
	return parsed.String()
}

// schemaSet is the JSON files of one commit under the contract paths that
// cover a changed one: all a $ref of theirs may resolve to, each file by the
// URL of its path and by its $id's.
type schemaSet struct {
	// byURL holds each file by every URL it is known by; a URL two files
	// claim holds nil, and a $ref to it is refused.
	byURL map[string]*schemaFile
	// byPath holds each file by its path.
	byPath map[string]*schemaFile
}

// schemaFile is one JSON file of a set, or err, why it is not JSON.
type schemaFile struct {
	path string
	doc  any
	err  error
}

// claim adds the URL u of f, or marks it named by two files.
func (s *schemaSet) claim(u string, f *schemaFile) {
	key := urlKey(u)
	if was, ok := s.byURL[key]; ok && was != f {
		s.byURL[key] = nil
		return
	}
	s.byURL[key] = f
}

// schemaOverBound is a set the check will not read: too many files, or one
// too large. At the base it is the Chief's to mend, at the branch's commit the
// work's; a read that failed is the machine's.
type schemaOverBound struct{ why string }

func (e *schemaOverBound) Error() string { return e.why }

// refRefused is a $ref to a URL that is no file of the set.
type refRefused struct{ url string }

func (e *refRefused) Error() string {
	shown := e.url
	if u, err := url.Parse(e.url); err == nil && u.Scheme == schemaScheme {
		shown = strings.TrimPrefix(u.Path, "/") + ", a path of the repository"
	}
	return fmt.Sprintf("a $ref leads to %s, which is no schema file under the same contract path at the same commit: a $ref resolves only to a schema file beside it, never to a file of the disk or a URL of the network", printable(shown))
}

// contractSchemas is the check: for each changed `.json` file under a
// contract path, a file of the base removed is a narrowing, a new one passes
// once it compiles, and a changed one is compiled at both commits and the
// tip's held to the base's (schemaDiff). It fails contract, the work's to
// mend, naming each file, place, and change; a base that cannot be compiled
// or read past a bound is the Chief's, a read that failed the machine's, and
// where it fails more than one way it is marked as the leak scan is. It runs
// beside the commands, whatever it finds.
func (r *run) contractSchemas(ctx context.Context) {
	if !r.spec.Contract.builtIn() {
		return
	}
	base, tip := r.spec.Collected.Branch.Base, r.spec.Collected.Tip
	under := config.Builder{ContractPaths: r.spec.Contract.Paths}
	d := &schemaDiff{said: map[string]bool{}}
	var chief, machine, work, body []string
	checked := 0
	said := map[string]bool{}
	once := func(list *[]string, problem string) {
		if !said[problem] {
			said[problem] = true
			*list = append(*list, problem)
		}
	}
	// read reads a set, saying a failure by whose it is to mend: over a
	// bound, owner's; else the machine's.
	read := func(commit string, roots []string, owner *[]string) *schemaSet {
		set, err := r.readSchemas(ctx, commit, roots)
		var over *schemaOverBound
		switch {
		case errors.As(err, &over):
			once(owner, over.why)
		case err != nil:
			once(&machine, fmt.Sprintf("the schema files at %s could not be read: %v", shortID(commit), err))
		}
		return set
	}
	for _, ch := range r.changes {
		if !strings.HasSuffix(ch.Path, ".json") || !under.UnderContractPath(ch.Path) {
			continue
		}
		checked++
		p := printable(ch.Path)
		if ch.Status == "D" {
			work = append(work, p+" is removed: a schema file the base holds stays, since its readers' records name it")
			continue
		}
		var roots []string
		for _, cp := range r.spec.Contract.Paths {
			if (config.Builder{ContractPaths: []string{cp}}).UnderContractPath(ch.Path) {
				roots = append(roots, cp)
			}
		}
		tipSet := read(tip, roots, &work)
		if tipSet == nil {
			continue
		}
		if tipSet.byPath[ch.Path] == nil {
			work = append(work, p+" is no regular file at the branch's commit, so no schema is read from it")
			continue
		}
		now, err := tipSet.compile(ch.Path)
		if err != nil {
			work = append(work, fmt.Sprintf("%s does not compile at the branch's commit: %v", p, err))
			continue
		}
		baseSet := read(base, roots, &chief)
		if baseSet == nil {
			continue
		}
		if baseSet.byPath[ch.Path] == nil {
			body = append(body, "added, which takes nothing away: "+p)
			continue
		}
		was, err := baseSet.compile(ch.Path)
		if err != nil {
			once(&chief, fmt.Sprintf("%s does not compile at the base commit %s: %v. The branch's schema is held to the base's, so a branch cannot mend it; the Chief does, on the base branch", p, shortID(base), err))
			continue
		}
		found := len(d.found)
		d.base, d.tip, d.seen = baseSet, tipSet, map[string]bool{}
		d.compare("", was, now)
		// The schemas a file keeps for others to refer to, under $defs or
		// definitions, are its outside too, whether or not its own root
		// refers to them.
		for _, defs := range []string{"$defs", "definitions"} {
			old, _ := baseSet.raw(was)[defs].(map[string]any)
			kept, _ := tipSet.raw(now)[defs].(map[string]any)
			for _, name := range sortedKeys(old) {
				if _, ok := kept[name]; !ok {
					d.say(baseSet.where(was.Location), "its %s entry %q is removed", defs, name)
					continue
				}
				wasDef, berr := baseSet.compile(ch.Path, defs, name)
				nowDef, terr := tipSet.compile(ch.Path, defs, name)
				switch {
				case terr != nil:
					once(&work, fmt.Sprintf("%s's %s entry %q does not compile at the branch's commit: %v", p, defs, printable(name), terr))
				case berr != nil:
					once(&chief, fmt.Sprintf("%s's %s entry %q does not compile at the base commit %s: %v. The Chief mends it on the base branch", p, defs, printable(name), shortID(base), berr))
				default:
					d.compare("", wasDef, nowDef)
				}
			}
		}
		if len(d.found) == found {
			body = append(body, "takes every value its base took: "+p)
		}
	}
	work = append(append([]string{}, d.found...), work...)
	for _, p := range append(append(append([]string{}, chief...), machine...), work...) {
		body = append(body, "problem: "+p)
	}
	res := Result{Check: CheckContract, Passed: true, Detail: fmt.Sprintf("each of the %d JSON Schema file(s) the branch changes under the contract paths takes every value its base took, or is new", checked)}
	if checked == 0 {
		res.Detail = fmt.Sprintf("the branch changes no JSON Schema file under the contract paths (%s)", strings.Join(clean(r.spec.Contract.Paths), ", "))
	}
	all := append(append(append([]string{}, chief...), machine...), work...)
	shown := all[:min(len(all), shownHits)]
	if more := len(all) - len(shown); more > 0 {
		shown = append(shown, fmt.Sprintf("and %d more, every one in the check's output file", more))
	}
	switch {
	case len(chief) > 0:
		res.Passed, res.Mend = false, MendChief
	case len(machine) > 0:
		res.Passed, res.Mend = false, MendMachine
	case len(work) > 0:
		res.Passed, res.Mend = false, MendWork
	}
	if !res.Passed {
		res.Detail = fmt.Sprintf("the branch's contract schemas, read without running anything of the branch, do not all take what their base took: %s. A published schema only widens in place, by a new optional property or a looser constraint; a narrowing is a new version of the file beside the old, with its migration. The commands still run, so this round sees every failure at once", strings.Join(shown, "; "))
	}
	r.add(res, strings.Join(body, "\n"))
}

// readSchemas reads the set of commit for the contract paths roots, once per
// run.
func (r *run) readSchemas(ctx context.Context, commit string, roots []string) (*schemaSet, error) {
	key := commit + "\x00" + strings.Join(roots, "\x00")
	if s, ok := r.schemas[key]; ok {
		return s.set, s.err
	}
	if r.schemas == nil {
		r.schemas = map[string]schemaRead{}
	}
	set, err := r.readSet(ctx, commit, roots)
	r.schemas[key] = schemaRead{set, err}
	return set, err
}

// schemaRead is one set as readSchemas read it, or why it could not.
type schemaRead struct {
	set *schemaSet
	err error
}

// filesAt lists a commit's regular files, once per run.
func (r *run) filesAt(ctx context.Context, commit string) ([]string, error) {
	if files, ok := r.files[commit]; ok {
		return files, nil
	}
	files, err := r.spec.Repo.FilesAt(ctx, commit)
	if err != nil {
		return nil, err
	}
	if r.files == nil {
		r.files = map[string][]string{}
	}
	r.files[commit] = files
	return files, nil
}

// readSet is readSchemas' read.
func (r *run) readSet(ctx context.Context, commit string, roots []string) (*schemaSet, error) {
	files, err := r.filesAt(ctx, commit)
	if err != nil {
		return nil, err
	}
	under := config.Builder{ContractPaths: roots}
	var paths []string
	for _, f := range files {
		if strings.HasSuffix(f, ".json") && under.UnderContractPath(f) {
			paths = append(paths, f)
		}
	}
	if len(paths) > schemaFilesMax {
		return nil, &schemaOverBound{fmt.Sprintf("the contract paths %s hold %d JSON files at %s, over the %d the check reads", strings.Join(clean(roots), ", "), len(paths), shortID(commit), schemaFilesMax)}
	}
	set := &schemaSet{byURL: map[string]*schemaFile{}, byPath: map[string]*schemaFile{}}
	for _, p := range paths {
		size, _, err := r.spec.Repo.SizeAt(ctx, commit, p)
		if err != nil {
			return nil, err
		}
		if size > schemaMax {
			return nil, &schemaOverBound{fmt.Sprintf("%s is %d bytes at %s, over the %d the check reads", printable(p), size, shortID(commit), schemaMax)}
		}
		raw, found, err := r.spec.Repo.FileAt(ctx, commit, p, schemaMax)
		if err == nil && !found {
			err = fmt.Errorf("git listed %s at %s and then found no file to read", printable(p), shortID(commit))
		}
		if err != nil {
			return nil, err
		}
		f := &schemaFile{path: p}
		f.doc, f.err = jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		set.byPath[p] = f
		set.claim(schemaURL(p), f)
		if obj, ok := f.doc.(map[string]any); ok {
			if id, ok := obj["$id"].(string); ok {
				if u, err := resolveURL(schemaURL(p), id); err == nil {
					set.claim(u, f)
				}
			}
		}
	}
	return set, nil
}

// resolveURL is ref read against base, as the compiler reads a $id.
func resolveURL(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(u).String(), nil
}

// Load is the compiler's one way to a schema: a file of the set, by a URL it
// is known by. Every other URL is refused, a file: and an http(s): one among
// them, so that no $ref reads the disk or the network.
func (s *schemaSet) Load(u string) (any, error) {
	f, ok := s.byURL[urlKey(u)]
	switch {
	case !ok:
		return nil, &refRefused{url: u}
	case f == nil:
		return nil, fmt.Errorf("two schema files name %s as their $id", printable(u))
	case f.err != nil:
		return nil, fmt.Errorf("%s is not JSON: %v", printable(f.path), f.err)
	}
	return f.doc, nil
}

// compile compiles the file at path p, or the schema at the JSON pointer
// tokens in it, its $refs resolved within the set, and refuses one that
// reaches a schema of no file of the set: the drafts' meta-schemas, which the
// compiler holds copies of, are no file of a contract.
func (s *schemaSet) compile(p string, tokens ...string) (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	c.UseLoader(s)
	loc := schemaURL(p)
	if len(tokens) > 0 {
		loc += "#"
		for _, tok := range tokens {
			loc += "/" + url.PathEscape(pointerToken(tok))
		}
	}
	sch, err := c.Compile(loc)
	var load *jsonschema.LoadURLError
	switch {
	case errors.As(err, &load) && load.Err != nil:
		return nil, load.Err
	case err != nil:
		return nil, errors.New(printable(strings.Join(strings.Fields(err.Error()), " ")))
	}
	if u := s.foreign(sch); u != "" {
		return nil, &refRefused{url: u}
	}
	return sch, nil
}

// foreign names the first URL a compiled schema reaches that is no file of
// the set, or "".
func (s *schemaSet) foreign(root *jsonschema.Schema) string {
	seen := map[*jsonschema.Schema]bool{}
	var walk func(*jsonschema.Schema) string
	walk = func(sch *jsonschema.Schema) string {
		if sch == nil || seen[sch] {
			return ""
		}
		seen[sch] = true
		if u, _, _ := strings.Cut(sch.Location, "#"); s.byURL[urlKey(u)] == nil {
			return u
		}
		for _, child := range children(sch) {
			if u := walk(child); u != "" {
				return u
			}
		}
		return ""
	}
	return walk(root)
}

// children are every schema a compiled schema holds.
func children(s *jsonschema.Schema) []*jsonschema.Schema {
	out := []*jsonschema.Schema{s.Ref, s.RecursiveRef, s.Not, s.If, s.Then, s.Else, s.PropertyNames, s.UnevaluatedProperties, s.Contains, s.Items2020, s.UnevaluatedItems, s.ContentSchema}
	if s.DynamicRef != nil {
		out = append(out, s.DynamicRef.Ref)
	}
	out = append(append(append(append(out, s.AllOf...), s.AnyOf...), s.OneOf...), s.PrefixItems...)
	for _, m := range []map[string]*jsonschema.Schema{s.Properties, s.DependentSchemas} {
		for _, k := range sortedKeys(m) {
			out = append(out, m[k])
		}
	}
	for _, v := range s.PatternProperties {
		out = append(out, v)
	}
	for _, v := range s.Dependencies {
		if sch, ok := v.(*jsonschema.Schema); ok {
			out = append(out, sch)
		}
	}
	for _, v := range []any{s.AdditionalProperties, s.Items, s.AdditionalItems} {
		switch v := v.(type) {
		case *jsonschema.Schema:
			out = append(out, v)
		case []*jsonschema.Schema:
			out = append(out, v...)
		}
	}
	return out
}

// where is a compiled schema's place, by its location: the file's path and
// the JSON pointer in it.
func (s *schemaSet) where(loc string) string {
	u, frag, _ := strings.Cut(loc, "#")
	name := u
	if f := s.byURL[urlKey(u)]; f != nil {
		name = f.path
	}
	if ptr, err := url.PathUnescape(frag); err == nil {
		frag = ptr
	}
	return name + "#" + frag
}

// raw is the JSON object a compiled schema was compiled from, nil for a
// boolean schema or one no file of the set holds.
func (s *schemaSet) raw(sch *jsonschema.Schema) map[string]any {
	if sch == nil {
		return nil
	}
	u, frag, _ := strings.Cut(sch.Location, "#")
	f := s.byURL[urlKey(u)]
	if f == nil {
		return nil
	}
	node := f.doc
	if frag != "" {
		for _, tok := range strings.Split(frag, "/")[1:] {
			if t, err := url.PathUnescape(tok); err == nil {
				tok = t
			}
			tok = strings.NewReplacer("~1", "/", "~0", "~").Replace(tok)
			switch n := node.(type) {
			case map[string]any:
				node = n[tok]
			case []any:
				i, err := strconv.Atoi(tok)
				if err != nil || i < 0 || i >= len(n) {
					return nil
				}
				node = n[i]
			default:
				return nil
			}
		}
	}
	obj, _ := node.(map[string]any)
	return obj
}

// schemaDiff holds the tip's schemas to the base's.
type schemaDiff struct {
	base, tip *schemaSet
	// seen are the pairs of places compared, so that a schema that refers to
	// itself is compared once.
	seen map[string]bool
	// found are the narrowings, each once, in the order found.
	found []string
	said  map[string]bool
}

// say records a narrowing at a place.
func (d *schemaDiff) say(at, format string, args ...any) {
	line := printable(at) + ": " + fmt.Sprintf(format, args...)
	if !d.said[line] {
		d.said[line] = true
		d.found = append(d.found, line)
	}
}

// takesAll is a schema that takes every value: none, true, or {}.
func takesAll(s *jsonschema.Schema) bool { return s == nil || s.Bool != nil && *s.Bool }

// takesNone is the schema false.
func takesNone(s *jsonschema.Schema) bool { return s != nil && s.Bool != nil && !*s.Bool }

// none is false, as a keyword's false is read.
var none = func() *jsonschema.Schema { f := false; return &jsonschema.Schema{Bool: &f} }()

// Keywords the check reads for what a schema takes (judged), and those that
// take nothing away (annotations). Every other keyword the tip writes
// otherwise than the base is a change the check cannot tell from a
// narrowing, and is said as one.
var (
	judged = map[string]bool{
		"$ref": true, "type": true, "enum": true, "const": true, "pattern": true,
		"minLength": true, "maxLength": true, "minItems": true, "maxItems": true, "minProperties": true, "maxProperties": true,
		"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true,
		"required": true, "properties": true, "additionalProperties": true, "unevaluatedProperties": true,
		"items": true, "prefixItems": true, "additionalItems": true, "allOf": true, "anyOf": true, "oneOf": true,
	}
	annotations = map[string]bool{
		"title": true, "description": true, "$comment": true, "default": true, "examples": true,
		"deprecated": true, "readOnly": true, "writeOnly": true, "$defs": true, "definitions": true,
	}
)

// compare holds the tip's schema t at a place to the base's b: every value b
// takes, t must take. A nil b is one that takes every value, as a keyword
// left out does, said at at; a real one is said at its own place.
func (d *schemaDiff) compare(at string, b, t *jsonschema.Schema) {
	if takesAll(t) || takesNone(b) {
		return
	}
	if b == nil || b.Bool != nil {
		b = &jsonschema.Schema{}
	} else {
		at = d.base.where(b.Location)
		key := b.Location + "\x00" + t.Location
		if d.seen[key] {
			return
		}
		d.seen[key] = true
	}
	if takesNone(t) {
		d.say(at, "it takes no value now, where the base took some")
		return
	}
	d.ref(at, b, t)
	// Before draft 2019-09 a $ref's siblings are not read.
	if t.Ref != nil && t.DraftVersion < 2019 {
		return
	}
	d.types(at, b, t)
	d.values(at, b, t)
	d.bounds(at, b, t)
	if t.Pattern != nil && (b.Pattern == nil || b.Pattern.String() != t.Pattern.String()) {
		was := "none"
		if b.Pattern != nil {
			was = strconv.Quote(b.Pattern.String())
		}
		d.say(at, "its pattern is %s, where the base's was %s: a pattern changed is read as narrowed", printable(strconv.Quote(t.Pattern.String())), printable(was))
	}
	d.object(at, b, t)
	d.array(at, b, t)
	d.applicators(at, b, t)
	d.others(at, b, t)
}

// ref holds a $ref: one added or pointed elsewhere is a narrowing the check
// cannot rule out, one pointed at the same place is compared there, and one
// taken away leaves the schema's own keywords, held below.
func (d *schemaDiff) ref(at string, b, t *jsonschema.Schema) {
	switch {
	case t.Ref == nil:
	case b.Ref == nil:
		d.say(at, "a $ref to %s is added", printable(d.tip.where(t.Ref.Location)))
	case d.base.where(b.Ref.Location) != d.tip.where(t.Ref.Location):
		d.say(at, "its $ref is pointed elsewhere, to %s, where it was to %s", printable(d.tip.where(t.Ref.Location)), printable(d.base.where(b.Ref.Location)))
	default:
		d.compare(d.base.where(b.Ref.Location), b.Ref, t.Ref)
	}
}

// types holds the tip's type to take every type the base's took, an integer
// among the numbers.
func (d *schemaDiff) types(at string, b, t *jsonschema.Schema) {
	if t.Types == nil {
		return
	}
	now := t.Types.ToStrings()
	if b.Types == nil {
		d.say(at, "its type is narrowed to %s, where the base took any", strings.Join(now, ", "))
		return
	}
	var lost []string
	for _, was := range b.Types.ToStrings() {
		if !slices.Contains(now, was) && !(was == "integer" && slices.Contains(now, "number")) {
			lost = append(lost, was)
		}
	}
	if len(lost) > 0 {
		d.say(at, "its type is narrowed from %s to %s", strings.Join(b.Types.ToStrings(), ", "), strings.Join(now, ", "))
	}
}

// values holds the tip's enum or const to take every value the base's took.
func (d *schemaDiff) values(at string, b, t *jsonschema.Schema) {
	now, held := valuesOf(t)
	if !held {
		return
	}
	was, washeld := valuesOf(b)
	if !washeld {
		d.say(at, "its values are narrowed to %s, where the base took any", shownValues(now))
		return
	}
	var lost []any
	for _, v := range was {
		if !slices.ContainsFunc(now, func(n any) bool { return sameJSON(v, n) }) {
			lost = append(lost, v)
		}
	}
	if len(lost) > 0 {
		d.say(at, "its enum is narrowed: %s no longer taken", shownValues(lost))
	}
}

// valuesOf are the values a schema's const or enum takes, held false where
// it names neither.
func valuesOf(s *jsonschema.Schema) ([]any, bool) {
	switch {
	case s.Const != nil:
		return []any{*s.Const}, true
	case s.Enum != nil:
		return s.Enum.Values, true
	}
	return nil, false
}

// bounds holds each length, count, and number bound: a lower one raised or
// new, an upper one lowered or new, is a narrowing.
func (d *schemaDiff) bounds(at string, b, t *jsonschema.Schema) {
	for _, l := range []struct {
		name   string
		b, t   *int
		lowest bool
	}{
		{"minLength", b.MinLength, t.MinLength, true}, {"minItems", b.MinItems, t.MinItems, true}, {"minProperties", b.MinProperties, t.MinProperties, true},
		{"maxLength", b.MaxLength, t.MaxLength, false}, {"maxItems", b.MaxItems, t.MaxItems, false}, {"maxProperties", b.MaxProperties, t.MaxProperties, false},
	} {
		switch {
		case l.t == nil:
		case l.b == nil && (!l.lowest || *l.t > 0):
			d.say(at, "its %s of %d is new", l.name, *l.t)
		case l.b != nil && (l.lowest && *l.t > *l.b || !l.lowest && *l.t < *l.b):
			d.say(at, "its %s is moved from %d to %d", l.name, *l.b, *l.t)
		}
	}
	for _, l := range []struct {
		name   string
		b, t   *big.Rat
		lowest bool
	}{
		{"minimum", b.Minimum, t.Minimum, true}, {"exclusiveMinimum", b.ExclusiveMinimum, t.ExclusiveMinimum, true},
		{"maximum", b.Maximum, t.Maximum, false}, {"exclusiveMaximum", b.ExclusiveMaximum, t.ExclusiveMaximum, false},
	} {
		switch {
		case l.t == nil:
		case l.b == nil:
			d.say(at, "its %s of %s is new", l.name, l.t.RatString())
		case l.lowest && l.t.Cmp(l.b) > 0 || !l.lowest && l.t.Cmp(l.b) < 0:
			d.say(at, "its %s is moved from %s to %s", l.name, l.b.RatString(), l.t.RatString())
		}
	}
}

// object holds an object's properties: none of the base's removed, none made
// required, no new required one, each compared, and its other properties
// not closed. A new property that is not required takes nothing away.
func (d *schemaDiff) object(at string, b, t *jsonschema.Schema) {
	for _, name := range t.Required {
		switch _, known := b.Properties[name]; {
		case slices.Contains(b.Required, name):
		case known:
			d.say(at, "the property %q is made required", name)
		default:
			d.say(at, "%q is a new required property", name)
		}
	}
	for _, name := range sortedKeys(b.Properties) {
		now, ok := t.Properties[name]
		if !ok {
			d.say(at, "the property %q is removed", name)
			continue
		}
		d.compare(at+"/properties/"+pointerToken(name), b.Properties[name], now)
	}
	d.closed(at, "additionalProperties", extra(b.AdditionalProperties), extra(t.AdditionalProperties))
	d.closed(at, "unevaluatedProperties", b.UnevaluatedProperties, t.UnevaluatedProperties)
}

// closed holds a keyword that takes what the others leave: false where the
// base took some closes it, and a schema is compared.
func (d *schemaDiff) closed(at, name string, b, t *jsonschema.Schema) {
	switch {
	case takesNone(b):
	case takesNone(t):
		d.say(at, "its %s is closed: what it took is refused now", name)
	default:
		d.compare(at+"/"+name, b, t)
	}
}

// extra is additionalProperties or additionalItems as a schema: nil for none
// or true, none for false.
func extra(v any) *jsonschema.Schema {
	switch v := v.(type) {
	case bool:
		if !v {
			return none
		}
	case *jsonschema.Schema:
		return v
	}
	return nil
}

// array holds an array's items, each position to the schema that held it at
// the base: a prefix item's, or the rest's.
func (d *schemaDiff) array(at string, b, t *jsonschema.Schema) {
	bp, brest := items(b)
	tp, trest := items(t)
	for i := 0; i < max(len(bp), len(tp)); i++ {
		was, now := brest, trest
		if i < len(bp) {
			was = bp[i]
		}
		if i < len(tp) {
			now = tp[i]
		}
		d.closed(at, "prefixItems/"+strconv.Itoa(i), was, now)
	}
	d.closed(at, "items", brest, trest)
}

// items are an array's prefix items and the schema of the rest, in either
// draft's keywords.
func items(s *jsonschema.Schema) (prefix []*jsonschema.Schema, rest *jsonschema.Schema) {
	switch it := s.Items.(type) {
	case *jsonschema.Schema:
		return nil, it
	case []*jsonschema.Schema:
		return it, extra(s.AdditionalItems)
	}
	return s.PrefixItems, s.Items2020
}

// applicators holds allOf, anyOf, and oneOf, each schema compared with the
// one at its index: an allOf grown, an anyOf shrunk or new, and a oneOf of
// another length are read as narrowed.
func (d *schemaDiff) applicators(at string, b, t *jsonschema.Schema) {
	for _, k := range []struct {
		name string
		b, t []*jsonschema.Schema
	}{{"allOf", b.AllOf, t.AllOf}, {"anyOf", b.AnyOf, t.AnyOf}, {"oneOf", b.OneOf, t.OneOf}} {
		for i := 0; i < min(len(k.b), len(k.t)); i++ {
			d.compare(at+"/"+k.name+"/"+strconv.Itoa(i), k.b[i], k.t[i])
		}
		wider := k.name == "allOf" && len(k.t) < len(k.b) || k.name == "anyOf" && len(k.b) > 0 && len(k.t) > len(k.b)
		if len(k.t) != len(k.b) && !wider {
			d.say(at, "its %s holds %d schemas, where the base's held %d", k.name, len(k.t), len(k.b))
		}
	}
}

// others holds every keyword the check does not read for what it takes and
// that is no annotation: written otherwise than the base wrote it, it is
// said.
func (d *schemaDiff) others(at string, b, t *jsonschema.Schema) {
	was, now := d.base.raw(b), d.tip.raw(t)
	keys := map[string]bool{}
	for k := range was {
		keys[k] = true
	}
	for k := range now {
		keys[k] = true
	}
	for _, k := range sortedKeys(keys) {
		if judged[k] || annotations[k] || sameJSON(was[k], now[k]) {
			continue
		}
		how := "changed"
		if _, held := was[k]; !held {
			how = "added"
		} else if _, held := now[k]; !held {
			how = "taken away"
		}
		d.say(at, "its %s is %s, which the check does not tell from a narrowing", printable(k), how)
	}
}

// sameJSON reports whether two decoded JSON values are equal, numbers by
// their value.
func sameJSON(a, b any) bool {
	switch a := a.(type) {
	case json.Number:
		n, ok := b.(json.Number)
		if !ok {
			return false
		}
		x, xok := new(big.Rat).SetString(string(a))
		y, yok := new(big.Rat).SetString(string(n))
		return xok && yok && x.Cmp(y) == 0 || a == n
	case map[string]any:
		m, ok := b.(map[string]any)
		if !ok || len(a) != len(m) {
			return false
		}
		for k, v := range a {
			w, ok := m[k]
			if !ok || !sameJSON(v, w) {
				return false
			}
		}
		return true
	case []any:
		l, ok := b.([]any)
		if !ok || len(a) != len(l) {
			return false
		}
		for i := range a {
			if !sameJSON(a[i], l[i]) {
				return false
			}
		}
		return true
	case string, bool, nil:
		return a == b
	}
	return false
}

// shownValues writes values as JSON for a message, made printable.
func shownValues(values []any) string {
	shown := make([]string, 0, len(values))
	for _, v := range values {
		raw, err := json.Marshal(v)
		if err != nil {
			raw = []byte(fmt.Sprint(v))
		}
		shown = append(shown, string(raw))
	}
	return printable(strings.Join(shown, ", "))
}

// pointerToken is a JSON pointer's token for a name.
func pointerToken(name string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(name)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
