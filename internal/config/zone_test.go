package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The machine's zone is its own file's, whatever TZ the process was given. A TZ
// decides only where that file is not there, and a file that cannot be read or
// holds no zone is an error that names it, with the process's own zone beside
// it.
func TestTheMachinesZoneIsItsOwnFilesAndATZDecidesOnlyWithoutOne(t *testing.T) {
	wasFile, wasLocal := ZoneFile, time.Local
	t.Cleanup(func() { ZoneFile, time.Local = wasFile, wasLocal })
	time.Local = time.FixedZone("OWN", 3*60*60)
	tokyo := testutil.ZoneBytes("JST", 9*time.Hour)
	for name, row := range map[string]struct {
		content []byte
		tz      bool
		offset  string
		fault   bool
	}{
		"a file":                   {tokyo, false, "+09:00", false},
		"a file, and a TZ":         {tokyo, true, "+09:00", false},
		"no file, and a TZ":        {nil, true, "+03:00", false},
		"no file, and no TZ":       {nil, false, "+03:00", true},
		"no zone in it, and a TZ":  {[]byte("no zone"), true, "+03:00", true},
		"an empty file, and no TZ": {[]byte{}, false, "+03:00", true},
	} {
		ZoneFile = filepath.Join(t.TempDir(), "localtime")
		if row.content != nil {
			if err := os.WriteFile(ZoneFile, row.content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("TZ", "Europe/Moscow")
		if !row.tz {
			if err := os.Unsetenv("TZ"); err != nil {
				t.Fatal(err)
			}
		}
		zone, err := MachineZone()
		if (err != nil) != row.fault || err != nil && !strings.Contains(err.Error(), ZoneFile) {
			t.Errorf("%s: the zone's error is %v, want one: %v", name, err, row.fault)
		}
		if got := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).In(zone).Format("-07:00"); got != row.offset {
			t.Errorf("%s: the zone is %s, want %s", name, got, row.offset)
		}
	}
}
