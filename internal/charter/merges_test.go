package charter

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// saasy merges on a repository where the charter names an approver and the
// repository's host is one that saasy serves, in app mode in this machine's
// config, and the status names everything of that which is missing, each
// repository once, with the cause where something did not read. A host that is
// not served is no matter of its table, so none is advised.
func TestTheStatusSaysOnWhichRepositoriesSaasyMergesAndWhatIsMissing(t *testing.T) {
	t.Parallel()
	const app = "[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \"Iv23liTestClient\"\n"
	const elsewhere = "[hosts.\"example.invalid\"]\nkind = \"github\"\nidentity = \"token\"\n"
	const onGitHub, onOther = "git@github.com:o/api.git", "git@example.invalid:o/api.git"
	for name, c := range map[string]struct {
		hosts, approver, remote, repo string
		missing                       []MergeLack
		says                          []string
		cause, not                    string
	}{
		"everything there":              {app, "octocat", onGitHub, "github.com/o/api", []MergeLack{}, []string{"saasy merges a pull request once octocat has approved it", "a rule on main that asks for an approval", "at each merge"}, "", ""},
		"no approver":                   {app, "", onGitHub, "github.com/o/api", []MergeLack{LacksApprover}, []string{"a person merges by hand", "no [merge_queue]"}, "", ""},
		"a person's own token":          {"[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"token\"\n", "octocat", onGitHub, "github.com/o/api", []MergeLack{LacksApp}, []string{"saasy merges nothing", "a person's own token", `identity = "app"`}, "", ""},
		"no hosts table, so GitHub":     {"", "octocat", onGitHub, "github.com/o/api", []MergeLack{LacksApp}, []string{"saasy merges nothing"}, "", ""},
		"neither":                       {"", "", onGitHub, "github.com/o/api", []MergeLack{LacksApprover, LacksApp}, []string{"no [merge_queue]", ", and saasy works on github.com with a person's own token"}, "", ""},
		"GitHub not in the table":       {elsewhere, "octocat", onGitHub, "github.com/o/api", []MergeLack{LacksHost}, []string{`no [hosts."github.com"]`}, "", ""},
		"a host not served":             {app, "octocat", onOther, "example.invalid/o/api", []MergeLack{LacksServed}, []string{"only on a host that it serves", "serves github.com alone", "example.invalid"}, "", "[hosts."},
		"one in the table":              {elsewhere, "octocat", onOther, "example.invalid/o/api", []MergeLack{LacksServed}, []string{"only on a host that it serves"}, "", "[hosts."},
		"one beside an unread config":   {"[", "octocat", onOther, "example.invalid/o/api", []MergeLack{LacksServed}, []string{"only on a host that it serves"}, "", "could not be read"},
		"GitHub as a host of GitLab's":  {"[hosts.\"github.com\"]\nkind = \"gitlab\"\nidentity = \"token\"\n", "octocat", onGitHub, "github.com/o/api", []MergeLack{LacksServed}, []string{"serves no gitlab host", "github.com"}, "", "[hosts."},
		"a folder for a remote":         {app, "octocat", "/srv/api", "/srv/api", []MergeLack{LacksCodeHost}, []string{"names no repository on a code host"}, `remote "/srv/api" names no code host`, ""},
		"a remote of too long a path":   {app, "octocat", "git@github.com:o/api/x.git", "github.com/o/api/x", []MergeLack{LacksCodeHost}, nil, "must be exactly an owner and a repository name", ""},
		"a config that is no TOML":      {"[", "octocat", onGitHub, "github.com/o/api", []MergeLack{LacksConfig}, []string{"could not be read"}, "config.toml", ""},
		"a config with a key not known": {"made_up = 1\n", "octocat", onGitHub, "github.com/o/api", []MergeLack{LacksConfig}, []string{"could not be read"}, "made_up", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := config.Paths{Root: t.TempDir()}
			if err := os.MkdirAll(p.ConfigDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p.Config(), []byte("schema_version = 1\n"+c.hosts), 0o644); err != nil {
				t.Fatal(err)
			}
			builders := config.Builders{"api": {Remote: c.remote}, "beside": {Remote: c.remote}}
			got := mergesOf(p, MergeQueue{Approver: c.approver}, builders)
			if len(got) != 1 || got[0].Repo != c.repo || got[0].Merges != (len(c.missing) == 0) || !reflect.DeepEqual(got[0].Missing, c.missing) {
				t.Fatalf("%+v; want one entry for %s lacking %q", got, c.repo, c.missing)
			}
			if got[0].HostRule != RuleAskedAtMerge || (got[0].Cause != "") != (c.cause != "") || !strings.Contains(got[0].Cause, c.cause) {
				t.Errorf("%+v; want the cause %q, and the host's rule asked at each merge", got[0], c.cause)
			}
			var said strings.Builder
			printMerges(&said, cli.Palette{}, Status{Approver: c.approver, Merges: got})
			for _, fact := range append(c.says, c.repo, cli.WrittenOut(c.cause)) {
				if !strings.Contains(said.String(), fact) {
					t.Errorf("the status does not say %q:\n%s", fact, said.String())
				}
			}
			if c.not != "" && strings.Contains(said.String(), c.not) {
				t.Errorf("the status says %q:\n%s", c.not, said.String())
			}
		})
	}
}

// A Builder that names its reviewers without the approver is warned of, and
// one that names them or nobody is not.
func TestTheStatusNamesTheBuildersWhoseReviewersLeaveTheApproverOut(t *testing.T) {
	t.Parallel()
	builders := config.Builders{"all": {}, "others": {Reviewers: []string{"mayor", "ann_acme"}}, "them": {Reviewers: []string{"mayor", "OctoCat"}}}
	got := withoutApprover(MergeQueue{Approver: "octocat"}, builders)
	if !reflect.DeepEqual(got, []string{"others"}) {
		t.Errorf("without the approver: %q", got)
	}
	var said strings.Builder
	printMerges(&said, cli.Palette{}, Status{Approver: "octocat", ReviewersWithoutApprover: got})
	if !strings.Contains(said.String(), "warning: builder others names its reviewers without octocat, so their request for changes starts no round") {
		t.Errorf("the status says %q", said.String())
	}
	if got := withoutApprover(MergeQueue{}, builders); got != nil {
		t.Errorf("where nobody is named: %q", got)
	}
}
