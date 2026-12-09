package charter

import (
	"slices"
	"strings"
	"testing"
)

// webBuilder is a second Builder of the project, on a repository of its own.
const webBuilder = "[builders.web]\nremote = \"git@example.invalid:org/web.git\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\naccount = \"claude\"\n"

// onApi is a second table on api's repository, its remote spelled another
// way, with the keys given.
func onApi(keys string) string {
	return "[builders.api2]\nremote = \"https://example.invalid/Org/api\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\naccount = \"claude\"\n" + keys
}

// outsideKeys are api's keys of its outside.
const outsideKeys = "contract_paths = [\"schema\", \"proto/\"]\ncontract_check = \"json-schema\"\nconsumers = [\"web\"]\noutside_test_paths = [\"e2e/\", \"black box\"]\n"

// The charter check refuses two tables on one repository whose
// contract_paths, contract_check, consumers, or outside_test_paths differ,
// naming both tables, the repository, and the key; a list is read as a set
// and a path's trailing slash means nothing more, so the same keys written
// otherwise are taken. A table on another repository is free to differ.
func TestTheOutsidesKeysAreTheSameOnOneRepository(t *testing.T) {
	text := head + webBuilder + apiBuilder + outsideKeys + onApi("contract_paths = [\"proto\", \"schema/\"]\ncontract_check = \" json-schema \"\nconsumers = [\"web\"]\noutside_test_paths = [\"black box/\", \"e2e\"]\n")
	c := parse(t, text)
	if b := c.Builders["api"]; b.ContractCheck != "json-schema" || !slices.Equal(b.OutsideTestPaths, []string{"e2e/", "black box"}) {
		t.Errorf("api's keys: %+v", b)
	}
	for key, other := range map[string]string{
		"contract_paths":     "contract_paths = [\"schema\"]\ncontract_check = \"json-schema\"\nconsumers = [\"web\"]\noutside_test_paths = [\"e2e\", \"black box\"]\n",
		"contract_check":     "contract_paths = [\"schema\", \"proto\"]\ncontract_check = \"make contract\"\nconsumers = [\"web\"]\noutside_test_paths = [\"e2e\", \"black box\"]\n",
		"consumers":          "contract_paths = [\"schema\", \"proto\"]\ncontract_check = \"json-schema\"\noutside_test_paths = [\"e2e\", \"black box\"]\n",
		"outside_test_paths": "contract_paths = [\"schema\", \"proto\"]\ncontract_check = \"json-schema\"\nconsumers = [\"web\"]\noutside_test_paths = [\"e2e\"]\n",
	} {
		_, err := Parse([]byte(head + webBuilder + apiBuilder + outsideKeys + onApi(other)))
		if err == nil || !strings.Contains(err.Error(), `builders "api" and "api2" are on one repository, example.invalid/org/api, and differ in `+key+" (") || !strings.Contains(err.Error(), "every table of one repository names the same") {
			t.Errorf("%s differing: %v", key, err)
		}
	}
	// web, on its own repository, names none of them.
	if _, err := Parse([]byte(head + apiBuilder + outsideKeys + webBuilder + "outside_test_paths = [\"tests\"]\n")); err != nil {
		t.Errorf("another repository's own outside's tests: %v", err)
	}
}

// outside_test_paths is written back as it was read, held to plain paths
// inside the repository as contract_paths is, and the header names it and
// contract_check's word json-schema.
func TestTheCharterReadsOutsideTestPathsAndTheHeaderNamesThem(t *testing.T) {
	c := parse(t, builderHead+"outside_test_paths = [\"e2e/\"]\n")
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if again := parse(t, string(raw)); !slices.Equal(again.Builders["api"].OutsideTestPaths, []string{"e2e/"}) {
		t.Errorf("after a round trip: %+v", again.Builders["api"])
	}
	for _, says := range []string{"#   outside_test_paths = [\"e2e\"] # optional: folders of the tests of the", "# \"json-schema\", the gate's own check of", "only where the\n#                                # ticket's contract_allowance names it", "(these four keys are the same in every"} {
		if !strings.Contains(string(raw), says) {
			t.Errorf("the header does not say %q", says)
		}
	}
	for value, want := range map[string]string{
		`["/e2e"]`:       `outside_test_paths entry "/e2e": it must be relative to the repo's top folder`,
		`["e2e/*"]`:      "patterns are not read here",
		`["e2e/../x"]`:   "no dot segments",
		`["e2e", "e2e"]`: `outside_test_paths lists "e2e" twice`,
	} {
		if _, err := Parse([]byte(builderHead + "outside_test_paths = " + value + "\n")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("outside_test_paths = %s: %v", value, err)
		}
	}
}
