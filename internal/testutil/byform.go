package testutil

import (
	"fmt"
	"regexp"
	"strings"
)

// tokenShaped is an Anthropic token by its form, as run's scan finds one.
var tokenShaped = regexp.MustCompile(`sk-ant-[a-z]{1,16}[0-9]{1,8}-[A-Za-z0-9_-]{20,}`)

// ByForm is a real-CLI test's diagnostic with every token of Anthropic's
// form taken out, and taken out whole where one is found with its white
// space taken out: what a session or the vendor CLI wrote, and the names a
// session left in an account's folder, are printed through it or Shown, in
// every package whose tests start the real CLI.
func ByForm(s string) string {
	s = tokenShaped.ReplaceAllLiteralString(s, "[a token removed]")
	if tokenShaped.MatchString(strings.Join(strings.Fields(s), "")) {
		return "[removed: this text held a token]"
	}
	return s
}

// Shown is a real-CLI test's diagnostic, formatted and then taken by its
// form (ByForm).
func Shown(format string, args ...any) string {
	return ByForm(fmt.Sprintf(format, args...))
}
