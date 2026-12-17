//go:build integration

package charter

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A charter that still writes shadows_per_window, 0 among the values, loads,
// and its load says once, however often it is opened, that the key limits
// nothing, naming the project, on the Charter too; the Charter carries the
// [[shadow_batch]] tables beside it. A charter without the key says nothing
// of it.
func TestAChartersShadowsPerWindowIsWarnedOfAtItsLoad(t *testing.T) {
	said.Lock()
	before := said.lines
	said.lines = map[string]bool{}
	said.Unlock()
	t.Cleanup(func() {
		said.Lock()
		said.lines = before
		said.Unlock()
	})
	var logged bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(logger) })
	p := config.Paths{Root: t.TempDir()}
	builder := testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go")
	warning := "project town: charter.toml holds shadows_per_window = 0, which no longer limits shadows: [[shadow_batch]] tables do, and the line can be removed"
	testutil.CharterWith(t, p.Charter("town"), head+"shadows_per_window = 0\n"+builder+apiBatch("[2, 3]", "2026-11-02", "ended = 2026-11-30"), nil)
	testutil.CharterWith(t, p.Charter("city"), head+builder, nil)
	for range 2 {
		ch, err := At(p, "town", config.Project{}).Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(ch.Warnings) != 1 || ch.Warnings[0] != warning {
			t.Errorf("the warnings: %q", ch.Warnings)
		}
		if len(ch.ShadowBatches) != 1 || ch.ShadowBatches[0].String() != `[[shadow_batch]] of builder "api" from 2026-11-02` || ch.ShadowBatches[0].Ended.String() != "2026-11-30" || ch.ShadowBatches[0].Count != 2 {
			t.Errorf("the batches: %+v", ch.ShadowBatches)
		}
		if other, err := At(p, "city", config.Project{}).Open(t.Context()); err != nil || len(other.Warnings) != 0 || len(other.ShadowBatches) != 0 {
			t.Errorf("a charter without the key or a batch: %q, %+v, %v", other.Warnings, other.ShadowBatches, err)
		}
	}
	if n := strings.Count(logged.String(), warning); n != 1 || strings.Contains(logged.String(), "project city") {
		t.Errorf("the warning was said %d times:\n%s", n, logged.String())
	}
}
