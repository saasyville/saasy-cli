package studioindex

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestFrontMatterRequiresPlainValues(t *testing.T) {
	for _, value := range []string{
		"|", ">", "'quoted'", `"quoted"`, "[one]", "{key: value}", "&anchor", "*alias", "!tag", "#comment", "%directive", "@reserved", "`reserved`",
		",", ",item",
		"one: two", "one:\ttwo", "one #comment", "one\t#comment", "- item", "? key", "-\titem", "?\tkey", "-", "?", "trailing:",
	} {
		t.Run(value, func(t *testing.T) {
			_, p := frontMatter([]byte("---\nfield: " + value + "\n---\n"))
			if p == nil || p.Kind != NotPlain || !strings.Contains(p.Text, "YAML syntax") {
				t.Errorf("value %q: %+v", value, p)
			}
		})
	}
	for _, tc := range []struct{ name, raw, reason string }{
		{"invalid UTF-8", "---\nfield: \xff\n---\n", "UTF-8"},
		{"bare carriage return", "---\nfield: one\rtwo\n---\n", "control character"},
		{"Unicode line break", "---\nfield: one" + string(rune(0x2028)) + "two\n---\n", "control character"},
		{"not a field", "---\nfield\n---\n", "key: value"},
		{"indented", "---\n field: value\n---\n", "key: value"},
		{"duplicate", "---\nfield: one\nfield: two\n---\n", "repeats"},
		{"no separation", "---\nfield:value\n---\n", "space after"},
		{"unused key without separation", "---\nfield: value\nunused:value\n---\n", "space after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p := frontMatter([]byte(tc.raw))
			if p == nil || p.Kind != NotPlain || !strings.Contains(p.Text, tc.reason) {
				t.Errorf("%q: %+v; want %s", tc.raw, p, tc.reason)
			}
		})
	}
}

func TestFrontMatterReturnsEveryKeyHeldToThePlainRule(t *testing.T) {
	for _, ending := range []string{"\n", "\r\n"} {
		text := "---\nfield: some | text:without#syntax\nunused: other words \t\n\nempty:\n---\n# Heading\n"
		doc, p := frontMatter([]byte(strings.ReplaceAll(text, "\n", ending)))
		want := map[string]string{"field": "some | text:without#syntax", "unused": "other words", "empty": ""}
		if p != nil || !maps.Equal(doc.fields, want) || doc.body != "# Heading\n" {
			t.Errorf("every key: %v, %q, %+v", doc.fields, doc.body, p)
		}
	}
	// A blank YAML does not trim is the value's own, and a key no format
	// reads is held to the plain rule as every other is.
	nbsp := string(rune(0xa0))
	if doc, p := frontMatter([]byte("---\nfield: words" + nbsp + "\n---\n")); p != nil || doc.fields["field"] != "words"+nbsp {
		t.Errorf("a blank YAML keeps: %q, %+v", doc.fields["field"], p)
	}
	if _, p := frontMatter([]byte("---\nfield: words\nunused: [a, b]\n---\n")); p == nil || p.Kind != NotPlain || !strings.Contains(p.Text, `"unused"`) {
		t.Errorf("an unread key's list: %+v", p)
	}
}

func TestFrontMatterRefusesYAMLsNulls(t *testing.T) {
	for _, value := range []string{"~", "null", "Null", "NULL"} {
		for _, raw := range []string{"---\nfield: " + value + "\n---\n", "---\nlist: [one, " + value + "]\n---\n"} {
			if _, p := frontMatter([]byte(raw), "list"); p == nil || p.Kind != NotPlain {
				t.Errorf("%q was read: %+v", raw, p)
			}
		}
	}
	for _, value := range []string{"nullable", "nul", "~home", "a null"} {
		if doc, p := frontMatter([]byte("---\nfield: " + value + "\n---\n")); p != nil || doc.fields["field"] != value {
			t.Errorf("%q: %v, %+v", value, doc.fields, p)
		}
	}
}

func TestFrontMatterKeysAreLowercaseLettersDigitsAndHyphens(t *testing.T) {
	for _, key := range []string{"keeps-guarantee", "a2", "2fa", "x"} {
		if doc, p := frontMatter([]byte("---\n" + key + ": value\n---\n")); p != nil || doc.fields[key] != "value" {
			t.Errorf("key %q: %v, %+v", key, doc.fields, p)
		}
	}
	for _, key := range []string{"Field", "field_name", "field name", "f" + string(rune(0xef)) + "eld", "field.name", "# field", "\"field\"", "[field]"} {
		if _, p := frontMatter([]byte("---\n" + key + ": value\n---\n")); p == nil || p.Kind != NotPlain || !strings.Contains(p.Text, "key: value") {
			t.Errorf("key %q was read: %+v", key, p)
		}
	}
}

func TestFrontMatterReadsAListKeyFromOneLineOfPlainValues(t *testing.T) {
	for _, tc := range []struct {
		value string
		items []string
	}{
		{"[2026-01-02-example-first-choice]", []string{"2026-01-02-example-first-choice"}},
		{"[a, b]", []string{"a", "b"}},
		{"[ a ,\tb ]", []string{"a", "b"}},
		{"[some words, other]", []string{"some words", "other"}},
	} {
		doc, p := frontMatter([]byte("---\nrevises: "+tc.value+"\nstatus: intact\n---\n"), "revises")
		if p != nil || !slices.Equal(doc.lists["revises"], tc.items) || doc.fields["status"] != "intact" {
			t.Errorf("%q: %v, %+v", tc.value, doc.lists, p)
		}
	}
	for _, tc := range []struct{ name, value, reason string }{
		{"empty list", "[]", "empty list"},
		{"blank list", "[ ]", "empty list"},
		{"no value", "", "one-line list"},
		{"plain value", "a", "one-line list"},
		{"comma-separated value", "a, b", "one-line list"},
		{"unclosed", "[a, b", "one-line list"},
		{"comment after", "[a] # note", "one-line list"},
		{"empty item", "[a, , b]", "empty item"},
		{"trailing comma", "[a, b,]", "empty item"},
		{"item twice", "[a, b, a]", "twice"},
		{"nested list", "[a, [b]]", "YAML syntax"},
		{"mapping", "[{a: b}]", "YAML syntax"},
		{"pair", "[a: b]", "YAML syntax"},
		{"quoted", `["a"]`, "YAML syntax"},
		{"comment inside", "[a #c]", "YAML syntax"},
		{"alias", "[*a]", "YAML syntax"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p := frontMatter([]byte("---\nrevises: "+tc.value+"\n---\n"), "revises")
			if p == nil || p.Kind != NotPlain || !strings.Contains(p.Text, tc.reason) {
				t.Errorf("%q: %+v; want %s", tc.value, p, tc.reason)
			}
		})
	}
	// A block list is several lines a field, which no line of plain key:
	// value reads.
	if _, p := frontMatter([]byte("---\nrevises:\n  - a\n  - b\n---\n"), "revises"); p == nil || p.Kind != NotPlain {
		t.Errorf("a block list was read: %+v", p)
	}
}

func TestFrontMatterRequiresEveryRowField(t *testing.T) {
	for _, keys := range [][]string{{"layer", "status"}, {"title", "status", "owner"}, {"track", "date"}} {
		for _, missingKey := range keys {
			var front strings.Builder
			front.WriteString("---\n")
			for _, key := range keys {
				if key != missingKey {
					front.WriteString(key + ": value\n")
				}
			}
			front.WriteString("---\n")
			doc, p := frontMatter([]byte(front.String()))
			found := missing(doc, keys...)
			if p != nil || len(found) != 1 || found[0].Kind != MissingField || !strings.Contains(found[0].Text, "missing field \""+missingKey+"\"") {
				t.Errorf("missing %s: %+v, %+v", missingKey, found, p)
			}
		}
	}
}
