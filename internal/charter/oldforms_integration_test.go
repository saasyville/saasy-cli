//go:build integration

package charter

import "testing"

// The charter a command opens carries old_id_forms as its commit holds it,
// for the leak scans of the gate, saasy scan, and saasy publish.
func TestTheOpenedCharterCarriesOldIDForms(t *testing.T) {
	m, _ := seeded(t, base+api)
	if m.open().OldIDForms {
		t.Error("a charter that leaves old_id_forms out opens with it set")
	}
	m.write(File, base+"old_id_forms = true\n"+api)
	m.commit("the old forms")
	if !m.open().OldIDForms {
		t.Error("a charter that sets old_id_forms opens without it")
	}
}
