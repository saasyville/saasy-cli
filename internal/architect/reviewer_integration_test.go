//go:build integration

package architect

import (
	"strings"
	"testing"
)

// `saasy architect`'s start warns where the charter's [reviewer] sets
// unseen_requests = true, naming the project, the key, and what it allows,
// and goes on to the hand-over; with it false, or [reviewer] naming the bot
// alone, it says nothing.
func TestArchitectWarnsOfTheUnseenRequestsOptIn(t *testing.T) {
	const reviewer = "[reviewer]\nlogin = \"saasy-reviewer[bot]\"\nuser_id = 4242\n"
	for name, c := range map[string]struct {
		more string
		warn bool
	}{"on": {"unseen_requests = true\n", true}, "off": {"unseen_requests = false\n", false}, "left out": {"", false}} {
		w := newWorld(t, town+reviewer+c.more)
		said, err := w.start()
		warning := "warning: project town: the charter's [reviewer] sets unseen_requests = true, an opt-in: the daemon posts the Architect's request for changes as saasy's reviewer App saasy-reviewer[bot] with no person's look at it, on a private repository, in rounds 1 and 2"
		if err != nil || w.handedTo == nil || strings.Contains(said, warning) != c.warn || !c.warn && said != "" {
			t.Errorf("%s: %v, said:\n%s", name, err, said)
		}
	}
}
