package cli

import "slices"

type codeRow struct {
	Code ErrorCode
	// Unused marks a code that no error gives any more. Its row stays, so that
	// the code never comes back for another cause.
	Unused bool
}

// errorCodes is every code an error of saasy's has or had. A script may act on
// a code once a release holds it, so a row is never taken out or given to
// another cause. A new code is a constant beside the feature that gives it,
// and a row here.
var errorCodes = []codeRow{
	{Code: "account-login-changing"},
	{Code: "answer-missing"},
	{Code: "answer-not-text"},
	{Code: "answer-too-long"},
	{Code: "answer-with-gate-again"},
	{Code: "builder-paused"},
	{Code: "ci-lanes-not-counted"},
	{Code: "ci-lanes-unreadable"},
	{Code: "continuation-author-refused"},
	{Code: "continuation-way-unknown"},
	{Code: "daemon-max-runs-retired"},
	{Code: "dependency-of-lane-holder-not-done"},
	{Code: "lane-number-refused"},
	{Code: "lane-number-too-large"},
	{Code: "lane-setting-unknown"},
	{Code: "lanes-set-in-session"},
	{Code: "latest-run-in-doubt"},
	{Code: "latest-run-unreadable"},
	{Code: "machine-builder-lanes-not-counted"},
	{Code: "merge-approver-missing"},
	{Code: "merge-approver-not-a-persons-login"},
	{Code: "merge-word-missing"},
	{Code: "older-saasy-lock-unreadable"},
	{Code: "older-saasy-run-going"},
	{Code: "pause-unreadable"},
	{Code: "project-paused"},
	{Code: "publication-not-made"},
	{Code: "publication-not-recorded"},
	{Code: "repo-builder-lanes-differ"},
	{Code: "repo-builder-lanes-full"},
	{Code: "repo-builder-lanes-not-settable"},
	{Code: "repo-builder-lanes-refused"},
	{Code: "repo-builder-lanes-unreadable"},
	{Code: "report-not-printed"},
	{Code: "repository-busy"},
	{Code: "request-for-changes-left"},
	{Code: "request-for-changes-posting"},
	{Code: "request-for-changes-waiting"},
	{Code: "run-gate-not-passed"},
	{Code: "run-lock-held"},
	{Code: "run-lock-taken-away"},
	{Code: "run-lock-unreadable"},
	{Code: "run-lock-unusable"},
	{Code: "run-locks-unlistable"},
	{Code: "run-not-of-marked-shadow"},
	{Code: "run-place-flag-refused"},
	{Code: "run-place-unreadable"},
	{Code: "run-place-unusable"},
	{Code: "run-record-unseen"},
	{Code: "run-without-pull-request"},
	{Code: "run-without-verified-commit"},
	{Code: "scan-not-made"},
	{Code: "shadow-already-continued"},
	{Code: "shadow-already-done"},
	{Code: "shadow-already-running"},
	{Code: "shadow-gate-again-on-another-machine"},
	{Code: "shadow-marked-for-another-builder"},
	{Code: "shadow-never-ran"},
	{Code: "shadow-not-marked"},
	{Code: "shadow-not-waiting"},
	{Code: "shadow-owed-gate-again"},
	{Code: "shadow-owed-no-gate-again"},
	{Code: "shadow-pull-request-settled"},
	{Code: "shadow-real-run-record-missing"},
	{Code: "shadow-run-not-newest"},
	{Code: "shadow-takes-no-gate-again"},
	{Code: "shadow-waits-to-be-continued"},
	{Code: "shadow-without-real-run"},
	{Code: "ticket-kept-on-its-repository"},
	{Code: "ticket-never-run"},
	{Code: "ticket-not-a-task"},
	{Code: "ticket-not-in-review"},
	{Code: "ticket-pull-request-unreadable"},
	{Code: "ticket-run-going"},
	{Code: "working-folder-unreadable"},
}

func KnownCode(text string) bool {
	return slices.ContainsFunc(errorCodes, func(r codeRow) bool { return string(r.Code) == text })
}
