package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

// MaxErrorLine counts an error's line with its newline. The daemon reads a
// run's lines by this bound: it drops a longer one whole, and warns.
const MaxErrorLine = 64 << 10

// maxHintLine leaves the message its room beside a long hint.
const maxHintLine = MaxErrorLine / 4

const cutNote = " … (cut: the rest did not fit on one line)"

// KeepsOwnErrors is the annotation of a command whose every end keeps the
// form it has under --json too, a flag of it refused among them: its caller
// reads that form, as a vendor's hook does, or its end is another program's.
// It is read on the command that ran and on its parents, so a group's holds
// for each command under it.
const KeepsOwnErrors = "saasy:keeps-own-errors"

type ErrorCode string

// ErrorValues is read by its keys: by the daemon, of a run it started, and by
// any script that runs saasy with --json.
type ErrorValues struct {
	Code    ErrorCode `json:"code,omitempty"`
	Message string    `json:"message"`
	Hint    string    `json:"hint,omitempty"`
}

type errorLine struct {
	Error *ErrorValues `json:"error"`
}

// Coded is an error that knows its own values. Error stays the whole sentence
// a person reads, the hint in it.
type Coded interface {
	error
	Values() ErrorValues
}

// CodedError with no Code marks its hint alone, for a code given further out.
type CodedError struct {
	Code ErrorCode
	// Err is the whole sentence, the hint in it.
	Err error
	// Message is Err's whole sentence where it is empty.
	Message string
	Hint    string
}

func (e *CodedError) Error() string { return e.Err.Error() }

func (e *CodedError) Unwrap() error { return e.Err }

func (e *CodedError) Values() ErrorValues {
	v := ErrorValues{Code: e.Code, Message: e.Message, Hint: e.Hint}
	if v.Message == "" {
		v.Message = e.Err.Error()
	}
	return v
}

func WithHint(code ErrorCode, message error, join, hint string) *CodedError {
	return &CodedError{Code: code, Err: &hinted{message, join + hint}, Message: message.Error(), Hint: hint}
}

// HintAtEnd takes a whole that ends in join and hint already, and adds
// neither.
func HintAtEnd(code ErrorCode, whole, join, hint string) *CodedError {
	e := &CodedError{Code: code, Err: errors.New(whole), Hint: hint}
	if hint != "" {
		e.Message = strings.TrimSuffix(whole, join+hint)
	}
	return e
}

type hinted struct {
	err  error
	rest string
}

func (h *hinted) Error() string { return h.err.Error() + h.rest }

func (h *hinted) Unwrap() error { return h.err }

// ValuesOf goes by the outermost error in err that has a code. The hint of any
// further in stays where it stands in the message.
func ValuesOf(err error) ErrorValues {
	return valuesOf(err, func(v ErrorValues) bool { return v.Code != "" })
}

// ValuesUnder gives general only where no error in err has a code. The hint is
// then the outermost that one of them marks.
func ValuesUnder(general ErrorCode, err error) ErrorValues {
	if v := ValuesOf(err); v.Code != "" {
		return v
	}
	v := valuesOf(err, func(v ErrorValues) bool { return v.Hint != "" })
	v.Code = general
	return v
}

func valuesOf(err error, serves func(ErrorValues) bool) ErrorValues {
	whole := err.Error()
	coded := outermost(err, serves)
	if coded == nil {
		return ErrorValues{Message: whole}
	}
	v := coded.Values()
	// An error around it that says other words than its own leaves nothing to
	// replace, and the message is then those words.
	v.Message = strings.Replace(whole, coded.Error(), v.Message, 1)
	return v
}

func outermost(err error, serves func(ErrorValues) bool) Coded {
	if coded, ok := err.(Coded); ok && serves(coded.Values()) {
		return coded
	}
	switch e := err.(type) {
	case interface{ Unwrap() error }:
		if in := e.Unwrap(); in != nil {
			return outermost(in, serves)
		}
	case interface{ Unwrap() []error }:
		for _, in := range e.Unwrap() {
			if in == nil {
				continue
			}
			if coded := outermost(in, serves); coded != nil {
				return coded
			}
		}
	}
	return nil
}

// Line cuts what does not fit MaxErrorLine. Take the secrets out first,
// because half a secret is not recognized as one.
func (v ErrorValues) Line() []byte {
	line := v.encoded()
	if len(line) <= MaxErrorLine {
		return line
	}
	v.Hint = fitted(v.Hint, maxHintLine)
	message := v.Message
	v.Message = ""
	v.Message = fitted(message, MaxErrorLine-len(v.encoded()))
	return v.encoded()
}

func (v ErrorValues) encoded() []byte {
	var b bytes.Buffer
	// Three texts always encode.
	_ = json.NewEncoder(&b).Encode(errorLine{&v})
	return EscapedJSON(b.Bytes())
}

// fitted cuts at white space alone. The daemon holds secrets that a run is
// never handed, and looks for them only once the run has cut the text, so a
// part of a word could be a part of one that nobody recognizes.
func fitted(text string, room int) string {
	if escapedLen(text) <= room {
		return text
	}
	room -= escapedLen(cutNote)
	kept := 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			kept = i
		}
		if room -= escapedLen(text[i : i+size]); room < 0 {
			break
		}
		i += size
	}
	return strings.TrimSpace(text[:kept] + cutNote)
}

func escapedLen(text string) int {
	quoted, _ := json.Marshal(text)
	return len(EscapedJSON(quoted)) - len(`""`)
}

func ParseErrorLine(line []byte) (ErrorValues, bool) {
	var l errorLine
	if err := json.Unmarshal(line, &l); err != nil || l.Error == nil || l.Error.Message == "" {
		return ErrorValues{}, false
	}
	return *l.Error, true
}

// JSONAmong is how an error is said that ends saasy before its flags are read,
// a flag refused or an unknown command. --json is looked for as a word and
// never parsed, so it counts after the refused word, and as another flag's
// value.
func JSONAmong(args []string) bool {
	among := false
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--json" {
			among = true
		} else if value, given := strings.CutPrefix(arg, "--json="); given {
			set, err := strconv.ParseBool(value)
			among = set || err != nil
		}
	}
	return among
}

func SaysOwnErrors(cmd *cobra.Command) bool {
	for ; cmd != nil; cmd = cmd.Parent() {
		if cmd.Annotations[KeepsOwnErrors] != "" {
			return true
		}
	}
	return false
}
