package run

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// A run renders the Builder's instructions and the ticket template with a
// ticket's own diff limit, which the charter's check never renders with, so a template that
// fails only there fails at `saasy run`; what the template engine quotes of
// its text, an escape sequence, a direction mark, and a newline among it, is
// written out, one line, and the same template renders with the Builder's own
// limit.
func TestARunsTemplateErrorIsWrittenOut(t *testing.T) {
	t.Parallel()
	forged := []byte(`{{if eq .Builder.MaxDiffLines 1234}}{{range "\x1b[2J\xe2\x80\xae\nproblem: none"}}{{end}}{{end}}text`)
	b := config.Builder{Kind: config.KindCode, Remote: "git@github.com:town/api.git", Harness: "claudecode", Policy: "go"}
	d := &Driver{Project: "town"}
	for _, name := range []string{templates.BuilderFile, templates.TicketFile} {
		set := templates.With(map[string][]byte{name: forged})
		if _, err := d.loadFiles(set, "tw", "api", b, "api", config.Limits{MaxDiffLines: 400}); err != nil {
			t.Fatalf("%s with the Builder's limit: %v", name, err)
		}
		_, err := d.loadFiles(set, "tw", "api", b, "api", config.Limits{MaxDiffLines: 1234})
		if err == nil || strings.IndexFunc(err.Error(), cli.Unseen) >= 0 || !strings.Contains(err.Error(), `\u{001b}[2J\u{202e}\u{000a}problem: none`) {
			t.Errorf("%s with a ticket's own limit: want its text written out, got %q", name, err)
		}
	}
}
