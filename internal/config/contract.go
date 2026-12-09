package config

import (
	"fmt"
	"path"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// Contract levels. The level is derived from what the Builder's config holds
// and is never set by hand.
const (
	// ContractEnforced: contract paths and a check command. The gate runs the
	// check, and a change under a path notifies every consumer.
	ContractEnforced = "enforced"
	// ContractDocumented: neither. What other repos depend on is prose, in
	// the repo's contracts.md.
	ContractDocumented = "documented"
	// ContractMisconfigured: one without the other. It is reported, never
	// read as documented: paths with no check would let a contract change
	// through unchecked, and a check with no paths notifies nobody.
	ContractMisconfigured = "misconfigured"
)

// ContractJSONSchema is the word contract_check takes in place of a command:
// the gate's own breaking-change check of the JSON Schema files under the
// contract paths, made in saasy's process on files read from git. It is never
// run as a command.
const ContractJSONSchema = "json-schema"

// ContractLevel is the Builder's contract level.
func (b Builder) ContractLevel() string {
	paths, check := len(b.ContractPaths) > 0, strings.TrimSpace(b.ContractCheck) != ""
	switch {
	case paths && check:
		return ContractEnforced
	case !paths && !check:
		return ContractDocumented
	}
	return ContractMisconfigured
}

// ContractProblems lists the Builders whose contract config is half set, one
// line each, sorted by Builder. `doctor-state` prints them.
func (bs Builders) ContractProblems() []string {
	var out []string
	for _, name := range bs.Names() {
		b := bs[name]
		if b.ContractLevel() != ContractMisconfigured {
			continue
		}
		if len(b.ContractPaths) > 0 {
			out = append(out, fmt.Sprintf("builder %q has contract_paths (%s) and no contract_check: a change to a contract would go unchecked, so the gate fails any run that touches one. Set contract_check to the breaking-change command, or to %s for the gate's own check of JSON Schema files, or remove contract_paths if the repo's contracts are prose only", name, strings.Join(b.ContractPaths, ", "), ContractJSONSchema))
		} else {
			out = append(out, fmt.Sprintf("builder %q has a contract_check and no contract_paths: the gate runs the check, and no consumer is ever told of a change. Set contract_paths to the files or folders the check covers", name))
		}
	}
	return out
}

// checkContract validates one Builder's contract keys, and the folders of its
// outside's tests, against its project's Builders.
func (bs Builders) checkContract(name string, b Builder) error {
	for _, key := range []struct {
		name  string
		paths []string
	}{{"contract_paths", b.ContractPaths}, {"outside_test_paths", b.OutsideTestPaths}} {
		seen := map[string]bool{}
		for _, p := range key.paths {
			if err := checkRepoPath(p); err != nil {
				return fmt.Errorf("%s entry %q: %w", key.name, p, err)
			}
			if seen[p] {
				return fmt.Errorf("%s lists %q twice", key.name, p)
			}
			seen[p] = true
		}
	}
	if b.ContractCheck != "" {
		if strings.TrimSpace(b.ContractCheck) == "" {
			return fmt.Errorf("contract_check is only white space; write the command, or %s, or remove the key", ContractJSONSchema)
		}
		for _, r := range b.ContractCheck {
			if cli.Unseen(r) {
				return fmt.Errorf("contract_check holds a character that does not print (%U); it is one command on one line, split on spaces and run with no shell", r)
			}
		}
	}
	seen := map[string]bool{}
	for _, c := range b.Consumers {
		switch {
		case c == name:
			return fmt.Errorf("consumers lists %q, the builder itself", c)
		case seen[c]:
			return fmt.Errorf("consumers lists %q twice", c)
		}
		if _, ok := bs[c]; !ok {
			return fmt.Errorf("consumers lists %q, which is not a registered builder of the project (%s); a contract note goes to a builder that will read it", c, bs.Described())
		}
		seen[c] = true
	}
	return nil
}

// checkRepoPath holds a contract path, or an outside's test path, to a file
// or folder inside the repo,
// written plainly: relative, with forward slashes, no dot segments. A
// trailing slash is allowed and means nothing more.
func checkRepoPath(p string) error {
	trimmed := strings.TrimSuffix(p, "/")
	switch {
	case trimmed == "":
		return fmt.Errorf("it is empty; name a file or a folder of the repo, such as proto or api/openapi.yaml")
	case strings.HasPrefix(p, "/"):
		return fmt.Errorf("it must be relative to the repo's top folder, without a leading slash")
	case strings.ContainsAny(p, "\\*?["):
		return fmt.Errorf("it must be a plain path with forward slashes; patterns are not read here, and a folder covers everything under it")
	case path.Clean(trimmed) != trimmed || trimmed == "." || trimmed == ".." || strings.HasPrefix(trimmed, "../"):
		return fmt.Errorf("it must be written plainly, with no dot segments and no doubled slash")
	}
	for _, r := range p {
		if cli.Unseen(r) {
			return fmt.Errorf("it holds a character that does not print (%U)", r)
		}
	}
	return nil
}

// UnderContractPath reports whether file, a path relative to the repo's top
// folder, is one of the contract paths or lies under one.
func (b Builder) UnderContractPath(file string) bool { return under(b.ContractPaths, file) }

// UnderOutsideTestPath reports whether file, a path relative to the repo's
// top folder, is one of the outside's test paths or lies under one.
func (b Builder) UnderOutsideTestPath(file string) bool { return under(b.OutsideTestPaths, file) }

// under reports whether file is one of paths or lies under one, each written
// as checkRepoPath holds it.
func under(paths []string, file string) bool {
	for _, p := range paths {
		p = strings.TrimSuffix(p, "/")
		if file == p || strings.HasPrefix(file, p+"/") {
			return true
		}
	}
	return false
}
