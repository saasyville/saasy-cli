package credentials

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"filippo.io/age"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The folder's key for encryption at rest is a random age key of the hybrid
// kind, kept at the folder's top sealed under the passphrase by age's scrypt,
// keyFile, with its public half beside it in plain, pubFile. Both are there,
// or neither. Every fixed secret, and every sign-in's tokens of chatgpt/, is
// sealed to the public half, so that
// sealing a file needs it alone; a read needs the key. The caller opens the
// key (OpenKey) and hands it in (Folder.Key): nothing here asks for the
// passphrase.
const (
	keyFile    = "key.age"
	pubFile    = "key.pub"
	maxKeyFile = 16 << 10
	// MinPassphrase is the fewest characters a passphrase may have, and the
	// only rule it is held to beside its two answers.
	MinPassphrase = 15
)

// ageHeader is the line every file age seals begins with, which tells a
// sealed file from a plain one.
var ageHeader = []byte("age-encryption.org/v1\n")

// WorkFactor is scrypt's work factor the key is sealed under, 0 for age's
// own (2^18, about a second, which a key opened later spends too); a test
// lowers it, and nothing else sets it.
var WorkFactor int

// isSealed reports whether raw is a file age sealed, by its header line.
func isSealed(raw []byte) bool { return bytes.HasPrefix(raw, ageHeader) }

// sealedMax is the most a file holding at most max plain bytes may be once
// it is sealed to the hybrid key: its header, under two kibibytes, and the
// payload's nonce and a tag for each 64 KiB.
func sealedMax(max int64) int64 { return max + 4<<10 + 16*(max>>16+1) }

// Key is the folder's key, opened: what a read of a sealed file takes. It
// prints as its name alone.
type Key struct{ id *age.HybridIdentity }

func (*Key) String() string                  { return "[the credentials folder's key]" }
func (k *Key) GoString() string              { return k.String() }
func (k *Key) Format(s fmt.State, verb rune) { _, _ = io.WriteString(s, k.String()) }

// Encoded is the key in age's own text form (AGE-SECRET-KEY-PQ-1 and its
// Bech32), for the one way it leaves the process that opened it: the inherited
// pipe of a run the daemon starts, never a file, which outlives the run, or an
// environment, which every child of the run inherits.
func (k *Key) Encoded() string { return k.id.String() }

// DecodeKey reads a key in Encoded's form. Its refusal quotes nothing of
// the text.
func DecodeKey(text string) (*Key, error) {
	id, err := age.ParseHybridIdentity(text)
	if err != nil {
		return nil, errors.New("it is not a key of the hybrid kind in age's text form, as the credentials folder's key is")
	}
	return &Key{id: id}, nil
}

// ErrClosed is a sealed file read with no key; ErrWrongPassphrase a
// passphrase that does not open the key.
var (
	ErrClosed          = errors.New("the credentials folder is sealed, and closed: its key is opened with the passphrase, asked at a terminal")
	ErrWrongPassphrase = errors.New("the passphrase is wrong")
)

// HalfKeyError is a folder that holds one of its key's two files, Alone, and
// not the other, refused at every start (CheckStart). Encrypt and Decrypt
// cut short between the two leave key.pub alone, and finish when run again.
type HalfKeyError struct{ Dir, Alone string }

// Finishable says whether a turn run again finishes the folder: key.pub
// alone, which encrypt writes first and decrypt removes last.
func (e *HalfKeyError) Finishable() bool { return e.Alone == pubFile }

func (e *HalfKeyError) Error() string {
	at := func(name string) string { return written(filepath.Join(e.Dir, name)) }
	if e.Alone == pubFile {
		return fmt.Sprintf("the credentials folder %s holds %s, its key's public half, and not %s, the key sealed under the passphrase: `saasy credentials encrypt` or `saasy credentials decrypt` cut short between the two leaves it so, and that command run again finishes; otherwise the key is lost, and every file sealed to it with it", written(e.Dir), at(pubFile), at(keyFile))
	}
	return fmt.Sprintf("the credentials folder %s holds %s, the key sealed under the passphrase, and not %s, its public half, which saasy never leaves so: put %s back as it was (saasy mends nothing in the folder)", written(e.Dir), at(keyFile), at(pubFile), at(pubFile))
}

// Sealing is how the folder stands: Plain, with no key; Sealed, with both of
// its files; or Unfinished, with key.pub alone (HalfKeyError).
type Sealing int

const (
	Plain Sealing = iota
	Sealed
	Unfinished
)

// Sealing says how the folder stands; a folder not there is Plain, and one
// with key.age alone a *HalfKeyError.
func (f Folder) Sealing() (Sealing, error) {
	root, err := f.open()
	if errors.Is(err, fs.ErrNotExist) {
		return Plain, nil
	}
	if err != nil {
		return Plain, err
	}
	defer root.Close()
	pub, err := f.Steady().sealing(root)
	var half *HalfKeyError
	switch {
	case errors.As(err, &half) && half.Finishable():
		return Unfinished, nil
	case err != nil:
		return Plain, err
	case pub != nil:
		return Sealed, nil
	}
	return Plain, nil
}

// Steady is f as every command but encrypt and decrypt reads it.
func (f Folder) Steady() Folder { f.turning = steady; return f }

// turn is what Encrypt and Decrypt set while they work (Folder.turning): a
// read takes a plain file and a sealed one alike, key.pub alone is a folder
// with no key, and a write is plain while encryption is turned off and,
// while it is turned on, sealed once both key files are there, which Encrypt
// holds before its first write.
type turn int

const (
	steady turn = iota
	on
	off
)

// sealing is the folder's key's public half, opened at root, where it is
// sealed, and nil where it is plain; one key file without the other is a
// *HalfKeyError.
func (f Folder) sealing(root *os.Root) (*age.HybridRecipient, error) {
	_, aerr := root.Lstat(keyFile)
	_, perr := root.Lstat(pubFile)
	switch {
	case errors.Is(aerr, fs.ErrNotExist) && errors.Is(perr, fs.ErrNotExist):
		return nil, nil
	case errors.Is(perr, fs.ErrNotExist) && aerr == nil:
		return nil, &HalfKeyError{f.Dir, keyFile}
	case errors.Is(aerr, fs.ErrNotExist) && perr == nil && f.turning != steady:
		return nil, nil
	case errors.Is(aerr, fs.ErrNotExist) && perr == nil:
		return nil, &HalfKeyError{f.Dir, pubFile}
	case aerr != nil || perr != nil:
		return nil, errors.Join(aerr, perr)
	}
	raw, _, err := f.readIn(root, filepath.Join(f.Dir, pubFile), maxKeyFile)
	if err != nil {
		return nil, err
	}
	pub, err := age.ParseHybridRecipient(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, fmt.Errorf("the credentials folder's %s is not the public half of an age key of the hybrid kind (saasy mends nothing in the folder)", written(filepath.Join(f.Dir, pubFile)))
	}
	return pub, nil
}

// sealed is sealing with the folder opened for it.
func (f Folder) sealed() (*age.HybridRecipient, error) {
	root, err := f.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return f.sealing(root)
}

// readPlain is the one read of a secret, which may be sealed: the file of
// path's name in dir read (readIn) up to what max plain bytes are once
// sealed, and opened (unseal).
func (f Folder) readPlain(dir *os.Root, path string, max int64) ([]byte, fs.FileInfo, error) {
	pub, err := f.sealed()
	if errors.Is(err, fs.ErrNotExist) {
		// The folder or a key file not found while the folder's key is looked
		// at is never the file read not there, which Secret reads as none.
		return nil, nil, fmt.Errorf("whether the credentials folder %s is sealed cannot be told, so %s is not read: %s", written(f.Dir), written(path), written(err.Error()))
	}
	if err != nil {
		return nil, nil, err
	}
	raw, info, err := f.readIn(dir, path, sealedMax(max))
	if err != nil {
		return nil, nil, err
	}
	plain, err := f.unseal(pub != nil, path, raw, max)
	return plain, info, err
}

// unseal is raw, the text of the file at path, in plain, at most max bytes:
// opened with f.Key where it is sealed. A plain file in a sealed folder, and
// a sealed one in a plain folder, are refused, naming the commands, but while
// encryption is turned on or off; a sealed one with no key is ErrClosed.
func (f Folder) unseal(folderSealed bool, path string, raw []byte, max int64) ([]byte, error) {
	sealed := isSealed(raw)
	switch {
	case !sealed && folderSealed && f.turning == steady:
		return nil, fmt.Errorf("%s is not sealed, and the credentials folder %s is: `saasy credentials encrypt` seals it, and `saasy credentials decrypt` finishes turning encryption off", written(path), written(f.Dir))
	case sealed && !folderSealed && f.turning == steady:
		return nil, fmt.Errorf("%s is sealed, and the credentials folder %s holds no key to open it (%s and %s): put the folder's key back, then `saasy credentials decrypt` opens it, or `saasy credentials encrypt` seals the rest with it", written(path), written(f.Dir), keyFile, pubFile)
	case !sealed:
		if int64(len(raw)) > max {
			return nil, fmt.Errorf("%s is %d bytes, over the %d it may be", written(path), len(raw), max)
		}
		return raw, nil
	case f.Key == nil:
		return nil, fmt.Errorf("%s is sealed, and %w", written(path), ErrClosed)
	}
	r, err := age.Decrypt(bytes.NewReader(raw), f.Key.id)
	var plain []byte
	if err == nil {
		plain, err = io.ReadAll(io.LimitReader(r, max+1))
	}
	switch {
	case err != nil:
		clear(plain)
		return nil, sealError{fmt.Sprintf("%s cannot be opened with the credentials folder's key: it is not a file sealed to that key (saasy mends nothing in the folder)", written(path)), err}
	case int64(len(plain)) > max:
		clear(plain)
		return nil, fmt.Errorf("%s holds more than the %d bytes it may", written(path), max)
	}
	return plain, nil
}

// sealError is age's refusal of a file said in saasy's own words, which name
// the file and say nothing of what it holds: age's parser quotes the line it
// refuses, which a file made by hand can make a secret. errors.Is and
// errors.As still find age's error.
type sealError struct {
	text string
	err  error
}

func (e sealError) Error() string { return e.text }
func (e sealError) Unwrap() error { return e.err }

// sealFor is content as a write puts it in the folder: as it is where the
// folder is plain or encryption is being turned off; else sealed, to the
// opened key's own public half where the caller holds the key, a key.pub
// that is not that half refusing the write, and to key.pub where it does not.
func (f Folder) sealFor(content []byte) ([]byte, error) {
	if f.turning == off {
		return content, nil
	}
	pub, err := f.sealed()
	switch {
	case err != nil:
		return nil, err
	case pub == nil:
		return content, nil
	case f.Key != nil && pub.String() != f.Key.id.Recipient().String():
		return nil, fmt.Errorf("the credentials folder's %s is not the public half of the key that was opened, so nothing is sealed to it; saasy mends nothing in the folder: put back the %s that was written with the key", written(filepath.Join(f.Dir, pubFile)), pubFile)
	case f.Key != nil:
		return sealTo(f.Key.id.Recipient(), content)
	}
	return sealTo(pub, content)
}

// sealTo seals plain to r.
func sealTo(r age.Recipient, plain []byte) ([]byte, error) {
	var out bytes.Buffer
	w, err := age.Encrypt(&out, r)
	if err == nil {
		_, err = w.Write(plain)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("sealing: %w", err)
	}
	return out.Bytes(), nil
}

// sealKey is the key's file: the key sealed under pass by age's scrypt.
func sealKey(k *Key, pass []byte) ([]byte, error) {
	r, err := age.NewScryptRecipient(string(pass))
	if err != nil {
		return nil, err
	}
	if WorkFactor != 0 {
		r.SetWorkFactor(WorkFactor)
	}
	text := []byte(k.id.String() + "\n")
	defer clear(text)
	return sealTo(r, text)
}

// noCoreDumps turns core dumps off for the process, for good (RLIMIT_CORE
// 0, its hard limit too, which every child the process starts inherits); a
// test watches it.
var noCoreDumps = func() error { return syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{}) }

// coreDumpsOff is noCoreDumps, refused with what is then not done.
func coreDumpsOff(notDone string) error {
	if err := noCoreDumps(); err != nil {
		return fmt.Errorf("core dumps could not be turned off (%v), so %s", err, notDone)
	}
	return nil
}

// NoCoreDumps turns core dumps off for the process for good, as a command
// does before it asks for a passphrase (passphrase.Ask); OpenKey, Rekey, and
// a new key turn them off as well.
func NoCoreDumps() error { return coreDumpsOff("no passphrase is asked") }

// OpenKey opens the folder's key with pass, core dumps turned off first: the
// key file opened with age's scrypt, the key read from what it holds
// (age.ParseIdentities, age's CLI's way, which has no public call), saasy's
// buffer of that text cleared after, though age keeps copies of the key's
// text of its own, which no one can clear; and the key held to be the one
// whose public half is beside it. A wrong passphrase is ErrWrongPassphrase.
// The caller clears pass; age takes it as a string, a copy no one can clear.
func (f Folder) OpenKey(pass []byte) (*Key, error) {
	if err := coreDumpsOff("the credentials folder's key is not opened"); err != nil {
		return nil, err
	}
	root, err := f.open()
	if err != nil {
		return nil, writtenErr{err}
	}
	defer root.Close()
	pub, err := f.Steady().sealing(root)
	if err != nil {
		return nil, err
	}
	if pub == nil {
		return nil, fmt.Errorf("the credentials folder %s is not sealed: it has no key to open (`saasy credentials encrypt` makes one)", written(f.Dir))
	}
	raw, _, err := f.readIn(root, filepath.Join(f.Dir, keyFile), maxKeyFile)
	if err != nil {
		return nil, writtenErr{err}
	}
	id, err := age.NewScryptIdentity(string(pass))
	if err != nil {
		return nil, ErrWrongPassphrase
	}
	r, err := age.Decrypt(bytes.NewReader(raw), id)
	if errors.Is(err, age.ErrIncorrectIdentity) {
		return nil, ErrWrongPassphrase
	}
	buf := make([]byte, maxKeyFile+1)
	defer clear(buf)
	n := 0
	for err == nil && n < len(buf) {
		var m int
		m, err = r.Read(buf[n:])
		n += m
	}
	if errors.Is(err, io.EOF) && n <= maxKeyFile {
		err = nil
	}
	var ids []age.Identity
	if err == nil {
		ids, err = age.ParseIdentities(bytes.NewReader(buf[:n]))
	}
	if err != nil {
		return nil, sealError{fmt.Sprintf("the credentials folder's %s does not hold a key that can be read: it is not a key sealed under a passphrase as saasy writes one (saasy mends nothing in the folder)", written(filepath.Join(f.Dir, keyFile))), err}
	}
	key, ok := ids[0].(*age.HybridIdentity)
	switch {
	case !ok || len(ids) != 1:
		return nil, fmt.Errorf("the credentials folder's %s holds no one key of the hybrid kind", written(filepath.Join(f.Dir, keyFile)))
	case key.Recipient().String() != pub.String():
		return nil, fmt.Errorf("the credentials folder's %s is not the public half of the key %s holds, so what is sealed to it would not open; saasy mends nothing in the folder: put back the %s that was written with the key", written(filepath.Join(f.Dir, pubFile)), keyFile, pubFile)
	}
	return &Key{id: key}, nil
}

// Rekey seals the folder's key, opened (f.Key), under the new passphrase
// pass, core dumps off first and the folder's lock shared: the key file alone
// written again, by a temporary file, a sync, and a rename, every other file
// left as it was.
func (f Folder) Rekey(pass []byte) error {
	if f.Key == nil {
		return errors.New("the credentials folder's key is not open, so no passphrase is changed")
	}
	if err := coreDumpsOff("the key is not sealed under a new passphrase"); err != nil {
		return err
	}
	f, release, err := f.Share(context.Background())
	if err != nil {
		return err
	}
	defer release()
	root, err := f.open()
	if err != nil {
		return writtenErr{err}
	}
	defer root.Close()
	sealed, err := sealKey(f.Key, pass)
	if err == nil {
		err = writeIn(root, keyFile, sealed)
	}
	if err != nil {
		return writtenErr{fmt.Errorf("writing the credentials folder's key: %w", err)}
	}
	return nil
}

// Encrypt turns encryption at rest on, under the folder's lock alone (Alone,
// taken here where the caller holds it not), saasy's own leftovers cleared
// first (clearLeftovers), each said by say. With pass, a new key is made
// (newKey); with no pass, the folder is sealed already and the public half
// alone is used. Then every secret and every sign-in's tokens not sealed yet
// are sealed: a file added since, or a run cut short, is finished so.
func (f Folder) Encrypt(pass []byte, say func(string)) error {
	f.turning = on
	f, release, err := f.Alone()
	if err != nil {
		return err
	}
	defer release()
	root, err := f.open()
	if err != nil {
		return writtenErr{err}
	}
	defer root.Close()
	if err := f.clearLeftovers(root, say); err != nil {
		return err
	}
	pub, err := f.sealing(root)
	switch {
	case err != nil:
		return writtenErr{err}
	case pub != nil && pass != nil:
		return fmt.Errorf("the credentials folder %s is sealed already, and a new key would leave what is sealed to its own unopened: `saasy credentials encrypt --change-passphrase` changes the passphrase", written(f.Dir))
	case pass != nil:
		if err := f.newKey(root, pass); err != nil {
			return err
		}
	case pub == nil:
		return fmt.Errorf("the credentials folder %s has no key to seal to: `saasy credentials encrypt` makes one", written(f.Dir))
	}
	return f.turnSecrets(root)
}

// newKey makes the folder's key, core dumps off first, and writes its two
// files at the folder's top, each by a temporary file, a sync, and a rename,
// the public half first, so that a run cut short between them leaves key.pub
// alone, which a run again writes over. It is refused while a secret is
// sealed already, each named: sealed to a key that is not there, it would be
// passed over and left unopened beside the new one.
func (f Folder) newKey(root *os.Root, pass []byte) error {
	if sealed := f.sealedNow(root); len(sealed) > 0 {
		return fmt.Errorf("the credentials folder %s holds no key, and these are sealed already, to a key that is not there, which a new key would leave unopened: %s. Put the folder's %s and %s back, and `saasy credentials encrypt` seals the rest to it; or, with that key lost, remove each by hand, then write each secret again", written(f.Dir), strings.Join(sealed, ", "), keyFile, pubFile)
	}
	if err := coreDumpsOff("no key is made"); err != nil {
		return err
	}
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		return err
	}
	sealed, err := sealKey(&Key{id: id}, pass)
	if err == nil {
		err = writeIn(root, pubFile, []byte(id.Recipient().String()+"\n"))
	}
	if err == nil {
		err = writeIn(root, keyFile, sealed)
	}
	if err != nil {
		return writtenErr{fmt.Errorf("writing the credentials folder's key: %w", err)}
	}
	return nil
}

// sealedNow names each secret, and each sign-in's tokens, that is sealed.
func (f Folder) sealedNow(root *os.Root) []string {
	var sealed []string
	for _, kept := range f.keptAsSecrets() {
		if dir, names, err := kept.list(root); err == nil && dir != nil {
			for _, name := range names {
				path := filepath.Join(f.Dir, kept.sub, name)
				if raw, _, err := f.readIn(dir, path, sealedMax(kept.max)); err == nil && isSealed(raw) {
					sealed = append(sealed, written(path))
				}
			}
			dir.Close()
		}
	}
	return sealed
}

// keptAsSecret is a folder of the credentials folder whose files of the
// names list gives are kept as a secret is, sealed where the folder is: sub,
// the folder; max, the most a file holds in plain; and what, the file as a
// refusal names it.
type keptAsSecret struct {
	sub  string
	list func(*os.Root) (*os.Root, []string, error)
	max  int64
	what func(name string) string
}

// keptAsSecrets are secrets/, the fixed secrets, and chatgpt/'s tokens.
func (f Folder) keptAsSecrets() []keptAsSecret {
	return []keptAsSecret{
		{"secrets", f.secrets, maxSecret, func(name string) string { return "the secret " + name }},
		{chatgptDir, f.chatgptTokenNames, maxChatGPT, func(name string) string { return "the sign-in's tokens " + name }},
	}
}

// clearLeftovers is a turn's first work: saasy's own temporary files removed
// in secrets/, in chatgpt/, and, at the folder's top, the key files', so that
// no plain copy a turn or a write cut short staged outlives the next turn.
// Each removal is said in a line; nothing else in the folder is mended.
func (f Folder) clearLeftovers(root *os.Root, say func(string)) error {
	secret := func(of, _ string) string {
		if config.SecretNameRe.MatchString(of) {
			return "the staged copy of the secret " + of + " of a write that was cut short"
		}
		return ""
	}
	for _, sub := range []string{"secrets", chatgptDir} {
		what := secret
		if sub == chatgptDir {
			what = chatgptStaged
		}
		dir, err := f.dirIn(root, sub, false)
		switch {
		case err == nil:
			removeStaged(dir, filepath.Join(f.Dir, sub), say, what)
			dir.Close()
		case !errors.Is(err, fs.ErrNotExist):
			return writtenErr{err}
		}
	}
	removeStaged(root, f.Dir, say, func(of, _ string) string {
		if of == keyFile || of == pubFile {
			return "the staged " + of + " of a write of the folder's key that was cut short"
		}
		return ""
	})
	return nil
}

// Decrypt turns encryption at rest off, under the folder's lock alone (Alone,
// as Encrypt takes it), the folder's key opened (f.Key): saasy's own
// leftovers cleared first (clearLeftovers), each said by say, then every
// sealed secret and sign-in's tokens written plain, and only then the key's
// two files removed, the
// key first, so that a run cut short anywhere is finished by a run again.
func (f Folder) Decrypt(say func(string)) error {
	f.turning = off
	f, release, err := f.Alone()
	if err != nil {
		return err
	}
	defer release()
	root, err := f.open()
	if err != nil {
		return writtenErr{err}
	}
	defer root.Close()
	if err := f.clearLeftovers(root, say); err != nil {
		return err
	}
	if err := f.turnSecrets(root); err != nil {
		return err
	}
	for _, name := range []string{keyFile, pubFile} {
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return writtenErr{fmt.Errorf("every file of the credentials folder is plain, and its %s could not be removed: %w", name, err)}
		}
	}
	if d, err := root.Open("."); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// secrets opens secrets/ and names the files in it of a secret's name, in
// order; nil and none where it is not there. The caller closes it.
func (f Folder) secrets(root *os.Root) (*os.Root, []string, error) {
	return f.named(root, "secrets", config.SecretNameRe.MatchString)
}

// named opens the folder sub and names the files in it whose names keep
// takes, in order; nil and none where it is not there. The caller closes it.
func (f Folder) named(root *os.Root, sub string, keep func(string) bool) (*os.Root, []string, error) {
	dir, err := f.dirIn(root, sub, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, writtenErr{err}
	}
	file, err := dir.Open(".")
	var all []string
	if err == nil {
		all, err = file.Readdirnames(-1)
		file.Close()
	}
	if err != nil {
		dir.Close()
		return nil, nil, writtenErr{err}
	}
	var names []string
	for _, name := range all {
		if keep(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return dir, names, nil
}

// turnSecrets writes each fixed secret of secrets/, and each sign-in's
// tokens of chatgpt/, again by a temporary file, a sync, and a rename
// (writeIn): sealed while encryption is turned on, plain while it is turned
// off. One the turn has left so already is left as it is, and a file of no
// secret's or tokens' name is never read.
func (f Folder) turnSecrets(root *os.Root) error {
	for _, kept := range f.keptAsSecrets() {
		if err := f.turnIn(root, kept); err != nil {
			return err
		}
	}
	return nil
}

// turnIn is turnSecrets of the files kept as secrets of one folder.
func (f Folder) turnIn(root *os.Root, kept keptAsSecret) error {
	dir, names, err := kept.list(root)
	if err != nil || dir == nil {
		return err
	}
	defer dir.Close()
	for _, name := range names {
		path := filepath.Join(f.Dir, kept.sub, name)
		raw, _, err := f.readIn(dir, path, sealedMax(kept.max))
		if err == nil && isSealed(raw) == (f.turning == on) {
			continue
		}
		var plain, content []byte
		if err == nil {
			plain, err = f.unseal(true, path, raw, kept.max)
		}
		if err == nil {
			content, err = f.sealFor(plain)
		}
		if err == nil {
			err = writeIn(dir, name, content)
		}
		clear(plain)
		if err != nil {
			return writtenErr{fmt.Errorf("%s of the credentials folder: %w", kept.what(name), err)}
		}
	}
	return nil
}
