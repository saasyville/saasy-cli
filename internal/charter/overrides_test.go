package charter

import (
	"strings"
	"testing"
)

// A charter's own ticket template is held to what preflight reads of it: one
// with no level-two heading, or without Inputs or Acceptance, is refused,
// saying preflight reads both; one with its sections in another order, and
// sections of its own, is taken as it writes them. run's
// TestOpenStudioTakesTheTicketsSectionsFromItsTemplate holds OpenStudio's
// refusal of the same.
func TestATicketTemplateOverrideIsHeldToTheSectionsPreflightReads(t *testing.T) {
	text := charterOf("api", "git@example.invalid:town/api.git", "")
	own := "## Acceptance\n\n- A check.\n\n## Why\n\nFor {{.Builder.Name}}.\n\n## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n"
	if problems := checkLaid(t, text, map[string][]byte{"templates/ticket.md.tmpl": []byte(own)}); len(problems) > 0 {
		t.Errorf("a template of its own sections, in its own order: %q", problems)
	}
	for name, c := range map[string]struct{ template, want string }{
		"no Acceptance":        {"## Goal\n\n## Inputs\n\n## Notes\n", "templates/ticket.md.tmpl cannot be used: the ticket template has no level-two heading named Acceptance: preflight reads a ticket's Inputs table under its body's ## Inputs and its acceptance criteria under its ## Acceptance, so the template holds both; restore ticket.md.tmpl's sections"},
		"no Inputs":            {"## Goal\n\n## Acceptance\n", "no level-two heading named Inputs:"},
		"no level-two heading": {"# A ticket\n\nWrite it here.\n", "templates/ticket.md.tmpl cannot be used: the ticket template has no level-two heading, so preflight has no section to hold a ticket's body to"},
	} {
		problems := checkLaid(t, text, map[string][]byte{"templates/ticket.md.tmpl": []byte(c.template)})
		if len(problems) != 1 || !strings.Contains(problems[0], c.want) {
			t.Errorf("%s: %q\nwant one problem holding %q", name, problems, c.want)
		}
	}
}

// A charter's own spec template is held to what preflight reads of it: its
// level-two headings, and at least one of them under which it shows an
// example statement, which preflight reads as a heading that holds
// statements; one that shows none is refused, saying so.
func TestASpecTemplateOverrideShowsAStatementHeading(t *testing.T) {
	text := charterOf("api", "git@example.invalid:town/api.git", "")
	own := "---\ncode: EX\nlast-number: 1\nlayer: <layer>\n---\n# <Title>\n\nIts purpose.\n\n- [Rules](#rules)\n\n## Rules\n\n- **EX-1** A rule.\n  - Test: none, ex-0000000\n\n## Notes\n"
	if problems := checkLaid(t, text, map[string][]byte{"templates/spec.md.tmpl": []byte(own)}); len(problems) > 0 {
		t.Errorf("a template of its own headings, one showing a statement: %q", problems)
	}
	for name, template := range map[string]string{
		"no statement":            "# <Title>\n\n## Rules\n\nWritten as prose.\n\n## Notes\n",
		"a statement in a quote":  "# <Title>\n\n## Rules\n\n> - **EX-1** A rule.\n",
		"bold that is no ID":      "# <Title>\n\n## Rules\n\n- **Rule** A rule.\n",
		"a statement under no h2": "# <Title>\n\n- **EX-1** A rule.\n\n## Rules\n",
	} {
		problems := checkLaid(t, text, map[string][]byte{"templates/spec.md.tmpl": []byte(template)})
		if len(problems) != 1 || !strings.Contains(problems[0], "templates/spec.md.tmpl cannot be used: it shows no example statement under any level-two heading, a list item opening with its ID in bold alone, as - **EX-1** <the statement>, so preflight would read no heading of a living spec as one that holds statements") {
			t.Errorf("%s: %q", name, problems)
		}
	}
}
