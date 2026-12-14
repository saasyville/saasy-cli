//go:build integration

package architect

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// The project's pulls folder, the copies the session reads, is handed to the
// session after the machine's records, by its real location; one not there is
// left out and warned of, as saasy's other folders are.
func TestArchitectHandsThePullsFolderAfterTheRecords(t *testing.T) {
	w := newWorld(t, town)
	pulls := w.p.Pulls("town")
	if err := os.Remove(pulls); err != nil {
		t.Fatal(err)
	}
	said, err := w.start()
	if err != nil || w.handedTo == nil {
		t.Fatalf("a start with no pulls folder: %v\n%s", err, said)
	}
	if !strings.Contains(said, "warning: "+pulls+" is not there, and the session is not handed it") || slices.ContainsFunc(w.handedTo.argv, func(a string) bool { return strings.HasSuffix(a, "/pulls") }) {
		t.Errorf("a missing pulls folder: handed %q\n%s", w.handedTo.argv, said)
	}

	if err := os.Mkdir(pulls, 0o755); err != nil {
		t.Fatal(err)
	}
	said, err = w.start()
	if err != nil || w.handedTo == nil {
		t.Fatalf("a start with the pulls folder: %v\n%s", err, said)
	}
	argv := w.handedTo.argv
	at := slices.Index(argv, w.real(w.p.Records("town")))
	if at < 0 || at+2 >= len(argv) || argv[at+1] != "--add-dir" || argv[at+2] != w.real(pulls) {
		t.Errorf("the pulls folder is not handed after the machine's records: %q", argv)
	}
	if strings.Contains(said, pulls) {
		t.Errorf("a pulls folder there is warned of:\n%s", said)
	}
}
