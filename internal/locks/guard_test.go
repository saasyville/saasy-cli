package locks

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// callersWords are what a caller locks for, in a name or in a text.
var callersWords = regexp.MustCompile(`(?i:ticket|lane|checkout|\bruns?\b)|[Rr]un[A-Z]`)

func TestTheLockFilesCodeKnowsNothingOfWhatItsCallersLock(t *testing.T) {
	const module = "github.com/saasyville/saasy-cli/"
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		read++
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if word := callersWords.FindString(line); word != "" {
				t.Errorf("%s:%d says %q, which its caller must give it: %s", name, i+1, word, line)
			}
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if path, err := strconv.Unquote(imp.Path.Value); err != nil || strings.HasPrefix(path, module) && path != module+"internal/cli" {
				t.Errorf("%s imports %s, %v; of this module it may import internal/cli alone", name, path, err)
			}
		}
	}
	if read == 0 {
		t.Fatal("no file was read, so nothing was shown")
	}
}
