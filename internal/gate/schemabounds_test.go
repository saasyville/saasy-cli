package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// schemaCheckIn is schemaCheck over the repository wrap makes of the fake
// one, the changes still the fake's.
func schemaCheckIn(t *testing.T, base, tip map[string]string, wrap func(*fakeRepo) Repo) Result {
	t.Helper()
	fake := &fakeRepo{base: base, tip: tip}
	r := &run{
		spec: Spec{
			Repo:      wrap(fake),
			Collected: vcs.Collected{Branch: vcs.Branch{Base: baseID}, Tip: tipID},
			Contract:  Contract{Paths: []string{"schema/"}, Check: config.ContractJSONSchema},
		},
		rep: &Report{}, out: t.TempDir(),
	}
	changes, err := fake.Changes(t.Context(), r.spec.Collected)
	if err != nil {
		t.Fatal(err)
	}
	r.changes = changes
	r.contractSchemas(t.Context())
	if len(r.rep.Results) != 1 || r.rep.Results[0].Check != CheckContract {
		t.Fatalf("the check made %+v", r.rep.Results)
	}
	return r.rep.Results[0]
}

// unlistedAt is a repository whose files cannot be listed at one commit.
type unlistedAt struct {
	*fakeRepo
	commit string
}

func (u unlistedAt) FilesAt(ctx context.Context, commit string) ([]string, error) {
	if commit == u.commit {
		return nil, errors.New("git ls-tree died")
	}
	return u.fakeRepo.FilesAt(ctx, commit)
}

// Each narrowing the check reads, beyond TestTheJSONSchemaCheckFailsEachNarrowing's,
// fails contract as the work's, naming its file, its place, and the change.
func TestTheJSONSchemaCheckSaysEachNarrowingAtItsPlace(t *testing.T) {
	for name, c := range map[string]struct {
		file      string
		base, tip func(doc map[string]any)
		want      string
	}{
		"an entry removed from the root's $defs": {common, nil, func(d map[string]any) { delete(object(d, "$defs"), "word") }, common + `#: its $defs entry "word" is removed`},
		"a const that drops a value the enum took": {record, nil, func(d map[string]any) {
			status := object(d, "properties", "status")
			delete(status, "enum")
			status["const"] = "open"
		}, record + `#/properties/status: its enum is narrowed: "done" no longer taken`},
		"a const where the base took any value": {record, nil, func(d map[string]any) { object(d, "properties", "note")["const"] = "fixed" }, record + `#/properties/note: its values are narrowed to "fixed", where the base took any`},
		"an anyOf shrunk": {plain, func(d map[string]any) {
			d["anyOf"] = []any{map[string]any{"required": []any{"name"}}, map[string]any{"required": []any{"parts"}}}
		}, func(d map[string]any) {
			d["anyOf"] = []any{map[string]any{"required": []any{"name"}}}
		}, plain + "#: its anyOf holds 1 schemas, where the base's held 2"},
		"a lower number bound raised":  {record, nil, func(d map[string]any) { object(d, "properties", "count")["minimum"] = 1 }, record + "#/properties/count: its minimum is moved from 0 to 1"},
		"items closed":                 {record, nil, func(d map[string]any) { object(d, "properties", "tags")["items"] = false }, record + "#/properties/tags: its items is closed"},
		"unevaluatedProperties closed": {record, nil, func(d map[string]any) { object(d, "properties", "limits")["unevaluatedProperties"] = false }, record + "#/properties/limits: its unevaluatedProperties is closed"},
		"a keyword neither judged nor an annotation changed": {record, func(d map[string]any) { object(d, "properties", "note")["format"] = "email" }, func(d map[string]any) {
			object(d, "properties", "note")["format"] = "uri"
		}, record + "#/properties/note: its format is changed, which the check does not tell from a narrowing"},
	} {
		t.Run(name, func(t *testing.T) {
			base, tip := schemaFiles(t), schemaFiles(t)
			if c.base != nil {
				edited(t, base, c.file, c.base)
				edited(t, tip, c.file, c.base)
			}
			edited(t, tip, c.file, c.tip)
			res := schemaCheck(t, base, tip)
			if res.Passed || res.Mend != MendWork || !strings.Contains(res.Detail, c.want) {
				t.Errorf("want the work's failure naming %q: passed %v, mend %q\n%s", c.want, res.Passed, res.Mend, res.Detail)
			}
		})
	}
}

// A failed check's sentence names its first 20 narrowings, and says how many
// more there are; its output file names every one.
func TestTheJSONSchemaChecksSentenceNamesTwentyNarrowings(t *testing.T) {
	const many = "schema/many.schema.json"
	schema := func(count int, bound string) string {
		var props []string
		for n := 1; n <= count; n++ {
			props = append(props, fmt.Sprintf(`"p%02d": {"type": "string"%s}`, n, bound))
		}
		return `{"type": "object", "properties": {` + strings.Join(props, ", ") + "}}\n"
	}
	for _, count := range []int{20, 21} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			base, tip := schemaFiles(t), schemaFiles(t)
			base[many], tip[many] = schema(count, ""), schema(count, `, "maxLength": 5`)
			res := schemaCheck(t, base, tip)
			if res.Passed || res.Mend != MendWork {
				t.Fatalf("want the work's failure: %+v", res)
			}
			out, err := os.ReadFile(res.OutputPath)
			if err != nil {
				t.Fatal(err)
			}
			for n := 1; n <= count; n++ {
				narrowed := fmt.Sprintf("%s#/properties/p%02d: its maxLength of 5 is new", many, n)
				if named := strings.Contains(res.Detail, narrowed); named != (n <= 20) {
					t.Errorf("the sentence names %q: %v\n%s", narrowed, named, res.Detail)
				}
				if !strings.Contains(string(out), "problem: "+narrowed+"\n") {
					t.Errorf("the output file does not name %q:\n%s", narrowed, out)
				}
			}
			more := strings.Contains(res.Detail, "more, every one in the check's output file")
			if count == 20 && more {
				t.Errorf("20 narrowings are named with no more to say:\n%s", res.Detail)
			}
			if count == 21 && !strings.Contains(res.Detail, "; and 1 more, every one in the check's output file. ") {
				t.Errorf("the 21st narrowing is said as one more:\n%s", res.Detail)
			}
		})
	}
}

// sizedSchema is a schema that takes any object, n bytes long.
func sizedSchema(n int) string {
	const open, end = `{"type": "object", "description": "`, "\"}\n"
	return open + strings.Repeat("x", n-len(open)-len(end)) + end
}

// manySchemas are n schema files under schema/, beside schemaFiles' four.
func manySchemas(files map[string]string, n int) map[string]string {
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("schema/extra/%03d.json", i)] = `{"type": "string"}`
	}
	return files
}

// The check reads a schema file up to 1 MiB and a set of up to 500 JSON files
// at each commit: past either, a base's set is the Chief's to mend and a
// tip's the work's, the Chief's marked over the work's.
func TestTheJSONSchemaCheckReadsWithinItsBounds(t *testing.T) {
	t.Run("a schema file", func(t *testing.T) {
		const file = "schema/big.schema.json"
		for name, c := range map[string]struct {
			base, tip int
			mend      string
		}{
			"a base file one byte over": {1048577, 100, MendChief},
			"a tip file one byte over":  {100, 1048577, MendWork},
			"a tip file at its bound":   {100, 1048576, ""},
		} {
			t.Run(name, func(t *testing.T) {
				base, tip := schemaFiles(t), schemaFiles(t)
				base[file], tip[file] = sizedSchema(c.base), sizedSchema(c.tip)
				res := schemaCheck(t, base, tip)
				if res.Passed != (c.mend == "") || res.Mend != c.mend {
					t.Errorf("a base file of %d bytes and a tip's of %d: passed %v, mend %q, want %q\n%s", len(base[file]), len(tip[file]), res.Passed, res.Mend, c.mend, res.Detail)
				}
				if c.mend != "" && !strings.Contains(res.Detail, "is 1048577 bytes") {
					t.Errorf("the sentence names the file's size:\n%s", res.Detail)
				}
			})
		}
	})
	t.Run("a set of files", func(t *testing.T) {
		for name, c := range map[string]struct {
			base, tip map[string]string
			mend      string
			find      []string
		}{
			// schemaFiles' four and the extra files, the tip adding one.
			"a tip set of 501": {manySchemas(schemaFiles(t), 496), manySchemas(schemaFiles(t), 497), MendWork, []string{"hold 501 JSON files at " + tipID[:10]}},
			"a tip set of 500": {manySchemas(schemaFiles(t), 495), manySchemas(schemaFiles(t), 496), "", nil},
			"a base set of 501 and a tip of 500, one removed": {manySchemas(schemaFiles(t), 497), func() map[string]string {
				tip := manySchemas(schemaFiles(t), 497)
				delete(tip, plain)
				edited(t, tip, record, func(d map[string]any) { d["title"] = "a record, said again" })
				return tip
			}(), MendChief, []string{"hold 501 JSON files at " + baseID[:10], plain + " is removed"}},
		} {
			t.Run(name, func(t *testing.T) {
				res := schemaCheck(t, c.base, c.tip)
				if res.Passed != (c.mend == "") || res.Mend != c.mend {
					t.Fatalf("passed %v, mend %q, want %q\n%s", res.Passed, res.Mend, c.mend, res.Detail)
				}
				for _, want := range c.find {
					if !strings.Contains(res.Detail, want) {
						t.Errorf("the sentence does not say %q:\n%s", want, res.Detail)
					}
				}
			})
		}
	})
}

// A set that cannot be read is the machine's, and a base that cannot be used
// is marked over the work's failures beside it: a base that does not compile
// the Chief's, a base set that cannot be listed the machine's.
func TestTheJSONSchemaCheckSaysWhoMendsWhatItCouldNotRead(t *testing.T) {
	unlisted := func(commit string) func(*fakeRepo) Repo {
		return func(f *fakeRepo) Repo { return unlistedAt{f, commit} }
	}
	narrowPlain := func(tip map[string]string) {
		edited(t, tip, plain, func(d map[string]any) { d["required"] = []any{"name"} })
	}
	for name, c := range map[string]struct {
		base, tip func() map[string]string
		wrap      func(*fakeRepo) Repo
		mend      string
		find      []string
	}{
		"a tip set that cannot be listed": {func() map[string]string { return schemaFiles(t) }, func() map[string]string {
			tip := schemaFiles(t)
			narrowPlain(tip)
			return tip
		}, unlisted(tipID), MendMachine, []string{"the schema files at " + tipID[:10] + " could not be read"}},
		"a base that does not compile beside a narrowing": {func() map[string]string {
			base := schemaFiles(t)
			base["schema/broken.schema.json"] = `{"type": 7}`
			return base
		}, func() map[string]string {
			tip := schemaFiles(t)
			tip["schema/broken.schema.json"] = `{"type": "string"}`
			narrowPlain(tip)
			return tip
		}, nil, MendChief, []string{"schema/broken.schema.json does not compile at the base commit", plain + `#: the property "name" is made required`}},
		"a base set that cannot be listed beside a removed file": {func() map[string]string { return schemaFiles(t) }, func() map[string]string {
			tip := schemaFiles(t)
			delete(tip, plain)
			edited(t, tip, record, func(d map[string]any) { d["title"] = "a record, said again" })
			return tip
		}, unlisted(baseID), MendMachine, []string{"the schema files at " + baseID[:10] + " could not be read", plain + " is removed"}},
	} {
		t.Run(name, func(t *testing.T) {
			wrap := c.wrap
			if wrap == nil {
				wrap = func(f *fakeRepo) Repo { return f }
			}
			res := schemaCheckIn(t, c.base(), c.tip(), wrap)
			if res.Passed || res.Mend != c.mend {
				t.Fatalf("passed %v, mend %q, want %q\n%s", res.Passed, res.Mend, c.mend, res.Detail)
			}
			for _, want := range c.find {
				if !strings.Contains(res.Detail, want) {
					t.Errorf("the sentence does not say %q:\n%s", want, res.Detail)
				}
			}
		})
	}
}
