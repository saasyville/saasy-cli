// Package codehost opens pull requests, checks branch protection, and reads
// a pull request, its reviews, and its diff over a code host's API, through
// one HTTP client of saasy's own (Client), as the run's identity there: a
// GitHub App whose key saasy holds, with a token minted per repository, or
// GH_TOKEN from the daemon's environment. The publishing App and saasy's
// reviewer App are Apps of their own beside it (app.go, reviewer.go).
package codehost
