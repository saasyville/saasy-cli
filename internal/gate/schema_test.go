package gate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// schemaFiles are the contract's schema files of testdata/schemas, each at
// its path under the contract path schema/: a record whose kind is a $ref to
// common's by $id, and plain, whose parts are a $ref to parts' by path.
func schemaFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, name := range []string{"record", "common", "plain", "parts"} {
		raw, err := os.ReadFile(filepath.Join("testdata", "schemas", name+".schema.json"))
		if err != nil {
			t.Fatal(err)
		}
		files["schema/"+name+".schema.json"] = string(raw)
	}
	return files
}

// edited is files with the schema at path decoded, changed, and written
// again.
func edited(t *testing.T, files map[string]string, path string, change func(doc map[string]any)) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(files[path]), &doc); err != nil {
		t.Fatal(err)
	}
	change(doc)
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	files[path] = string(raw) + "\n"
}

// object is the object at a path of keys in a decoded schema.
func object(doc map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		doc = doc[k].(map[string]any)
	}
	return doc
}

// schemaCheck runs the JSON Schema check alone over a base and a tip, the
// contract path schema/, as a gate run makes it after its static step.
func schemaCheck(t *testing.T, base, tip map[string]string) Result {
	t.Helper()
	repo := &fakeRepo{base: base, tip: tip}
	r := &run{
		spec: Spec{
			Repo:      repo,
			Collected: vcs.Collected{Branch: vcs.Branch{Base: baseID}, Tip: tipID},
			Contract:  Contract{Paths: []string{"schema/"}, Check: config.ContractJSONSchema},
		},
		rep: &Report{}, out: t.TempDir(),
	}
	changes, err := repo.Changes(t.Context(), r.spec.Collected)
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

const (
	record = "schema/record.schema.json"
	common = "schema/common.schema.json"
	plain  = "schema/plain.schema.json"
)

// Each kind of narrowing fails contract, the work's to mend, naming the file,
// the place, and the change: a file of the base removed, a property removed,
// made required, or a new required one, a type, an enum, a length, or a
// pattern narrowed, additionalProperties closed, and a $ref pointed
// elsewhere, in a file the $ref reaches by $id or by path too.
func TestTheJSONSchemaCheckFailsEachNarrowing(t *testing.T) {
	for name, c := range map[string]struct {
		file   string
		change func(doc map[string]any)
		want   string
	}{
		"a property removed":       {record, func(d map[string]any) { delete(object(d, "properties"), "note") }, record + `#: the property "note" is removed`},
		"a property made required": {record, func(d map[string]any) { d["required"] = append(d["required"].([]any), "note") }, record + `#: the property "note" is made required`},
		"a new required property": {record, func(d map[string]any) {
			object(d, "properties")["owner"] = map[string]any{"type": "string"}
			d["required"] = append(d["required"].([]any), "owner")
		}, record + `#: "owner" is a new required property`},
		"a type narrowed":             {record, func(d map[string]any) { object(d, "properties", "count")["type"] = "integer" }, record + "#/properties/count: its type is narrowed from null, integer to integer"},
		"a type set where none was":   {record, func(d map[string]any) { object(d, "properties", "status")["type"] = "string" }, record + "#/properties/status: its type is narrowed to string, where the base took any"},
		"an enum narrowed":            {record, func(d map[string]any) { object(d, "properties", "status")["enum"] = []any{"open"} }, record + `#/properties/status: its enum is narrowed: "done" no longer taken`},
		"a maximum length lowered":    {record, func(d map[string]any) { object(d, "properties", "title")["maxLength"] = 50 }, record + "#/properties/title: its maxLength is moved from 72 to 50"},
		"a minimum length raised":     {record, func(d map[string]any) { object(d, "properties", "title")["minLength"] = 3 }, record + "#/properties/title: its minLength is moved from 1 to 3"},
		"a number bound new":          {record, func(d map[string]any) { object(d, "properties", "count")["maximum"] = 10 }, record + "#/properties/count: its maximum of 10 is new"},
		"a pattern changed":           {record, func(d map[string]any) { object(d, "properties", "id")["pattern"] = "^ex-[0-9a-f]{8}$" }, record + `#/properties/id: its pattern is "^ex-[0-9a-f]{8}$", where the base's was "^ex-[0-9a-f]{7}$"`},
		"a pattern new":               {record, func(d map[string]any) { object(d, "properties", "note")["pattern"] = "^[a-z]+$" }, record + `#/properties/note: its pattern is "^[a-z]+$", where the base's was none`},
		"additionalProperties closed": {record, func(d map[string]any) { object(d, "properties", "limits")["additionalProperties"] = false }, record + "#/properties/limits: its additionalProperties is closed"},
		"an item narrowed":            {record, func(d map[string]any) { object(d, "properties", "tags", "items")["maxLength"] = 10 }, record + "#/properties/tags/items: its maxLength of 10 is new"},
		"a $ref pointed elsewhere":    {record, func(d map[string]any) { object(d, "properties", "kind")["$ref"] = "common.schema.json#/$defs/word" }, record + "#/properties/kind: its $ref is pointed elsewhere, to " + common + "#/$defs/word, where it was to " + common + "#/$defs/kind"},
		"a $ref added": {record, func(d map[string]any) {
			object(d, "properties")["note"] = map[string]any{"$ref": "common.schema.json#/$defs/word"}
		}, record + "#/properties/note: a $ref to " + common + "#/$defs/word is added"},
		"a narrowing a $ref by $id reaches":  {common, func(d map[string]any) { object(d, "$defs", "kind")["enum"] = []any{"task"} }, common + `#/$defs/kind: its enum is narrowed: "note" no longer taken`},
		"a narrowing a $ref by path reaches": {"schema/parts.schema.json", func(d map[string]any) { object(d, "items")["maxLength"] = 5 }, "schema/parts.schema.json#/items: its maxLength is moved from 20 to 5"},
		"a keyword the check does not read":  {record, func(d map[string]any) { object(d, "properties", "note")["format"] = "email" }, record + "#/properties/note: its format is added, which the check does not tell from a narrowing"},
		"an allOf grown":                     {plain, func(d map[string]any) { d["allOf"] = []any{map[string]any{"required": []any{"name"}}} }, plain + "#: its allOf holds 1 schemas, where the base's held 0"},
		"a schema that takes nothing":        {record, func(d map[string]any) { object(d, "properties")["note"] = false }, record + "#/properties/note: it takes no value now"},
	} {
		t.Run(name, func(t *testing.T) {
			base := schemaFiles(t)
			tip := schemaFiles(t)
			edited(t, tip, c.file, c.change)
			res := schemaCheck(t, base, tip)
			if res.Passed || res.Mend != MendWork || !strings.Contains(res.Detail, c.want) || !strings.Contains(res.Detail, "The commands still run") {
				t.Errorf("want the work's failure naming %q: passed %v, mend %q\n%s", c.want, res.Passed, res.Mend, res.Detail)
			}
			if out, err := os.ReadFile(res.OutputPath); err != nil || !strings.Contains(string(out), "problem: "+c.want) {
				t.Errorf("the output file names the narrowing: %v\n%s", err, out)
			}
		})
	}
	t.Run("a file of the base removed", func(t *testing.T) {
		tip := schemaFiles(t)
		delete(tip, plain)
		res := schemaCheck(t, schemaFiles(t), tip)
		if res.Passed || res.Mend != MendWork || !strings.Contains(res.Detail, plain+" is removed") {
			t.Errorf("a removed schema file: %+v", res)
		}
	})
}

// A $ref resolves only to a schema file under the same contract path at the
// same commit: one to a file: URL, to an http(s): URL no file names as its
// $id, to a file of the repository outside the contract path, or to a draft's
// meta-schema is refused, the work's to mend at the branch's commit and the
// Chief's at the base, where no branch can mend it.
func TestTheJSONSchemaCheckRefusesARefOutsideTheContractsFiles(t *testing.T) {
	for name, ref := range map[string]string{
		"a file: URL":                       "file:///etc/passwd",
		"an https: URL":                     "https://example.invalid/schema/elsewhere.schema.json",
		"an http: URL":                      "http://example.invalid/x.json",
		"a file outside the contract path":  "saasy-contract:///outside/x.json",
		"a path outside, by a relative one": "../../outside/x.json",
		"a draft's meta-schema":             "https://json-schema.org/draft/2020-12/schema",
	} {
		t.Run(name, func(t *testing.T) {
			base := schemaFiles(t)
			base["outside/x.json"] = `{"type": "string"}`
			tip := schemaFiles(t)
			tip["outside/x.json"] = base["outside/x.json"]
			edited(t, tip, record, func(d map[string]any) {
				object(d, "properties")["extra"] = map[string]any{"$ref": ref}
			})
			res := schemaCheck(t, base, tip)
			if res.Passed || res.Mend != MendWork || !strings.Contains(res.Detail, record+" does not compile at the branch's commit: a $ref leads to") || !strings.Contains(res.Detail, "which is no schema file under the same contract path") {
				t.Errorf("a $ref to %s: passed %v, mend %q\n%s", ref, res.Passed, res.Mend, res.Detail)
			}
			// The same $ref at the base: the Chief's, as is a base that does
			// not compile.
			res = schemaCheck(t, tip, schemaFiles(t))
			if res.Passed || res.Mend != MendChief || !strings.Contains(res.Detail, "does not compile at the base commit") {
				t.Errorf("a $ref to %s at the base: passed %v, mend %q\n%s", ref, res.Passed, res.Mend, res.Detail)
			}
		})
	}
	// The repository's other file, reached by its path from a schema that
	// names no $id, is named as its path, never by the scheme saasy compiles
	// under.
	tip := schemaFiles(t)
	tip["outside/x.json"] = `{"type": "string"}`
	edited(t, tip, plain, func(d map[string]any) { object(d, "properties")["extra"] = map[string]any{"$ref": "../outside/x.json"} })
	if res := schemaCheck(t, schemaFiles(t), tip); !strings.Contains(res.Detail, "a $ref leads to outside/x.json, a path of the repository") {
		t.Errorf("a path outside the contract named: %s", res.Detail)
	}
}

// A new schema file passes once it compiles, and so do a new optional
// property, a widening, and a change of words alone; a branch that changes
// no JSON file under the contract paths passes, saying so. A new file that
// does not compile is the work's.
func TestTheJSONSchemaCheckPassesWhatTakesEveryValueItsBaseTook(t *testing.T) {
	for name, c := range map[string]struct {
		file   string
		change func(doc map[string]any)
	}{
		"a new optional property": {record, func(d map[string]any) {
			object(d, "properties")["owner"] = map[string]any{"type": "string", "minLength": 1}
		}},
		"a widening": {record, func(d map[string]any) {
			object(d, "properties", "status")["enum"] = []any{"open", "done", "closed"}
			object(d, "properties", "title")["maxLength"] = 100
			object(d, "properties", "count")["type"] = []any{"number", "null"}
			delete(object(d, "properties", "id"), "pattern")
			d["required"] = []any{"id", "title"}
		}},
		"words alone": {record, func(d map[string]any) {
			d["title"] = "a record, as it is now"
			object(d, "properties", "note")["description"] = "other words"
		}},
		"a new $def beside a $ref": {common, func(d map[string]any) { object(d, "$defs")["size"] = map[string]any{"type": "integer"} }},
	} {
		t.Run(name, func(t *testing.T) {
			tip := schemaFiles(t)
			edited(t, tip, c.file, c.change)
			if res := schemaCheck(t, schemaFiles(t), tip); !res.Passed || !strings.Contains(res.Detail, "each of the 1 JSON Schema file(s) the branch changes") {
				t.Errorf("want a pass: %+v", res)
			}
		})
	}
	tip := schemaFiles(t)
	tip["schema/new.schema.json"] = `{"$ref": "record.schema.json", "required": ["note"]}`
	res := schemaCheck(t, schemaFiles(t), tip)
	if out, _ := os.ReadFile(res.OutputPath); !res.Passed || !strings.Contains(string(out), "added, which takes nothing away: schema/new.schema.json") {
		t.Errorf("a new file: %+v\n%s", res, out)
	}
	tip["schema/new.schema.json"] = `{"type": 7}`
	if res := schemaCheck(t, schemaFiles(t), tip); res.Passed || res.Mend != MendWork || !strings.Contains(res.Detail, "schema/new.schema.json does not compile at the branch's commit") {
		t.Errorf("a new file that does not compile: %+v", res)
	}
	tip = schemaFiles(t)
	tip["schema/README.md"] = "words\n"
	tip["greeting.txt"] = "hello\n"
	if res := schemaCheck(t, schemaFiles(t), tip); !res.Passed || res.Detail != "the branch changes no JSON Schema file under the contract paths (schema/)" {
		t.Errorf("no JSON file changed: %+v", res)
	}
}

// The records' own schemas, this repository's internal/ticket/schema/, take
// the check: every file compiles with its $refs by $id resolved beside it and
// holds as its base, and a ticket's contract_allowance, added at version 6 in
// place, is a new optional property, which takes nothing away.
func TestTheRecordsSchemasTakeTheCheck(t *testing.T) {
	dir := filepath.Join("..", "ticket", "schema")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	base, tip := map[string]string{}, map[string]string{}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		// Each file written again, so that each is a changed one.
		base["schema/"+e.Name()], tip["schema/"+e.Name()] = string(raw), string(raw)+"\n"
	}
	edited(t, base, "schema/ticket.v6.schema.json", func(d map[string]any) {
		delete(object(d, "properties"), "contract_allowance")
	})
	res := schemaCheck(t, base, tip)
	if !res.Passed || !strings.Contains(res.Detail, "each of the "+strconv.Itoa(len(entries))+" JSON Schema file(s)") {
		t.Errorf("the records' schemas: %+v", res)
	}
	// Its items made shorter in place is a narrowing, and said.
	edited(t, base, "schema/ticket.v6.schema.json", func(d map[string]any) {
		object(d, "properties")["contract_allowance"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	})
	if res := schemaCheck(t, base, tip); res.Passed || !strings.Contains(res.Detail, "schema/ticket.v6.schema.json#/properties/contract_allowance/items: its minLength of 1 is new") {
		t.Errorf("a narrowing of the records' schema: %+v", res)
	}
}

// A run record's session_time_limit, the session's own time limit, added in
// place to the one list of session_end's values the records' run schemas share
// (run.v2.schema.json's, which the later versions reach by $ref), takes the
// check as a widening: the branch changes that one file and takes every value
// its base took. The list without it again would be a narrowing, and said.
func TestTheSessionsOwnTimeLimitWidensTheRunSchemasInPlace(t *testing.T) {
	const v2 = "schema/run.v2.schema.json"
	dir := filepath.Join("..", "ticket", "schema")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	base, tip := map[string]string{}, map[string]string{}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		base["schema/"+e.Name()], tip["schema/"+e.Name()] = string(raw), string(raw)
	}
	without := func(d map[string]any) {
		end := object(d, "properties", "session_end")
		var kept []any
		for _, v := range end["enum"].([]any) {
			if v != "session_time_limit" {
				kept = append(kept, v)
			}
		}
		if len(kept) == len(end["enum"].([]any)) {
			t.Fatalf("%s's session_end takes no session_time_limit: %v", v2, end["enum"])
		}
		end["enum"] = kept
	}
	edited(t, base, v2, without)
	if res := schemaCheck(t, base, tip); !res.Passed || !strings.Contains(res.Detail, "each of the 1 JSON Schema file(s) the branch changes") {
		t.Errorf("session_time_limit added: %+v", res)
	}
	if res := schemaCheck(t, tip, base); res.Passed || !strings.Contains(res.Detail, v2+"#/properties/session_end: its enum is narrowed") || !strings.Contains(res.Detail, "session_time_limit") {
		t.Errorf("session_time_limit taken away: %+v", res)
	}
}

// A contract_check of json-schema is never run as a command: no stage is
// made for it, and the check judges the files read from git in the gate's own
// process, after the diff's checks and before the commands. Its failure stops
// none of them, so a round sees every failure at once.
func TestTheJSONSchemaCheckRunsBesideTheCommandsAndNeverAsOne(t *testing.T) {
	base := repoBase()
	for p, content := range schemaFiles(t) {
		base[p] = content
	}
	f := newFixture(t, base, func(tip map[string]string) {
		edited(t, tip, record, func(d map[string]any) { delete(object(d, "properties"), "note") })
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	})
	f.spec.Contract = ContractFrom(config.Builder{ContractPaths: []string{"schema"}, ContractCheck: " json-schema "})
	f.spec.ContractAllowance = []string{record}
	rep := f.run(t)
	if got := order(rep); got != "gate-file diff-size path-collisions protected-tests leak-scan contract boundary-test test boundary-lint lint boundary-anti-cheat anti-cheat" {
		t.Errorf("the checks ran as %s:%s", got, describe(rep))
	}
	if res := result(t, rep, CheckContract); res.Passed || res.Mend != MendWork || res.Command != "" || !strings.Contains(res.Detail, `the property "note" is removed`) {
		t.Errorf("the contract check:%s", describe(rep))
	}
	if !result(t, rep, CheckTest).Passed || !result(t, rep, CheckLint).Passed || rep.Passed {
		t.Errorf("the commands run after a narrowing, and the gate fails on it:%s", describe(rep))
	}
	for _, snap := range f.repo.snapshots {
		if strings.Contains(snap, "/contract/") {
			t.Errorf("a stage was made for the contract check: %s", snap)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(f.record, "exec-calls")); strings.Contains(string(raw), "json-schema") {
		t.Errorf("json-schema was run as a command:\n%s", raw)
	}
}
