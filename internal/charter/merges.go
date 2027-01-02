package charter

// This file says, for the charter's status, where saasy merges pull requests by
// the approver's approval and what is missing where it does not.

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// MergeLack is one thing that keeps saasy from merging on a repository.
type MergeLack string

const (
	LacksApprover MergeLack = "no-approver"
	LacksCodeHost MergeLack = "no-code-host"
	LacksServed   MergeLack = "host-not-served"
	LacksConfig   MergeLack = "config-not-read"
	LacksHost     MergeLack = "host-not-in-config"
	LacksApp      MergeLack = "host-not-in-app-mode"
)

// HostRule is when saasy learns whether a repository's host holds a rule that
// asks for an approval, without which nothing is merged there.
type HostRule string

const RuleAskedAtMerge HostRule = "asked-at-each-merge"

// MergesOn is whether saasy merges on Repo by the approver's approval, as far
// as the charter and this machine's config say, which does not hold the host's
// rule. Cause is why the remote or the config did not read, where one did not.
type MergesOn struct {
	Repo     string      `json:"repo"`
	Merges   bool        `json:"merges"`
	Missing  []MergeLack `json:"missing"`
	Cause    string      `json:"cause,omitempty"`
	HostRule HostRule    `json:"host_rule"`
	host     string
	kind     string // the host's in this machine's config, where that is not served
}

// mergesOf has one entry for each repository of builders, by its key.
func mergesOf(p config.Paths, queue MergeQueue, builders config.Builders) []MergesOn {
	cfg, cfgErr := machineConfig(p)
	out := []MergesOn{}
	for _, name := range builders.Names() {
		remote := builders[name].Remote
		on := MergesOn{Repo: vcs.RepoKey(remote), Missing: []MergeLack{}, HostRule: RuleAskedAtMerge}
		if slices.ContainsFunc(out, func(o MergesOn) bool { return o.Repo == on.Repo }) {
			continue
		}
		if queue.Approver == "" {
			on.Missing = append(on.Missing, LacksApprover)
		}
		repo, err := codehost.ParseRemote(remote)
		on.host = repo.Host
		switch {
		case err != nil:
			on.Missing, on.Cause = append(on.Missing, LacksCodeHost), err.Error()
		case repo.Host != codehost.GitHubHost:
			on.Missing = append(on.Missing, LacksServed)
		case cfgErr != nil:
			on.Missing, on.Cause = append(on.Missing, LacksConfig), cfgErr.Error()
		default:
			host, ok := cfg.CodeHosts()[repo.Host]
			switch {
			case !ok:
				on.Missing = append(on.Missing, LacksHost)
			case host.Kind != config.HostGitHub:
				on.Missing, on.kind = append(on.Missing, LacksServed), host.Kind
			case host.Identity != config.IdentityApp:
				on.Missing = append(on.Missing, LacksApp)
			}
		}
		on.Merges = len(on.Missing) == 0
		out = append(out, on)
	}
	return out
}

// withoutApprover are the Builders that name their reviewers and not the
// approver among them.
func withoutApprover(queue MergeQueue, builders config.Builders) []string {
	var out []string
	for _, name := range builders.Names() {
		if named := builders[name].Reviewers; queue.Approver != "" && len(named) > 0 && !slices.ContainsFunc(named, queue.IsApprover) {
			out = append(out, name)
		}
	}
	return out
}

// of are the words for l on the repository o.
func (l MergeLack) of(o MergesOn) string {
	switch l {
	case LacksApprover:
		return "charter.toml has no [merge_queue], which names the person whose approval counts"
	case LacksCodeHost:
		return "its remote names no repository on a code host: " + cli.WrittenOut(o.Cause)
	case LacksServed:
		if o.kind != "" {
			return fmt.Sprintf("saasy merges only on a host that it serves, and serves no %s host, which this machine's config.toml has %s as", o.kind, o.host)
		}
		return fmt.Sprintf("saasy merges only on a host that it serves, and serves %s alone, and not %s", codehost.GitHubHost, o.host)
	case LacksConfig:
		return "this machine's config.toml could not be read: " + cli.WrittenOut(o.Cause)
	case LacksHost:
		return fmt.Sprintf("this machine's config.toml has no [hosts.%q]", o.host)
	case LacksApp:
		return fmt.Sprintf("saasy works on %s with a person's own token, and merges only where [hosts.%q] in this machine's config.toml has identity = %q", o.host, o.host, config.IdentityApp)
	}
	return string(l)
}

// printMerges writes the lines of st on who merges where.
func printMerges(w io.Writer, c cli.Palette, st Status) {
	for _, on := range st.Merges {
		said := fmt.Sprintf("saasy merges a pull request once %s has approved it, where the host holds a rule on %s that asks for an approval, which saasy asks the host for at each merge", c.Bold(st.Approver), Branch)
		if !on.Merges {
			var why []string
			for _, l := range on.Missing {
				why = append(why, l.of(on))
			}
			said = "a person merges by hand, and saasy merges nothing: " + strings.Join(why, ", and ")
		}
		fmt.Fprintf(w, "  %s %s: %s\n", c.Dim("merges  "), printable(on.Repo), said)
	}
	for _, name := range st.ReviewersWithoutApprover {
		fmt.Fprintf(w, "  %s builder %s names its reviewers without %s, so their request for changes starts no round of its tickets\n", c.Yellow("warning:"), name, st.Approver)
	}
}
