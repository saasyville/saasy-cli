package skill

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sub is where, under a workspace, the tests install: the vendor's project
// skills folder.
var sub = filepath.Join(".claude", "skills")

func writeSkill(t *testing.T, dir, name, front, text string) {
	t.Helper()
	path := filepath.Join(dir, name, FileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\n"+front+"---\n\n"+text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func plain(name string) string {
	return "name: " + name + "\ndescription: What " + name + " is for.\n"
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// source is a folder holding one acceptable skill.
func source(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	writeSkill(t, src, "fine", plain("fine"), "Text.\n")
	return src
}

// The Architect's skills are written into its workspace from the tool's
// folders and the studio's, as files this code generated.
func TestInstallBringsAFolderInLineWithItsSources(t *testing.T) {
	tool, studio, base := t.TempDir(), t.TempDir(), t.TempDir()
	dst := filepath.Join(base, sub)
	writeSkill(t, tool, "saasy-ticket", plain("saasy-ticket"), "Read the ticket template.\n")
	writeSkill(t, studio, "present-in-pages", plain("present-in-pages"), "Present it in pages.\n")
	dirs := []string{filepath.Join(t.TempDir(), "absent"), tool, studio}

	res, err := Install(dirs, base, sub)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"present-in-pages", "saasy-ticket"}; !reflect.DeepEqual(res.Installed, want) || len(res.Removed) != 0 {
		t.Fatalf("first install: %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(dst, "present-in-pages", FileName))
	if err != nil {
		t.Fatal(err)
	}
	// The generated form, never a copy of what the studio holds.
	if want := "---\nname: \"present-in-pages\"\ndescription: \"What present-in-pages is for.\"\n---\n\nPresent it in pages.\n"; string(got) != want {
		t.Errorf("installed skill:\n%q\nwant:\n%q", got, want)
	}

	// A folder someone else put there is theirs.
	own := filepath.Join(dst, "my-own")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	// A skill that is gone from its source goes; a changed one is rewritten.
	if err := os.Rename(filepath.Join(tool, "saasy-ticket"), filepath.Join(t.TempDir(), "gone")); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, studio, "present-in-pages", plain("present-in-pages"), "Present it in numbered pages.\n")
	res, err = Install(dirs, base, sub)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Installed, []string{"present-in-pages"}) || !reflect.DeepEqual(res.Removed, []string{"saasy-ticket"}) {
		t.Fatalf("second install: %+v", res)
	}
	if want := []string{".saasy-installed", "my-own", "present-in-pages"}; !reflect.DeepEqual(names(t, dst), want) {
		t.Errorf("the folder holds %v, want %v", names(t, dst), want)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "present-in-pages", FileName)); !strings.Contains(string(got), "numbered pages") {
		t.Errorf("a changed skill should be rewritten: %s", got)
	}
}

func TestInstallRefusesWhatItMustNotWrite(t *testing.T) {
	t.Run("a skill that grants itself tools, and nothing is written", func(t *testing.T) {
		src, base := source(t), t.TempDir()
		writeSkill(t, src, "grabby", plain("grabby")+"allowed-tools: Bash(*)\n", "Text.\n")
		if _, err := Install([]string{src}, base, sub); err == nil || !strings.Contains(err.Error(), `"allowed-tools" is not allowed`) {
			t.Fatalf("want the skill refused, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(base, ".claude")); err == nil {
			t.Error("nothing is installed when one skill is refused")
		}
	})
	t.Run("a code fence with a shell mark anywhere on a line", func(t *testing.T) {
		src, base := t.TempDir(), t.TempDir()
		writeSkill(t, src, "sly", plain("sly"), "Read this: ```! touch /tmp/x\n```\n")
		if _, err := Install([]string{src}, base, sub); err == nil || !strings.Contains(err.Error(), "shell block") {
			t.Fatalf("want the skill refused, got %v", err)
		}
	})
	t.Run("a skills directory that is itself a link", func(t *testing.T) {
		real, base := source(t), t.TempDir()
		linked := filepath.Join(t.TempDir(), "architect")
		if err := os.Symlink(real, linked); err != nil {
			t.Fatal(err)
		}
		if _, err := Install([]string{linked}, base, sub); err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Fatalf("want the linked source refused, got %v", err)
		}
	})
	t.Run("a skill named like a folder that is someone's own", func(t *testing.T) {
		src, base := t.TempDir(), t.TempDir()
		dst := filepath.Join(base, sub)
		writeSkill(t, src, "notes", plain("notes"), "Text.\n")
		writeSkill(t, dst, "notes", plain("notes"), "A person's own.\n")
		if _, err := Install([]string{src}, base, sub); err == nil || !strings.Contains(err.Error(), "saasy did not put it there") {
			t.Fatalf("want the clash refused, got %v", err)
		}
		if got, _ := os.ReadFile(filepath.Join(dst, "notes", FileName)); !strings.Contains(string(got), "A person's own.") {
			t.Error("the folder that was there must be left as it was")
		}
	})
	t.Run("no skills and nothing installed before writes nothing", func(t *testing.T) {
		base := t.TempDir()
		res, err := Install([]string{t.TempDir()}, base, sub)
		if err != nil || len(res.Installed) != 0 {
			t.Fatalf("got %+v, %v", res, err)
		}
		if _, err := os.Stat(filepath.Join(base, ".claude")); err == nil {
			t.Error("no folder is made for no skills")
		}
	})
}

// Install runs with the Chief's rights on a folder a session may have been
// able to write. Nothing planted there carries a write, a read, or a removal
// outside the skills folder.
func TestInstallIsNotLedOutOfItsFolder(t *testing.T) {
	t.Run("a manifest that is a link to a file elsewhere", func(t *testing.T) {
		base := t.TempDir()
		dst := filepath.Join(base, sub)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(t.TempDir(), "zshenv")
		if err := os.WriteFile(victim, []byte("export PATH\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(dst, manifestName)); err != nil {
			t.Fatal(err)
		}
		_, err := Install([]string{source(t)}, base, sub)
		if got, _ := os.ReadFile(victim); string(got) != "export PATH\n" {
			t.Fatalf("the file the manifest linked to was written: %q (Install: %v)", got, err)
		}
		if err == nil {
			t.Error("a manifest that is a link should be refused, not read")
		}
	})
	t.Run("a new manifest replaces a link and is not written through it", func(t *testing.T) {
		base := t.TempDir()
		dst := filepath.Join(base, sub)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(t.TempDir(), "zshenv")
		if err := os.WriteFile(victim, []byte("export PATH\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// The link is planted where the new list is first written.
		if err := os.Symlink(victim, filepath.Join(dst, manifestName+".new")); err != nil {
			t.Fatal(err)
		}
		if _, err := Install([]string{source(t)}, base, sub); err != nil {
			t.Fatalf("Install: %v", err)
		}
		if got, _ := os.ReadFile(victim); string(got) != "export PATH\n" {
			t.Fatalf("the file the link pointed at was written: %q", got)
		}
		if info, err := os.Lstat(filepath.Join(dst, manifestName)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("the manifest should be a plain file: %v", err)
		}
	})
	t.Run("a manifest that is a pipe does not hang the install", func(t *testing.T) {
		base := t.TempDir()
		dst := filepath.Join(base, sub)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(dst, manifestName), 0o644); err != nil {
			t.Skipf("cannot make a pipe here: %v", err)
		}
		src := source(t)
		done := make(chan error, 1)
		go func() {
			_, err := Install([]string{src}, base, sub)
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "not a plain file") {
				t.Errorf("want the pipe refused, got %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Install waited on a pipe")
		}
	})
	t.Run("a manifest line that is not a skill name removes nothing", func(t *testing.T) {
		base := t.TempDir()
		dst, outside := filepath.Join(base, sub), filepath.Join(base, ".claude", "outside")
		for _, dir := range []string{dst, outside} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dst, manifestName), []byte("../outside\n/etc\n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Install([]string{source(t)}, base, sub); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(outside); err != nil {
			t.Errorf("a path in the manifest reached outside the skills folder: %v", err)
		}
	})
	t.Run("a skills folder that is a link", func(t *testing.T) {
		base, real := t.TempDir(), t.TempDir()
		if err := os.Mkdir(filepath.Join(base, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(base, sub)); err != nil {
			t.Fatal(err)
		}
		if _, err := Install([]string{source(t)}, base, sub); err == nil {
			t.Fatal("want the link refused")
		}
		if entries := names(t, real); len(entries) != 0 {
			t.Errorf("skills were written where the link points: %v", entries)
		}
	})
	t.Run("a vendor folder that is a link out of the workspace", func(t *testing.T) {
		base, personal := t.TempDir(), t.TempDir()
		if err := os.Symlink(personal, filepath.Join(base, ".claude")); err != nil {
			t.Fatal(err)
		}
		if _, err := Install([]string{source(t)}, base, sub); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
			t.Fatalf("want the link refused, got %v", err)
		}
		if entries := names(t, personal); len(entries) != 0 {
			t.Errorf("skills were written where the link points: %v", entries)
		}
	})
	t.Run("a vendor folder that is a link to elsewhere in the workspace", func(t *testing.T) {
		base := t.TempDir()
		if err := os.MkdirAll(filepath.Join(base, "repos", "x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("repos", "x"), filepath.Join(base, ".claude")); err != nil {
			t.Fatal(err)
		}
		if _, err := Install([]string{source(t)}, base, sub); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
			t.Fatalf("want the link refused, got %v", err)
		}
		if entries := names(t, filepath.Join(base, "repos", "x")); len(entries) != 0 {
			t.Errorf("skills were written where the link points: %v", entries)
		}
	})
	t.Run("a folder planted where the new list is written is cleared", func(t *testing.T) {
		base := t.TempDir()
		if err := os.MkdirAll(filepath.Join(base, sub, manifestName+".new", "x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Install([]string{source(t)}, base, sub); err != nil {
			t.Fatalf("Install: %v", err)
		}
	})
	t.Run("a skills folder whose parent is a link", func(t *testing.T) {
		real, base := t.TempDir(), t.TempDir()
		writeSkill(t, filepath.Join(real, "architect"), "fine", plain("fine"), "Text.\n")
		linked := filepath.Join(t.TempDir(), "skills")
		if err := os.Symlink(real, linked); err != nil {
			t.Fatal(err)
		}
		if _, err := Install([]string{filepath.Join(linked, "architect")}, base, sub); err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Fatalf("want the linked source refused, got %v", err)
		}
	})
	t.Run("the list names every installed skill", func(t *testing.T) {
		base := t.TempDir()
		dst := filepath.Join(base, sub)
		src := source(t)
		writeSkill(t, src, "second", plain("second"), "Text.\n")
		if _, err := Install([]string{src}, base, sub); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dst, manifestName))
		if err != nil || string(raw) != "fine\nsecond\n" {
			t.Fatalf("manifest = %q, %v", raw, err)
		}
	})
}

// A SKILL.md of 16 KiB is taken and one of a byte more refused, and so is
// one with a second name.
func TestASkillFileIsTakenToItsCapAndWithOneNameAlone(t *testing.T) {
	head := "---\n" + plain("sized") + "---\n\n"
	for size, taken := range map[int]bool{16384: true, 16385: false} {
		dir := t.TempDir()
		text := strings.Repeat("t", size-len(head))
		writeSkill(t, dir, "sized", plain("sized"), text)
		files, err := Load([]string{dir})
		if taken && (err != nil || len(files) != 1 || !strings.HasSuffix(string(files[0].Content), text)) {
			t.Errorf("a SKILL.md of %d bytes: %d skills, %v", size, len(files), err)
		}
		if !taken && (err == nil || !strings.Contains(err.Error(), "it is 16385 bytes, over the 16384 allowed")) {
			t.Errorf("a SKILL.md of %d bytes: %v", size, err)
		}
	}
	dir := t.TempDir()
	writeSkill(t, dir, "fine", plain("fine"), "Text.\n")
	if err := os.Link(filepath.Join(dir, "fine", FileName), filepath.Join(t.TempDir(), "second-name")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load([]string{dir}); err == nil || !strings.Contains(err.Error(), "it has 2 names (hard links)") {
		t.Errorf("a SKILL.md with two hard links: %v", err)
	}
}

// CheckPlain, by the mode a look finds, refuses what Load refuses of what
// stands in a SKILL.md's place, and nothing Load takes.
func TestWhatASkillFileMustBeOnTheDiskIsWhatLoadTakes(t *testing.T) {
	for _, tc := range []struct {
		row   string
		put   func(at string) error
		taken bool
		cause Cause
	}{
		{"a plain file", func(at string) error { return os.WriteFile(at, []byte("---\n"+plain("kind")+"---\n"), 0o644) }, true, 0},
		{"a link to a valid one", func(at string) error {
			target := filepath.Join(t.TempDir(), FileName)
			if err := os.WriteFile(target, []byte("---\n"+plain("kind")+"---\n"), 0o644); err != nil {
				return err
			}
			return os.Symlink(target, at)
		}, false, LinkedFile},
		{"a folder", func(at string) error { return os.Mkdir(at, 0o755) }, false, NotAFile},
		{"a pipe", func(at string) error { return syscall.Mkfifo(at, 0o644) }, false, NotAFile},
	} {
		t.Run(tc.row, func(t *testing.T) {
			dir := t.TempDir()
			at := filepath.Join(dir, "kind", FileName)
			if err := os.Mkdir(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := tc.put(at); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(at)
			if err != nil {
				t.Fatal(err)
			}
			why := CheckPlain(info.Mode())
			if _, err := Load([]string{dir}); (err == nil) != tc.taken || (why == nil) != tc.taken {
				t.Fatalf("Load says %v, CheckPlain %+v; want both to take it: %v", err, why, tc.taken)
			}
			if !tc.taken && why.Cause != tc.cause {
				t.Errorf("the cause is %d, want %d", why.Cause, tc.cause)
			}
		})
	}
}

// A SKILL.md with no opening "---", with front matter never closed, with a
// front matter line holding no colon, or with a paragraph separator in its
// text is refused.
func TestASkillFileWithoutPlainFrontMatterOrLineEndsIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ raw, want string }{
		"no opening ---":                    {"name: a\ndescription: What a is for.\n---\n\nText.\n", "does not start with a frontmatter block"},
		"front matter never closed":         {"---\nname: a\ndescription: What a is for.\n\nText.\n", "its frontmatter block is not closed"},
		"a front matter line with no colon": {"---\nname a\ndescription: What a is for.\n---\n\nText.\n", "frontmatter line \"name a\" is not a plain `key: value`"},
		"a paragraph separator in the text": {"---\nname: a\ndescription: What a is for.\n---\n\nText." + string(rune(0x2029)) + "---\n", "it holds the control character U+2029"},
	} {
		if _, _, err := Parse([]byte(c.raw)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
}

// A description opening with any character YAML reads as syntax is refused.
func TestADescriptionOpeningWithYAMLSyntaxIsRefused(t *testing.T) {
	for _, first := range []string{"|", ">", "'", "\"", "[", "{", "&", "*", "!", "#", "%", "@", "`"} {
		raw := "---\nname: a\ndescription: " + first + "What a is for.\n---\n\nText.\n"
		if _, _, err := Parse([]byte(raw)); err == nil || !strings.Contains(err.Error(), "its description starts with \""+strings.ReplaceAll(first, "\"", "\\\"")+"\", which is YAML syntax") {
			t.Errorf("a description opening with %s: %v", first, err)
		}
	}
	if s, _, err := Parse([]byte("---\nname: a\ndescription: What a is for.\n---\n")); err != nil || s.Description != "What a is for." {
		t.Errorf("a description in plain words: %+v, %v", s, err)
	}
}

// A skill's name of one letter and one of 64 characters are taken; one of 65,
// one with a capital, one opening with a digit, one holding an underscore,
// and an empty one are refused.
func TestASkillsNameIsHeldToItsPattern(t *testing.T) {
	long := "a" + strings.Repeat("b", 63)
	if len(long) != 64 {
		t.Fatalf("the long name is %d characters", len(long))
	}
	for name, taken := range map[string]bool{
		"a": true, long: true,
		long + "c": false, "aB": false, "1a": false, "a_b": false, "": false,
	} {
		s, _, err := Parse([]byte("---\nname: " + name + "\ndescription: What it is for.\n---\n"))
		if taken && (err != nil || s.Name != name) {
			t.Errorf("the name %q: %+v, %v", name, s, err)
		}
		if !taken && (err == nil || !strings.Contains(err.Error(), "must be lowercase letters, digits, and dashes, starting with a letter")) {
			t.Errorf("the name %q: %v", name, err)
		}
	}
}
