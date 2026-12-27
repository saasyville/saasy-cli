//go:build integration

package charter

import (
	"slices"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A charter opened for a run carries the jobs its commit lists, and one that
// lists none carries none.
func TestAnOpenedCharterCarriesItsAfterHoursJobs(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	builder := testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go")
	testutil.CharterWith(t, p.Charter("town"), head+builder+afterHours(`job = "fail-to-pass"`), nil)
	testutil.CharterWith(t, p.Charter("city"), head+builder, nil)
	for project, want := range map[string][]Job{"town": {JobFailToPass}, "city": nil} {
		ch, err := At(p, project, config.Project{}).OpenForRun(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ch.AfterHours, want) {
			t.Errorf("the charter of %s carries the jobs %q, want %q", project, ch.AfterHours, want)
		}
	}
}
