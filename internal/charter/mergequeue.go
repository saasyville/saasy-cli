package charter

// This file is the charter's [merge_queue]: whose approval of a pull request
// counts in the project.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

const (
	CodeApproverMissing     cli.ErrorCode = "merge-approver-missing"
	CodeApproverNotAPersons cli.ErrorCode = "merge-approver-not-a-persons-login"
)

const approverHint = "write approver = \"<login>\", the person's login on the code host, or take the table out"

// MergeQueue is the zero value for a charter that names nobody.
type MergeQueue struct {
	Approver string `toml:"approver,omitempty"`
}

// check is for a charter that holds the table. Only the file tells an
// approver left out, which written is false for, from an empty one.
func (m MergeQueue) check(written bool) error {
	switch {
	case !written:
		return cli.WithHint(CodeApproverMissing, errors.New("[merge_queue] names no approver, the person whose approval of a pull request counts"), ": ", approverHint)
	case !config.IsPersonsLogin(m.Approver):
		return cli.WithHint(CodeApproverNotAPersons, fmt.Errorf("[merge_queue] approver %q is not a person's login on a code host (%s)", printable(m.Approver), config.PersonsLoginForm), "; ", approverHint)
	}
	return nil
}

// IsApprover is false for every login where the charter names nobody.
func (m MergeQueue) IsApprover(login string) bool {
	return m.Approver != "" && strings.EqualFold(login, m.Approver)
}
