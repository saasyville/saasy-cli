package ticket

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The JSON Schema is the contract between this code and every records repo.
// It is embedded so the binary always validates against the versions it
// reads: each kind's schema for versions 1 to 8, a file checked against its
// own version's. A publication's kind starts at version 6, and has its schemas
// from there alone.
//
//go:embed schema/*.json
var schemaFS embed.FS

// The kinds of record, each with a schema file per version it is read at.
const (
	kindTicket = "ticket"
	kindRun    = "run"
	kindPause  = "pause"
	// kindPublication is a publication's record, a kind from version 6 on.
	kindPublication = "publication"
)

var schemaFiles = map[string]map[int]string{
	kindTicket:      {1: "ticket.schema.json", 2: "ticket.v2.schema.json", 3: "ticket.v3.schema.json", 4: "ticket.v4.schema.json", 5: "ticket.v5.schema.json", 6: "ticket.v6.schema.json", 7: "ticket.v7.schema.json", 8: "ticket.v8.schema.json"},
	kindRun:         {1: "run.schema.json", 2: "run.v2.schema.json", 3: "run.v3.schema.json", 4: "run.v4.schema.json", 5: "run.v5.schema.json", 6: "run.v6.schema.json", 7: "run.v7.schema.json", 8: "run.v8.schema.json"},
	kindPause:       {1: "pause.schema.json", 2: "pause.v2.schema.json", 3: "pause.v3.schema.json", 4: "pause.v4.schema.json", 5: "pause.v5.schema.json", 6: "pause.v6.schema.json", 7: "pause.v7.schema.json", 8: "pause.v8.schema.json"},
	kindPublication: {6: "publication.v6.schema.json", 7: "publication.v7.schema.json", 8: "publication.v8.schema.json"},
}

var (
	schemaOnce sync.Once
	compiled   = map[string]map[int]*jsonschema.Schema{}
	schemaErr  error
)

// schemaBase is the URL each schema's $id names it under, which a version 2
// schema's $ref to version 1's resolves against.
const schemaBase = "https://saasyville.dev/schema/"

func compileSchemas() {
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	for _, versions := range schemaFiles {
		for _, name := range versions {
			raw, err := schemaFS.ReadFile("schema/" + name)
			if err == nil {
				var doc any
				if doc, err = jsonschema.UnmarshalJSON(bytes.NewReader(raw)); err == nil {
					err = c.AddResource(schemaBase+name, doc)
				}
			}
			if err != nil {
				schemaErr = fmt.Errorf("embedded schema %s: %w", name, err)
				return
			}
		}
	}
	for kind, versions := range schemaFiles {
		compiled[kind] = map[int]*jsonschema.Schema{}
		for v, name := range versions {
			if compiled[kind][v], schemaErr = c.Compile(schemaBase + name); schemaErr != nil {
				return
			}
		}
	}
}

// VersionOf is the schema_version a record's bytes name, 0 where they name
// none; bytes that are not a JSON object are an error.
func VersionOf(raw []byte) (int, error) {
	var head struct {
		Version json.RawMessage `json:"schema_version"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return 0, fmt.Errorf("not JSON: %w", err)
	}
	var v int
	if len(head.Version) > 0 && json.Unmarshal(head.Version, &v) != nil {
		return 0, fmt.Errorf("schema_version %s is not a whole number", head.Version)
	}
	return v, nil
}

// readAt checks a record's bytes against the schema of the version they name
// and returns them as SchemaVersion's, a version at a time, each step checked
// against its version's schema: a version 1 record rewritten by its step as version
// 2, a version 2 one taken as version 3 with nothing changed but its number,
// the levels' and the roster's fields absent, a version 3 one as version 4 the
// same way, the shadow's absent, a version 4 one as version 5, the tally's
// absent, a version 5 one as version 6, its counts kept as written though version 6
// gives rounds and round another meaning (RoundsVersion), a version 6 one
// as version 7, a shadow's continuation absent, and a version 7 one as version 8,
// a ticket's lane read out of its status (laneUp). A version this
// binary does not know is refused, naming it. A key repeated within an object
// is refused before anything (repeatedKey).
func readAt(kind string, raw []byte, steps map[int]step) ([]byte, error) {
	schemaOnce.Do(compileSchemas)
	if schemaErr != nil {
		return nil, schemaErr
	}
	if err := repeatedKey(raw); err != nil {
		return nil, err
	}
	v, err := VersionOf(raw)
	if err != nil {
		return nil, err
	}
	if compiled[kind][v] == nil {
		return nil, fmt.Errorf("schema_version %d is not one this binary reads (1 to %d, the last the one it writes): a newer saasy wrote it, so install the saasy the project's other machines run", v, SchemaVersion)
	}
	for {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("not JSON: %w", err)
		}
		if err := compiled[kind][v].Validate(doc); err != nil {
			return nil, fmt.Errorf("schema: %w", err)
		}
		if v == SchemaVersion {
			return raw, nil
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		if up := steps[v]; up != nil {
			if err := up(fields); err != nil {
				return nil, fmt.Errorf("reading version %d as %d: %w", v, v+1, err)
			}
		}
		v++
		fields["schema_version"] = json.RawMessage(fmt.Sprint(v))
		if raw, err = json.Marshal(fields); err != nil {
			return nil, err
		}
	}
}

// step rewrites a record's fields from one version to the next.
type step func(fields map[string]json.RawMessage) error

var ticketSteps = map[int]step{1: ticketUp, 7: laneUp}

// ticketUp reads a version 1 ticket as version 2: its builder is its to.
func ticketUp(fields map[string]json.RawMessage) error {
	fields["to"] = fields["builder"]
	delete(fields, "builder")
	return nil
}

// laneUp reads a version 7 ticket as version 8: a task that a run took, and
// that is neither done nor parked since, holds a repo Builder lane. At ready
// only one that a run sent back does: a person's ready says nothing of a run,
// so it holds none.
func laneUp(fields map[string]json.RawMessage) error {
	var typ, status string
	if err := errors.Join(json.Unmarshal(fields["type"], &typ), json.Unmarshal(fields["status"], &status)); err != nil {
		return err
	}
	if typ != TypeTask {
		return nil
	}
	switch status {
	case StatusClaimed, StatusInProgress, StatusVerifying, StatusInReview, StatusChangesRequested, StatusBlocked, StatusFailed:
		return setJSON(fields, fieldLane, true)
	case StatusReady:
		if fields["returned_by"] != nil {
			return setJSON(fields, fieldLane, true)
		}
	}
	return nil
}

// builderKeys are a version 1 run record's fields that are the Builder's,
// which version 2 keeps in its part.
var builderKeys = []string{
	"branch", "base_commit", "verified_commit", "pushed", "uncommitted", "refused_commit",
	"continues", "round", "continued_commit", "claimed_from", "rule", "declared",
	"gate", "gate_notes", "diff_lines", "pr_url", "merged_commit",
}

// runUp reads a version 1 run record as version 2: its Builder's fields moved
// into the part, its builder the part's name; vendor read as the entry's
// harness and session_end's vendor as server; rate_limit folded into
// usage_after; the entry's model taken from model_ran where the record asked
// for an alias, an old record being read as no swap;
// role builder, and the kind the charter gives the Builder in kinds, code
// where it gives none; attempt round on a record with a round and first on
// any other.
func runUp(kinds map[string]string) step {
	return func(fields map[string]json.RawMessage) error {
		part := map[string]json.RawMessage{"name": fields["builder"]}
		for _, key := range builderKeys {
			if value, ok := fields[key]; ok {
				part[key] = value
				delete(fields, key)
			}
		}
		var name, model, ran, end string
		var entry RunEntry
		_ = json.Unmarshal(fields["builder"], &name)
		_ = json.Unmarshal(fields["vendor"], &entry.Harness)
		_ = json.Unmarshal(fields["model"], &model)
		_ = json.Unmarshal(fields["effort"], &entry.Effort)
		_ = json.Unmarshal(fields["model_ran"], &ran)
		if ran != "" && config.CheckModel(entry.Harness, model) != nil {
			model = ran
		}
		entry = BuilderEntry(kinds[name], entry.Harness, model, entry.Effort)
		for _, key := range []string{"vendor", "model", "effort"} {
			delete(fields, key)
		}
		attempt := AttemptFirst
		if _, ok := part["round"]; ok {
			attempt = AttemptRound
		}
		if json.Unmarshal(fields["session_end"], &end) == nil && end == "vendor" {
			fields["session_end"] = json.RawMessage(`"` + SessionServer + `"`)
		}
		if raw, ok := fields["rate_limit"]; ok {
			var l struct {
				Status      string  `json:"status"`
				Type        string  `json:"type"`
				Utilization float64 `json:"utilization"`
				ResetsAt    int64   `json:"resets_at"`
			}
			if err := json.Unmarshal(raw, &l); err != nil {
				return err
			}
			usage := RunUsage{Status: l.Status, Window: l.Type, Windows: []UsageWindow{{Name: l.Type, Used: l.Utilization, ResetsAt: l.ResetsAt}}}
			delete(fields, "rate_limit")
			if err := setJSON(fields, "usage_after", usage); err != nil {
				return err
			}
		}
		if err := setJSON(fields, "entry", entry); err != nil {
			return err
		}
		if err := setJSON(fields, "attempt", attempt); err != nil {
			return err
		}
		return setJSON(fields, "builder", part)
	}
}

func setJSON(fields map[string]json.RawMessage, key string, v any) error {
	raw, err := json.Marshal(v)
	fields[key] = raw
	return err
}

// repeatedKey refuses a key repeated within one JSON object, at any depth,
// by a walk of the tokens before anything is decoded: the schema's reader
// keeps a repeated key's last value, while Go's decoder lays the last value
// over the first, so a field the last leaves out keeps the first's value
// (a comment's run among them), which the schema never saw. Bytes that are
// not JSON pass here, for the schema's reader to say what is wrong.
func repeatedKey(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	// One entry per open object or array: an object's keys, nil for an
	// array; key is true where an object's next token is a key or its end.
	type open struct {
		keys map[string]bool
		key  bool
	}
	var stack []*open
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil
		}
		var top *open
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if top != nil && top.keys != nil && top.key {
			k, ok := tok.(string)
			if !ok {
				stack = stack[:len(stack)-1] // the object's end
				continue
			}
			if top.keys[k] {
				return fmt.Errorf("the key %q is repeated within one object, and a record holds each key once", k)
			}
			top.keys[k], top.key = true, false
			continue
		}
		if top != nil && top.keys != nil {
			top.key = true // this token is the key's value
		}
		switch tok {
		case json.Delim('{'):
			stack = append(stack, &open{keys: map[string]bool{}, key: true})
		case json.Delim('['):
			stack = append(stack, &open{})
		case json.Delim(']'):
			stack = stack[:len(stack)-1]
		}
	}
}

// ValidateTicketJSON checks raw ticket bytes against their version's schema,
// reads an older ticket as SchemaVersion's (readAt) and an old value as its new
// name (readOld), checks the Go-level invariants, and returns the decoded
// ticket in canonical form.
func ValidateTicketJSON(raw []byte) (*Ticket, error) {
	raw, err := readAt(kindTicket, raw, ticketSteps)
	if err != nil {
		return nil, err
	}
	var t Ticket
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, err
	}
	t.readOld()
	if err := t.Validate(); err != nil {
		return nil, err
	}
	t.Normalize()
	return &t, nil
}

// ValidateRunJSON is ValidateTicketJSON for run records, a version 1
// Builder's kind read as code (Store.ReadRun reads the charter's).
func ValidateRunJSON(raw []byte) (*RunRecord, error) { return validateRunJSON(raw, nil) }

// validateRunJSON is ValidateRunJSON with the kinds of the project's
// Builders by name, which a version 1 record does not hold. The record keeps
// the version its bytes were written at (RunRecord.Written).
func validateRunJSON(raw []byte, kinds map[string]string) (*RunRecord, error) {
	written, _ := VersionOf(raw)
	raw, err := readAt(kindRun, raw, map[int]step{1: runUp(kinds)})
	if err != nil {
		return nil, err
	}
	var r RunRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	r.Written = written
	r.readOld()
	if err := r.Validate(); err != nil {
		return nil, err
	}
	r.Normalize()
	return &r, nil
}

// ValidatePauseJSON is ValidateTicketJSON for the project's pause, an older
// pause read as SchemaVersion's unchanged. Its words come back as one line of
// printable text, for a terminal and a log.
func ValidatePauseJSON(raw []byte) (*ProjectPause, error) {
	raw, err := readAt(kindPause, raw, nil)
	if err != nil {
		return nil, err
	}
	var p ProjectPause
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	p.By, p.Machine, p.Reason = line(p.By), line(p.Machine), line(p.Reason)
	return &p, nil
}

// Encode renders a ticket as the canonical bytes written to disk: two-space
// indent, keys in struct order, trailing newline. Export and import rely on
// this being deterministic.
func Encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
