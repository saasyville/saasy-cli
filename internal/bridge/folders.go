package bridge

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The bridge folders inside a run directory. Calls is written by the session
// and read by the broker; Answers is written by the broker and read by the
// session. The run directory around them is readable to the session, which
// writes in it only the paths policy.Confine opens: of the bridge's, Calls
// alone.
const (
	Dir     = policy.BridgeFolder
	Calls   = policy.BridgeCallsFolder
	Answers = policy.BridgeAnswersFolder
	// OutcomeFile is where the broker records the run's declared outcome
	// (ticket_update), for the run command to read after the session,
	// LevelFile the level the Builder reported of its pull request
	// (ticket_level), and StatementsFile its statements report
	// (ticket_statements), each JSON for a program to read.
	OutcomeFile    = "outcome.json"
	LevelFile      = "level.json"
	StatementsFile = "statements.json"
	// FilingsFile is where a shadow run's broker keeps the filings, comments,
	// and acknowledgements it answered in place of the board, for the run
	// command to read into the shadow's record.
	FilingsFile = "filings.json"
	// SummaryFile is where a shadow run's broker keeps its Builder's last
	// comment on its own ticket whole, its summary, which the filings file
	// keeps cut, for the pull request the shadow would have opened.
	SummaryFile = "summary.json"
	// TrippedFile is left by the broker once the run's calls cap has tripped:
	// the proxy reads it and answers further calls itself instead of waiting
	// for answers that will not come.
	TrippedFile = "tripped"
)

// trippedText is what the proxy tells the session once the bridge is closed.
const trippedText = "the bridge is closed for this run: its calls cap has tripped, and no further call is answered until the session ends. A cap is a total for the run"

// Tripped reports whether the broker has closed the bridge for the run.
func (f Folders) Tripped() bool {
	_, err := os.Lstat(filepath.Join(f.Dir, TrippedFile))
	return err == nil
}

// The proxy is handed the bridge folder and the run token in its own
// environment by the MCP config (policy.BridgeDirEnv, policy.BridgeTokenEnv),
// never in the session's.

// MaxCall bounds a call file. A larger one is refused unread.
const MaxCall = 256 << 10

// Folders names the bridge folders of a run directory.
type Folders struct {
	Dir, Calls, Answers string
}

// FoldersIn returns the bridge folders of runDir.
func FoldersIn(runDir string) Folders {
	dir := filepath.Join(runDir, Dir)
	return Folders{Dir: dir, Calls: filepath.Join(dir, Calls), Answers: filepath.Join(dir, Answers)}
}

// Prepare makes the bridge folders. The launcher calls it before the
// boundary is written, so the paths exist when they become rules; a broker
// started first calls it too, and the second call changes nothing.
func Prepare(runDir string) (Folders, error) {
	f := FoldersIn(runDir)
	for _, dir := range []string{f.Dir, f.Calls, f.Answers} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return f, fmt.Errorf("making the bridge folder %s: %w", dir, err)
		}
	}
	return f, nil
}

// Call is one tool call as the proxy writes it: the tool, the arguments as
// the model gave them, an ID that names the answer file, and a MAC over the
// three made with the run token. The token itself is never written: the
// call files stay after the run as its record, and a record holds no
// secret. The broker, which has the token, recomputes the MAC.
type Call struct {
	ID   string
	Tool string
	Args json.RawMessage
	MAC  string
}

// callFile is a call as its file holds it. The arguments are kept as a
// string, not as JSON inside JSON: an encoder is free to rewrite JSON it
// embeds (it escapes <, >, and &, and drops white space), and the MAC is
// made over the arguments' bytes, so a call written that way no longer
// verifies. A string is read back byte for byte as it was written.
type callFile struct {
	ID   string `json:"id"`
	Tool string `json:"tool"`
	Args string `json:"args"`
	MAC  string `json:"mac"`
}

// MarshalJSON writes the call in its file form. Arguments that are not valid
// UTF-8 are refused: a string encoder replaces the bytes that are not, and
// the call would be read back as another than was signed.
func (c Call) MarshalJSON() ([]byte, error) {
	if !utf8.Valid(c.Args) {
		return nil, errors.New("bridge: the call's arguments are not valid UTF-8, and a call is kept as text; send the arguments as plain JSON text")
	}
	return json.Marshal(callFile{ID: c.ID, Tool: c.Tool, Args: string(c.Args), MAC: c.MAC})
}

// UnmarshalJSON reads the call from its file form.
func (c *Call) UnmarshalJSON(raw []byte) error {
	var f callFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return err
	}
	*c = Call{ID: f.ID, Tool: f.Tool, Args: json.RawMessage(f.Args), MAC: f.MAC}
	return nil
}

// Sign sets the call's MAC with the run token.
func (c *Call) Sign(token string) { c.MAC = mac(token, c) }

// Verify reports whether the call's MAC was made with token, in constant
// time. An unsigned call never verifies.
func (c Call) Verify(token string) bool {
	if c.MAC == "" || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.MAC), []byte(mac(token, &c))) == 1
}

// mac is HMAC-SHA256 with the token as key over the ID, the tool, and the
// arguments, each on its own line, so no field can borrow bytes from another.
func mac(token string, c *Call) string {
	h := hmac.New(sha256.New, []byte(token))
	for _, part := range [][]byte{[]byte(c.ID), []byte(c.Tool), c.Args} {
		h.Write(part)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Answer is what the broker writes back: the tool's result, or an error
// naming the rule that refused the call. Exactly one of the two is set.
type Answer struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// callIDRe is the shape of a call ID, and so of a call or answer file's
// name: the proxy makes them from random bytes, and the broker reads a file
// under no other name.
var callIDRe = regexp.MustCompile(`^[a-f0-9]{24}$`)

// NewCallID returns a fresh call ID.
func NewCallID() string {
	var b [12]byte
	// Never fails: the runtime stops the program if the system has no random
	// bytes to give.
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ValidCallID reports whether id has the shape of a call ID.
func ValidCallID(id string) bool { return callIDRe.MatchString(id) }

// fileName is the file a call or answer with the given ID is kept under.
func fileName(id string) string { return id + ".json" }

// idOf is the ID a file name stands for, or "" for a name that is not a
// call's: the temporary name a call is written under first, or anything a
// session dropped into the folder.
func idOf(name string) string {
	id, ok := strings.CutSuffix(name, ".json")
	if !ok || !ValidCallID(id) {
		return ""
	}
	return id
}

// writeWhole writes content to dir/name as a new file, whole: first under a
// temporary name, then renamed into place, so a reader never sees a part.
// Nothing may already be at the name: a write never goes through whatever
// was put there first.
func writeWhole(dir, name string, content []byte) error {
	tmp, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	final := filepath.Join(dir, name)
	// A link planted at the final name would not be written through: the
	// rename replaces whatever is there with the new file. It is refused
	// instead, so a name is used once.
	if _, err := os.Lstat(final); err == nil {
		os.Remove(tmpName)
		return fmt.Errorf("%s is already there", final)
	} else if !errors.Is(err, os.ErrNotExist) {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, final); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// WriteCall writes a call into the calls folder. The proxy calls it, inside
// the boundary.
func (f Folders) WriteCall(c Call) error {
	if !ValidCallID(c.ID) {
		return fmt.Errorf("bridge: call ID %q is not one NewCallID makes", c.ID)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if len(raw) > MaxCall {
		return fmt.Errorf("bridge: the call is %d bytes as it is kept (a quote or a backslash takes two bytes, and <, >, and & six each), over the %d a call may be; shorten the arguments", len(raw), MaxCall)
	}
	return writeWhole(f.Calls, fileName(c.ID), raw)
}

// WaitAnswer polls the answers folder for the answer to id until the deadline.
// The proxy calls it, inside the boundary. The answers folder is the
// broker's: nothing the session runs can write it, so what is read here is
// the broker's word.
func (f Folders) WaitAnswer(id string, timeout time.Duration) (Answer, error) {
	deadline := time.Now().Add(timeout)
	path := filepath.Join(f.Answers, fileName(id))
	for {
		raw, err := os.ReadFile(path)
		if err == nil {
			var a Answer
			if err := json.Unmarshal(raw, &a); err != nil {
				return Answer{}, fmt.Errorf("bridge: the answer to call %s cannot be read: %w", id, err)
			}
			if a.ID != id {
				return Answer{}, fmt.Errorf("bridge: the answer file for call %s answers call %q", id, a.ID)
			}
			return a, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return Answer{}, fmt.Errorf("bridge: reading the answer to call %s: %w", id, err)
		}
		if time.Now().After(deadline) {
			return Answer{}, fmt.Errorf("bridge: no answer to call %s within %s; the broker in the launching process may have stopped", id, timeout)
		}
		time.Sleep(pollInterval)
	}
}

// pollInterval is how often the proxy and the broker look for new files.
var pollInterval = 100 * time.Millisecond

// readCall reads one call file as what it is and nothing else: a plain file
// with one name, under MaxCall, never through a link (safefs.Read). The
// folder it is in is the session's to write, so the file is the session's
// word and nothing about it is trusted but its bytes, once read.
func readCall(path string, id string) (Call, error) {
	raw, err := safefs.Read(path, MaxCall)
	if err != nil {
		return Call{}, err
	}
	var c Call
	if err := json.Unmarshal(raw, &c); err != nil {
		return Call{}, fmt.Errorf("it is not a call: %w", err)
	}
	if c.ID != id {
		return Call{}, fmt.Errorf("it names call %q under the file of call %s", c.ID, id)
	}
	return c, nil
}

// WriteAnswer writes the answer to a call. The broker calls it, outside the
// boundary, into the folder only it writes.
func (f Folders) WriteAnswer(a Answer) error {
	if !ValidCallID(a.ID) {
		return fmt.Errorf("bridge: answer ID %q is not a call ID", a.ID)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return writeWhole(f.Answers, fileName(a.ID), raw)
}

// Outcome is the run's declared outcome (ticket_update): the Builder's word
// that its ticket ends failed, with a reason from the fixed list and a
// detail. The run command reads it after the session and makes the
// transition; the Builder changes no status itself.
type Outcome struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
	// Statement is, for a spec-question alone, the statement it questions,
	// and Detail then the question.
	Statement string `json:"statement,omitempty"`
	Detail    string `json:"detail,omitempty"`
	// DiffEstimate and DiffLimitNeeded are the Builder's estimate of a diff
	// the run's limit would refuse, and the limit the work needs, in lines;
	// 0 where it gave none.
	DiffEstimate    int       `json:"diff_estimate,omitempty"`
	DiffLimitNeeded int       `json:"diff_limit_needed,omitempty"`
	At              time.Time `json:"at"`
}

// Level is the level the Builder reported of its pull request (ticket_level):
// its highest file's on the risk levels' table.
type Level struct {
	Level int       `json:"level"`
	At    time.Time `json:"at"`
}

// writeLevel records the level, replacing an earlier report: the last word
// of the session is the one the run command reads.
func (f Folders) writeLevel(l Level) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return replaceWhole(f.Dir, LevelFile, raw)
}

// ReadLevel returns the level the Builder reported, or nil when it reported
// none. The run command calls it; the file is the broker's own.
func ReadLevel(runDir string) (*Level, error) {
	raw, err := os.ReadFile(filepath.Join(FoldersIn(runDir).Dir, LevelFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l Level
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("the run's level file cannot be read: %w", err)
	}
	return &l, nil
}

// Statements is the statements report the Builder made (ticket_statements):
// each statement its work builds or relies on, with its tests or why none.
type Statements struct {
	Items []ticket.RunStatement `json:"items"`
	At    time.Time             `json:"at"`
}

// writeStatements records the report, replacing an earlier one.
func (f Folders) writeStatements(s Statements) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return replaceWhole(f.Dir, StatementsFile, raw)
}

// ReadStatements returns the statements report the Builder made, or nil when
// it made none. The run command calls it; the file is the broker's own, read
// as a plain file within the bound a call has.
func ReadStatements(runDir string) (*Statements, error) {
	raw, err := safefs.Read(filepath.Join(FoldersIn(runDir).Dir, StatementsFile), MaxCall)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Statements
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("the run's statements report cannot be read: %w", err)
	}
	if err := ticket.CheckStatements(s.Items); err != nil {
		return nil, fmt.Errorf("the run's statements report cannot be read: %w", err)
	}
	return &s, nil
}

// writeOutcome records the outcome, replacing an earlier declaration: the
// last word of the session is the one the run command reads.
func (f Folders) writeOutcome(o Outcome) error {
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return replaceWhole(f.Dir, OutcomeFile, raw)
}

// keepFiling adds f to the run's filings file, its arguments cut to
// ticket.MaxFilingArgs runes, refusing one past ticket.MaxFilings: the
// record keeps no more, and the session is told so before it counts on it.
func (f Folders) keepFiling(filing ticket.RunFiling) error {
	kept, err := ReadFilings(filepath.Dir(f.Dir))
	if err != nil {
		return err
	}
	if len(kept) >= ticket.MaxFilings {
		return fmt.Errorf("the shadow run has kept %d filings, comments, and acknowledgements, as many as its record holds", ticket.MaxFilings)
	}
	raw, err := json.Marshal(append(kept, keptAs(filing)))
	if err != nil {
		return err
	}
	return replaceWhole(f.Dir, FilingsFile, raw)
}

// keptAs is filing as keepFiling keeps it, its arguments cut.
func keptAs(filing ticket.RunFiling) ticket.RunFiling {
	if runes := []rune(filing.Args); len(runes) > ticket.MaxFilingArgs {
		filing.Args = string(runes[:ticket.MaxFilingArgs]) + "..."
	}
	return filing
}

// ReadFilings returns what a shadow run's broker kept (keepFiling), none
// where it kept nothing. The run command calls it after the session; the
// file is the broker's own.
func ReadFilings(runDir string) ([]ticket.RunFiling, error) {
	raw, err := safefs.Read(filepath.Join(FoldersIn(runDir).Dir, FilingsFile), (ticket.MaxFilings+1)*(ticket.MaxFilingArgs*4+256))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var kept []ticket.RunFiling
	if err := json.Unmarshal(raw, &kept); err != nil || len(kept) > ticket.MaxFilings {
		return nil, fmt.Errorf("the shadow run's filings file cannot be read as at most %d filings (%v)", ticket.MaxFilings, err)
	}
	return kept, nil
}

// Summary is the last comment a shadow's Builder made on its own ticket:
// Text whole, Filing its place among the run's filings (keepFiling), and
// Digest the filing it was kept for there (FilingDigest). Refused, with no
// text, says instead that the last such comment was refused at the filings'
// count.
type Summary struct {
	Filing  int    `json:"filing"`
	Digest  string `json:"digest,omitempty"`
	Text    string `json:"text,omitempty"`
	Refused bool   `json:"refused,omitempty"`
}

// Of reports whether filings hold at s's place the very comment s was kept
// for: a place another filing took, the comment's own not kept, vouches for
// nothing.
func (s Summary) Of(filings []ticket.RunFiling) bool {
	return s.Filing >= 0 && s.Filing < len(filings) && filings[s.Filing].Tool == ToolTicketComment && FilingDigest(filings[s.Filing]) == s.Digest
}

// FilingDigest is a digest of filing as the filings file keeps it, its tool
// and its arguments; a tool's name holds no newline.
func FilingDigest(filing ticket.RunFiling) string {
	sum := sha256.Sum256([]byte(filing.Tool + "\n" + filing.Args))
	return hex.EncodeToString(sum[:])
}

// writeSummary keeps text, a comment of a shadow's Builder on its own ticket
// made by the call filing, whole in the summary file, replacing an earlier
// one, before the comment is kept among the filings: by the place it takes
// there and the filing kept at it (Summary.Of). Where keepFiling refuses the
// comment for the count, the file says the refusal instead, and no earlier
// comment stands for the last.
func (f Folders) writeSummary(text string, filing ticket.RunFiling) error {
	kept, err := ReadFilings(filepath.Dir(f.Dir))
	if err != nil {
		return err
	}
	s := Summary{Filing: len(kept), Digest: FilingDigest(keptAs(filing)), Text: text}
	if len(kept) >= ticket.MaxFilings {
		s = Summary{Filing: len(kept), Refused: true}
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return replaceWhole(f.Dir, SummaryFile, raw)
}

// ReadSummary returns the last comment a shadow's Builder made on its own
// ticket (writeSummary), nil where it made none. The run command calls it
// after the session; the file is the broker's own, read as a plain file
// within the bound a call's text has, escaped.
func ReadSummary(runDir string) (*Summary, error) {
	raw, err := safefs.Read(filepath.Join(FoldersIn(runDir).Dir, SummaryFile), 6*MaxCall+256)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Summary
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("the shadow run's summary file cannot be read: %w", err)
	}
	return &s, nil
}

// replaceWhole writes content to dir/name whole, replacing what is there.
// For the broker's own files in the bridge folder, which the session cannot
// write.
func replaceWhole(dir, name string, content []byte) error {
	tmp, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

// Reasons a Builder may declare: a spec-question for a living spec's
// statement the ticket changes or the work relies on that is wrong, unclear,
// or cannot be built, with the statement it questions.
const (
	ReasonBlockedByPolicy = "blocked-by-policy"
	ReasonNeedsDependency = "needs-dependency"
	ReasonCannotComplete  = "cannot-complete"
	ReasonSpecQuestion    = "spec-question"
)

// Reasons lists the reasons in the order the protocol names them, the one
// list ticket_update's description and schema are written from.
var Reasons = []string{ReasonBlockedByPolicy, ReasonNeedsDependency, ReasonCannotComplete, ReasonSpecQuestion}

// ReadOutcome returns the run's declared outcome, or nil when none was
// declared. The run command calls it; the file is the broker's own.
func ReadOutcome(runDir string) (*Outcome, error) {
	raw, err := os.ReadFile(filepath.Join(FoldersIn(runDir).Dir, OutcomeFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var o Outcome
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, fmt.Errorf("the run's outcome file cannot be read: %w", err)
	}
	return &o, nil
}
