package credentials

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"filippo.io/age"
)

// testPass is the test's passphrase.
const testPass = "a passphrase of the test's own"

// sealable is testFolder made, scrypt's work lowered, with the secrets
// GH_TOKEN and OPENAI_API_KEY in it, both plain.
func sealable(t *testing.T) Folder {
	t.Helper()
	f, _ := testFolder(t)
	darwin = false
	was := WorkFactor
	WorkFactor = 10
	t.Cleanup(func() { WorkFactor = was })
	if err := f.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(f.Dir, "secrets", "GH_TOKEN"), "github-token-in-the-folder-0123\n")
	put(t, filepath.Join(f.Dir, "secrets", "OPENAI_API_KEY"), "openai-key-in-the-folder-0123\n")
	return f
}

// put writes a file of the folder's, 0600, with its folders.
func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// files are the folder's files, by path, each with what it holds.
func files(t *testing.T, f Folder) map[string]string {
	t.Helper()
	got := map[string]string{}
	_ = filepath.WalkDir(f.Dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			got[path] = string(read(t, path))
		}
		return err
	})
	return got
}

// The secrets sealed to a random key's public half and read back with the
// key the passphrase opens; the read refused with no key and the key with a
// wrong passphrase; a plain file in a sealed folder and a sealed one in a
// plain folder refused, naming the commands; a sealed file known by its
// header; one key file without the other, and a public half not the key's,
// refused; and run again, what was added sealed with the public half alone.
// The command's refusals are credentialscmd's test of this name.
func TestTheFolderIsSealedUnderAKeyThePassphraseOpens(t *testing.T) {
	f := sealable(t)
	openai, secret := filepath.Join(f.Dir, "secrets", "OPENAI_API_KEY"), filepath.Join(f.Dir, "secrets", "GH_TOKEN")
	if err := f.Encrypt([]byte(testPass), nil); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{openai, secret, filepath.Join(f.Dir, keyFile)} {
		if raw := read(t, path); !isSealed(raw) || mode(t, path) != 0o600 || strings.Contains(string(raw), "openai-key") || strings.Contains(string(raw), "github-token") {
			t.Errorf("%s is not sealed, or is %v", path, mode(t, path))
		}
	}
	if pub := read(t, filepath.Join(f.Dir, pubFile)); !strings.HasPrefix(string(pub), "age1pq1") || mode(t, filepath.Join(f.Dir, pubFile)) != 0o600 {
		t.Errorf("the public half: %.20q", pub)
	}
	if !strings.Contains(string(read(t, filepath.Join(f.Dir, keyFile))), "-> scrypt ") {
		t.Error("the key is not sealed under the passphrase by scrypt")
	}
	if sealing, err := f.Sealing(); sealing != Sealed || err != nil {
		t.Errorf("the folder is %v: %v", sealing, err)
	}
	// No key, a wrong passphrase, then the right one.
	if _, _, err := f.Secret("OPENAI_API_KEY"); !errors.Is(err, ErrClosed) || !strings.Contains(err.Error(), openai+" is sealed") {
		t.Errorf("a secret read with no key: %v", err)
	}
	if _, _, err := f.Secret("GH_TOKEN"); !errors.Is(err, ErrClosed) {
		t.Errorf("a secret read with no key: %v", err)
	}
	if _, err := f.OpenKey([]byte("not the passphrase at all")); !errors.Is(err, ErrWrongPassphrase) || err.Error() != "the passphrase is wrong" {
		t.Errorf("a wrong passphrase: %v", err)
	}
	key, err := f.OpenKey([]byte(testPass))
	if err != nil {
		t.Fatal(err)
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &limit); err != nil || limit.Cur != 0 || limit.Max != 0 {
		t.Errorf("core dumps once the key is opened: %+v, %v", limit, err)
	}
	if said := fmt.Sprintf("%v %+v %#v %s", key, *key, key, []*Key{key}); strings.Contains(said, "AGE-SECRET-KEY") {
		t.Errorf("the key prints: %s", said)
	}
	f.Key = key
	if value, found, err := f.Secret("OPENAI_API_KEY"); value != "openai-key-in-the-folder-0123" || !found || err != nil {
		t.Errorf("the secret read back: %v, %v", found, err)
	}
	if value, found, err := f.Secret("GH_TOKEN"); value != "github-token-in-the-folder-0123" || !found || err != nil {
		t.Errorf("the secret read back: %v, %v", found, err)
	}

	// A plain file in the sealed folder, and a sealed one in a plain folder.
	put(t, filepath.Join(f.Dir, "secrets", "GITLAB_TOKEN"), "gitlab-token-added-plain-0123")
	_, _, err = f.Secret("GITLAB_TOKEN")
	wantErr(t, err, "GITLAB_TOKEN is not sealed", "`saasy credentials encrypt` seals it", "`saasy credentials decrypt` finishes")
	plain := Folder{Dir: filepath.Join(filepath.Dir(f.Dir), "plain"), Key: key}
	put(t, filepath.Join(plain.Dir, "secrets", "GH_TOKEN"), string(read(t, secret)))
	_, _, err = plain.Secret("GH_TOKEN")
	wantErr(t, err, "is sealed, and the credentials folder "+plain.Dir+" holds no key", "`saasy credentials decrypt`", "`saasy credentials encrypt`")
	// Known by its header: age's first line is a sealed file, whatever
	// follows, and what follows is in no refusal, though age's own error
	// quotes it; one sealed to another key is age's refusal still.
	const marker = "a-marker-of-the-file-0123"
	put(t, filepath.Join(f.Dir, "secrets", "GITLAB_TOKEN"), "age-encryption.org/v1\n"+marker+"\n")
	_, _, err = f.Secret("GITLAB_TOKEN")
	wantErr(t, err, "cannot be opened with the credentials folder's key", "is not a file sealed to that key")
	if strings.Contains(err.Error(), marker) {
		t.Errorf("a refusal quotes the file: %v", err)
	}
	other, _ := age.GenerateHybridIdentity()
	elsewhere, _ := sealTo(other.Recipient(), []byte("gitlab-token-sealed-elsewhere"))
	put(t, filepath.Join(f.Dir, "secrets", "GITLAB_TOKEN"), string(elsewhere))
	if _, _, err = f.Secret("GITLAB_TOKEN"); !errors.Is(err, age.ErrIncorrectIdentity) {
		t.Errorf("a file sealed to another key: %v", err)
	}
	if isSealed([]byte("age-encryption.org/v2\n")) || isSealed([]byte(" age-encryption.org/v1\n")) {
		t.Error("a file is taken for sealed by less than age's first line")
	}

	// Run again: what was added sealed with the public half alone.
	put(t, filepath.Join(f.Dir, "secrets", "GITLAB_TOKEN"), "gitlab-token-added-plain-0123")
	if err := (Folder{Dir: f.Dir}).Encrypt(nil, nil); err != nil {
		t.Fatal(err)
	}
	if value, _, err := f.Secret("GITLAB_TOKEN"); value != "gitlab-token-added-plain-0123" || err != nil || !isSealed(read(t, filepath.Join(f.Dir, "secrets", "GITLAB_TOKEN"))) {
		t.Errorf("a secret added since: %v", err)
	}

	// Both key files gone, and files sealed: a new key refused, each sealed
	// one named, and none made.
	for _, name := range []string{keyFile, pubFile} {
		if err := os.Rename(filepath.Join(f.Dir, name), filepath.Join(f.Dir, name+".away")); err != nil {
			t.Fatal(err)
		}
	}
	wantErr(t, f.Encrypt([]byte(testPass), nil), "holds no key, and these are sealed already", openai, secret, "remove each by hand")
	for _, name := range []string{keyFile, pubFile} {
		if _, err := os.Lstat(filepath.Join(f.Dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a refused new key wrote %s: %v", name, err)
		}
		if err := os.Rename(filepath.Join(f.Dir, name+".away"), filepath.Join(f.Dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	// One key file without the other, at every start; and a public half not
	// the key's, refused at the key's open and at a write with the key held.
	home := filepath.Join(filepath.Dir(f.Dir), "home")
	for _, gone := range []string{pubFile, keyFile} {
		if err := os.Rename(filepath.Join(f.Dir, gone), filepath.Join(f.Dir, gone+".away")); err != nil {
			t.Fatal(err)
		}
		err := f.CheckStart(t.Context(), home, nil)
		wantErr(t, err, filepath.Join(f.Dir, keyFile), filepath.Join(f.Dir, pubFile))
		var half *HalfKeyError
		if !errors.As(err, &half) || half.Finishable() != (gone == keyFile) {
			t.Errorf("%s gone: %v", gone, err)
		}
		if err := os.Rename(filepath.Join(f.Dir, gone+".away"), filepath.Join(f.Dir, gone)); err != nil {
			t.Fatal(err)
		}
	}
	put(t, filepath.Join(f.Dir, pubFile), other.Recipient().String()+"\n")
	_, err = f.OpenKey([]byte(testPass))
	wantErr(t, err, pubFile+" is not the public half of the key", "would not open")
	added := filepath.Join(f.Dir, "secrets", "GITLAB_TOKEN")
	put(t, added, "gitlab-token-added-plain-0123")
	wantErr(t, f.Encrypt(nil, nil), pubFile+" is not the public half of the key that was opened", "nothing is sealed to it")
	if string(read(t, added)) != "gitlab-token-added-plain-0123" {
		t.Error("a write sealed to a public half not the key's")
	}
	// The key file made by hand: its text is in no refusal.
	put(t, filepath.Join(f.Dir, keyFile), "age-encryption.org/v1\n"+marker+"\n")
	if _, err := f.OpenKey([]byte(testPass)); err == nil || strings.Contains(err.Error(), marker) {
		t.Errorf("a key file made by hand: %v", err)
	}
}

// Encrypt cut short and run again, asking nothing; the passphrase changed by
// the key file alone, every other file byte for byte as it was; decrypt cut
// short and run again, every file plain after and no key file; and a folder
// that holds key.pub alone, as a turn cut short between the key's two files
// leaves it, finished by either.
func TestEncryptionIsTurnedOnAndOff(t *testing.T) {
	f := sealable(t)
	secret, gitlab := filepath.Join(f.Dir, "secrets", "GH_TOKEN"), filepath.Join(f.Dir, "secrets", "GITLAB_TOKEN")
	put(t, gitlab, "gitlab-token-in-the-folder-0123")
	// Cut short at a secret that cannot be read.
	chmod(t, gitlab, 0)
	wantErr(t, f.Encrypt([]byte(testPass), nil), "GITLAB_TOKEN")
	chmod(t, gitlab, 0o600)
	if !isSealed(read(t, secret)) || isSealed(read(t, gitlab)) {
		t.Fatal("encrypt was not cut short where it was meant to be")
	}
	if err := f.Encrypt(nil, nil); err != nil || !isSealed(read(t, gitlab)) {
		t.Fatalf("encrypt run again: %v", err)
	}

	// Decrypt cut short after its staged plain copies were synced and before
	// their renames, then encrypt run again: no plain copy is left, each
	// removal said, the key's own at the top among them.
	left := []string{
		filepath.Join(f.Dir, "secrets", ".GH_TOKEN.tmp-0123456789abcdef"),
		filepath.Join(f.Dir, ".key.pub.tmp-0123456789abcdef"),
	}
	for _, path := range left {
		put(t, path, "github-token-in-the-folder-0123")
	}
	var said []string
	if err := f.Encrypt(nil, func(s string) { said = append(said, s) }); err != nil {
		t.Fatal(err)
	}
	for _, path := range left {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) || !slices.ContainsFunc(said, func(s string) bool { return strings.HasPrefix(s, "removed "+path+", ") }) {
			t.Errorf("%s is left, or its removal not said: %v\n%q", path, err, said)
		}
	}
	if len(said) != len(left) || !isSealed(read(t, secret)) {
		t.Errorf("a turn's clearing: %q", said)
	}

	// The folder's lock: a turn refused while another holds it alone, or a
	// command, serve's as long as it runs, holds it shared; a passphrase
	// change beside a share.
	_, release, err := f.Alone()
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, f.Encrypt(nil, nil), "is in use")
	release()
	_, release, err = f.Share(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, f.Encrypt(nil, nil), "is in use", "saasy serve")
	wantErr(t, f.Decrypt(nil), "is in use")
	opened := f
	if opened.Key, err = f.OpenKey([]byte(testPass)); err != nil {
		t.Fatal(err)
	}
	if err := opened.Rekey([]byte(testPass)); err != nil {
		t.Errorf("a passphrase change beside a share: %v", err)
	}
	release()

	// A new passphrase: the key file alone written again.
	was := files(t, f)
	if f.Key, _ = f.OpenKey([]byte(testPass)); f.Key == nil {
		t.Fatal("the key does not open")
	}
	if err := f.Rekey([]byte("the new passphrase of the test")); err != nil {
		t.Fatal(err)
	}
	now := files(t, f)
	for path, content := range was {
		if changed := now[path] != content; changed != (path == filepath.Join(f.Dir, keyFile)) {
			t.Errorf("%s changed %v with the passphrase", path, changed)
		}
	}
	if len(now) != len(was) {
		t.Errorf("the folder holds %d files, and held %d", len(now), len(was))
	}
	if _, err := f.OpenKey([]byte(testPass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("the old passphrase: %v", err)
	}
	if f.Key, _ = f.OpenKey([]byte("the new passphrase of the test")); f.Key == nil {
		t.Fatal("the new passphrase does not open the key")
	}

	// Decrypt, cut short at a secret, then run again.
	chmod(t, gitlab, 0)
	wantErr(t, f.Decrypt(nil), "GITLAB_TOKEN")
	chmod(t, gitlab, 0o600)
	if isSealed(read(t, secret)) || !isSealed(read(t, gitlab)) {
		t.Fatal("decrypt was not cut short where it was meant to be")
	}
	if sealing, _ := f.Sealing(); sealing != Sealed {
		t.Errorf("a decrypt cut short removed the key: %v", sealing)
	}
	if err := f.Decrypt(nil); err != nil {
		t.Fatal(err)
	}
	for path, content := range files(t, f) {
		if isSealed([]byte(content)) || slices.Contains([]string{keyFile, pubFile}, filepath.Base(path)) {
			t.Errorf("after decrypt %s is sealed, or a key file", path)
		}
	}
	plain := Folder{Dir: f.Dir}
	if value, _, err := plain.Secret("GH_TOKEN"); err != nil || value != "github-token-in-the-folder-0123" {
		t.Errorf("the secret after decrypt: %v", err)
	}

	// key.pub alone, as either turn cut short between the key's two files
	// leaves it, nothing sealed: decrypt run again removes it, and encrypt
	// run again makes a new key over it.
	other, _ := age.GenerateHybridIdentity()
	for _, c := range []struct {
		finish func() error
		then   Sealing
	}{
		{func() error { return plain.Decrypt(nil) }, Plain},
		{func() error { return plain.Encrypt([]byte(testPass), nil) }, Sealed},
	} {
		put(t, filepath.Join(f.Dir, pubFile), other.Recipient().String()+"\n")
		if sealing, err := plain.Sealing(); sealing != Unfinished || err != nil {
			t.Errorf("key.pub alone: %v, %v", sealing, err)
		}
		if err := c.finish(); err != nil {
			t.Fatal(err)
		}
		if sealing, err := plain.Sealing(); sealing != c.then || err != nil {
			t.Errorf("finished over key.pub alone: %v, %v", sealing, err)
		}
	}
	if plain.Key, _ = plain.OpenKey([]byte(testPass)); plain.Key == nil || !isSealed(read(t, secret)) {
		t.Fatal("the new key made over key.pub alone does not open, or sealed nothing")
	}
	if value, _, err := plain.Secret("GH_TOKEN"); err != nil || value != "github-token-in-the-folder-0123" {
		t.Errorf("the secret sealed over key.pub alone: %v", err)
	}
	wantErr(t, plain.Encrypt([]byte(testPass), nil), "is sealed already")
}

// A turn reads secrets/ and chatgpt/ alone: what else is in it, a logins/ folder with
// a login's store and a staged copy of one, and a codex/ folder, is held to
// the folder's rules and nothing more, and neither turn reads, seals, opens,
// or removes any of it, nor makes a logins/ folder.
func TestATurnSealsAndOpensTheSecretsAlone(t *testing.T) {
	f := sealable(t)
	others := map[string]string{
		filepath.Join(f.Dir, "logins", "codex", "plan", "auth.json"):                       `{"auth_mode": "chatgpt"}`,
		filepath.Join(f.Dir, "logins", "codex", "plan", ".auth.json.tmp-0123456789abcdef"): `{"auth_mode": "chatgpt"}`,
		filepath.Join(f.Dir, "codex", "plan", "auth.json"):                                 "not a login at all",
	}
	for path, content := range others {
		put(t, path, content)
	}
	if there, err := f.Check(); !there || err != nil {
		t.Fatalf("a folder holding more than its secrets: %v", err)
	}
	var said []string
	say := func(s string) { said = append(said, s) }
	if err := f.Encrypt([]byte(testPass), say); err != nil {
		t.Fatal(err)
	}
	key, err := f.OpenKey([]byte(testPass))
	if err != nil {
		t.Fatal(err)
	}
	f.Key = key
	if err := f.Decrypt(say); err != nil {
		t.Fatal(err)
	}
	for path, content := range others {
		if _, err := os.Lstat(path); err != nil || string(read(t, path)) != content {
			t.Errorf("a turn changed %s: %v", path, err)
		}
	}
	for path := range files(t, f) {
		if _, kept := others[path]; !kept && filepath.Dir(path) != filepath.Join(f.Dir, "secrets") && path != filepath.Join(f.Dir, folderLock) {
			t.Errorf("a turn left %s", path)
		}
	}
	if len(said) != 0 {
		t.Errorf("a turn said: %q", said)
	}
	plain, _ := testFolder(t)
	if err := plain.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(plain.Dir, "secrets", "GH_TOKEN"), "github-token-in-the-folder-0123\n")
	if err := plain.Encrypt([]byte(testPass), say); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(plain.Dir, "logins")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a turn made logins/: %v", err)
	}
}

// Core dumps turned off before anything of a key is opened, made, or sealed
// again, and none of it done where they cannot be; that the real call turns
// them off is held by TestTheFolderIsSealedUnderAKeyThePassphraseOpens, and
// that a prompt turns them off before it asks by passphrase's test of this
// name. Who asks is the test of this name in run, daemon, and credentialscmd.
func TestOnlyAReadAsksForThePassphrase(t *testing.T) {
	f, plain := sealable(t), sealable(t)
	if err := f.Encrypt([]byte(testPass), nil); err != nil {
		t.Fatal(err)
	}
	key, err := f.OpenKey([]byte(testPass))
	if err != nil {
		t.Fatal(err)
	}
	was := noCoreDumps
	t.Cleanup(func() { noCoreDumps = was })
	turnedOff := 0
	noCoreDumps = func() error { turnedOff++; return errors.New("refused") }
	for _, folder := range []Folder{{Dir: filepath.Join(t.TempDir(), "none")}, f} {
		_, err := folder.OpenKey([]byte(testPass))
		wantErr(t, err, "core dumps could not be turned off", "so the credentials folder's key is not opened")
	}
	f.Key = key
	sealedKey := read(t, filepath.Join(f.Dir, keyFile))
	wantErr(t, f.Rekey([]byte("a new passphrase of the test")), "core dumps could not be turned off", "so the key is not sealed under a new passphrase")
	wantErr(t, plain.Encrypt([]byte(testPass), nil), "core dumps could not be turned off", "so no key is made")
	if _, err := os.Lstat(filepath.Join(plain.Dir, pubFile)); !errors.Is(err, fs.ErrNotExist) || string(read(t, filepath.Join(f.Dir, keyFile))) != string(sealedKey) || turnedOff != 4 {
		t.Errorf("a key made or sealed again with core dumps on (%d asked): %v", turnedOff, err)
	}
}
