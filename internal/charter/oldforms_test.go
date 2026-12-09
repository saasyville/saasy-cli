package charter

import (
	"strings"
	"testing"
)

// old_id_forms is a top-level boolean, false where left out, written back
// only where set, and refused as another type; the header shows it beside
// private_words.
func TestOldIDFormsIsReadAsABooleanFalseWhereLeftOut(t *testing.T) {
	if c := parse(t, builderHead); c.OldIDForms {
		t.Error("old_id_forms left out reads as set")
	}
	c := parse(t, head+"old_id_forms = true\n"+apiBuilder)
	if !c.OldIDForms {
		t.Error("old_id_forms = true reads as left out")
	}
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if again := parse(t, string(raw)); !again.OldIDForms {
		t.Errorf("after a round trip, old_id_forms is lost:\n%s", raw)
	}
	words := strings.Index(string(raw), "# private_words = [")
	key := strings.Index(string(raw), "# old_id_forms = true")
	if words < 0 || key < words || !strings.Contains(string(raw), "false when left out") {
		t.Errorf("the header does not show old_id_forms beside private_words:\n%s", raw)
	}
	if bare, _ := parse(t, builderHead).Encode(); strings.Contains(string(bare)[strings.Index(string(bare), "schema_version = 1"):], "old_id_forms") {
		t.Error("a charter that leaves old_id_forms out is written with it")
	}
	for name, text := range map[string]string{
		"a string":      head + "old_id_forms = \"yes\"\n",
		"a number":      head + "old_id_forms = 1\n",
		"in a table":    head + "[old_id_forms]\non = true\n",
		"in capitals":   head + "OLD_ID_FORMS = true\n",
		"under a table": builderHead + "old_id_forms = true\n",
	} {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%s: old_id_forms is taken", name)
		}
	}
}
