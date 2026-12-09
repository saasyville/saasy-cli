package policy

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// reservedEnv are the variables a run sets itself, or that would change what
// the vendor CLI, git, or the sandbox wrapper does. Neither a preset nor a
// builder's config may set one: the launcher would overwrite most of them
// anyway, and a config that says HOME or PATH and silently gets another is
// worse than one that is refused.
//
// The list names what is known to steer something, by group. It is a list of
// known names, not a proof that no other name matters: presets and builder
// configs are the Chief's own files, and this is a guard against a mistake in
// them, not against an attacker who writes them. It lives here, and not in the
// runner, so that the charter's check of a project's preset can run it before
// a launch does.
var (
	reservedEnv = []string{
		// The run's own, Foundation's home among them, which a session and each
		// gate stage with Apple's build tools on set beside HOME
		// (FoundationHomeEnv).
		"HOME", "USER", "LOGNAME", "PATH", "TMPDIR", FoundationHomeEnv,
		// What a shell reads or runs at start, and how it reads a command.
		"SHELL", "ENV", "BASH_ENV", "SHELLOPTS", "BASHOPTS", "PS4", "CDPATH", "GLOBIGNORE", "IFS", "PROMPT_COMMAND",
		// The runtime the sandbox wrapper and the vendor CLI run on.
		"NODE_OPTIONS", "NODE_PATH", "NODE_EXTRA_CA_CERTS", "NODE_TLS_REJECT_UNAUTHORIZED",
		// Whose certificates are trusted and which proxy is used: the account's
		// key travels over that connection, and the sandbox sets the proxy.
		"SSL_CERT_FILE", "SSL_CERT_DIR",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy",
		// The code hosts' tokens, which a run holds and sends itself: a session
		// is handed none.
		"GH_TOKEN", "GITLAB_TOKEN",
		// Vendor switches that carry no vendor prefix.
		"API_TIMEOUT_MS", "IS_SANDBOX", "MAX_THINKING_TOKENS", "MAX_MCP_OUTPUT_TOKENS", "USE_BUILTIN_RIPGREP",
		"BASH_DEFAULT_TIMEOUT_MS", "BASH_MAX_TIMEOUT_MS", "BASH_MAX_OUTPUT_LENGTH",
	}
	// Each vendor's own prefixes, Anthropic's and OpenAI's: a key, an
	// organization, or a project under one would reach the commands of a
	// session that is meant to hold no key of its own, an application's own
	// among them, so its refusal says so (CheckEnv).
	vendorEnvPrefixes   = []string{"CLAUDE_", "ANTHROPIC_", "CODEX_", "OPENAI_"}
	reservedEnvPrefixes = append(slices.Clone(vendorEnvPrefixes), "GIT_", "SAASY_", "DYLD_", "LD_", "BUN_", "MCP_", "DISABLE_", "ENABLE_")
	envKeyRe            = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ReservedEnv reports whether a variable name belongs to the run and cannot
// be set by a preset or a builder's config.
func ReservedEnv(name string) bool {
	if slices.Contains(reservedEnv, name) {
		return true
	}
	for _, prefix := range reservedEnvPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// vendorPrefix is the vendor's own prefix name is under, or "".
func vendorPrefix(name string) string {
	for _, prefix := range vendorEnvPrefixes {
		if strings.HasPrefix(name, prefix) {
			return prefix
		}
	}
	return ""
}

// CheckEnv refuses a variable map, from the named source, that holds a name
// that is not a variable name or that the run reserves.
func CheckEnv(source string, env map[string]string) error {
	names := make([]string, 0, len(env))
	for k := range env {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if !envKeyRe.MatchString(k) {
			return fmt.Errorf("%s: environment variable name %q is not valid", source, k)
		}
		if vendor := vendorPrefix(k); vendor != "" {
			return fmt.Errorf("%s sets %s, under the vendor's own prefix %s, which would put a key, an organization, or a project into the commands of a session that holds no key of its own, or change how the vendor CLI behaves; an application that reads one is handed its value under a name of its own", source, k, vendor)
		}
		if ReservedEnv(k) {
			return fmt.Errorf("%s sets %s, which the run sets itself or which would change how the vendor CLI, git, or the sandbox behaves; a builder's variables are its toolchain's and its application's, nothing else", source, k)
		}
		if strings.ContainsRune(env[k], 0) {
			return fmt.Errorf("%s: the value of %s holds a NUL byte", source, k)
		}
	}
	return nil
}
