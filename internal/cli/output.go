// Package cli holds what every subcommand shares: the global output mode and
// the writers it prints to. Features import it; it imports no feature.
package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode/utf16"
	"unicode/utf8"
)

// CodeReportNotPrinted is of a command that did its work, and whose report of
// it could not be printed.
const CodeReportNotPrinted ErrorCode = "report-not-printed"

// OwnSecrets is the annotation of a command that reads the accounts' secrets
// itself, or names them as it leaves them out of what it hands over, and
// takes every account's secret out of saasy's own environment once it has
// (run, review, serve, architect, and credentials list, encrypt, and
// decrypt): every other command's start takes them out before
// it starts anything. It is read on the command that runs alone, never on a
// parent, so each such command carries it itself.
const OwnSecrets = "saasy:own-secrets"

// PublishingKey is the annotation of a command that publishes, the one kind
// of command that reads the publishing App's key: it reads the key's
// variables itself and takes them out of saasy's own environment once it
// has. Every other command that runs has them taken out unread at its start,
// before anything else, whatever else it reads and whether or not the
// machine's config reads, so that no run, session, gate, hook, or child of
// the daemon ever holds them. A help, a flag, or an argument count saasy
// refuses ends saasy before any command runs, so before that start, with
// nothing started. It is read on the command that runs alone, as OwnSecrets
// is.
const PublishingKey = "saasy:publishing-key"

// ReviewerKey is the annotation of `saasy serve` alone, the one command that
// reads saasy's reviewer App's key's variables: every other command that runs
// has the two taken out unread at its start, as PublishingKey's are, so that no
// run, session, or other command ever holds them. It is read on the command
// that runs alone, so `serve status` under serve has them taken out.
const ReviewerKey = "saasy:reviewer-key"

// Output is the single place a command prints through. When JSON is set
// (the global --json flag), Emit writes the value as indented JSON and the
// human renderer is skipped.
type Output struct {
	JSON   bool
	Stdout io.Writer
	Stderr io.Writer
	// Color styles human output on Stdout; set from DetectColor in main.
	Color Palette
	// Redact takes the secrets a command read out of an error said as JSON,
	// before a long one is cut (Fail). Nil where the command read none, and
	// where it takes them out itself.
	Redact func(string) string
}

// Emit prints v as JSON when the flag is set, otherwise calls human with
// the stdout writer. Every command result goes through here so that --json
// is honoured uniformly. The JSON holds no character that draws nothing or
// moves what is drawn as it is (EscapedJSON).
func (o *Output) Emit(v any, human func(w io.Writer)) error {
	if o.JSON {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		if err := enc.Encode(v); err != nil {
			return err
		}
		_, err := o.Stdout.Write(EscapedJSON(buf.Bytes()))
		return err
	}
	human(o.Stdout)
	return nil
}

// EscapedJSON is encoded JSON with every character Unseen holds written as a
// \uXXXX escape, a pair of them past the first plane, so that no --json
// output, nor `ticket export`'s, which encodes its own lines, reaches a
// terminal holding one raw and every decoded value is what it was: Go's
// encoder escapes the C0 controls, U+2028, and U+2029 alone, and leaves a
// direction mark, a zero-width character, a C1 control, DEL, and a variation
// selector as they are. Such a character can only be inside a string, where
// the escape means it; the line ends of the indent are left. A byte that is
// no character, which only a raw message could carry, is written as U+FFFD,
// as Go's decoder reads it.
func EscapedJSON(raw []byte) []byte {
	var b bytes.Buffer
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRune(raw[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\u%04x`, utf8.RuneError)
		case r == '\n' || !Unseen(r):
			b.Write(raw[i : i+size])
		case r > 0xffff:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
		i += size
	}
	return b.Bytes()
}
