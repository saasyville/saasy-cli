package config

import (
	"reflect"
	"strings"
	"testing"
)

// The reviewer App's client ID sits on a github host beside the other two
// Apps', in either identity, held to a client ID's form, a rewrite keeping
// it; it is refused on a gitlab host, as a client secret, and where it names
// the entry's Builders' App or publishing App. The unknown key's message and
// the starter config name it.
func TestTheReviewerAppsClientIDIsCheckedAsTheOthersAre(t *testing.T) {
	const (
		builders  = "Iv23liBuildersApp0001"
		publisher = "Iv23liPublishingApp001"
		reviewer  = "Iv23liReviewerApp0001"
	)
	github := func(identity, more string) string {
		body := "schema_version = 1\n[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"" + identity + "\"\npublisher_app_client_id = \"" + publisher + "\"\n"
		if identity == IdentityApp {
			body += "app_client_id = \"" + builders + "\"\n"
		}
		return body + more
	}
	for name, c := range map[string]struct {
		body string
		want Host
	}{
		"in app mode":   {github(IdentityApp, "reviewer_app_client_id = \""+reviewer+"\"\n"), Host{Kind: HostGitHub, Identity: IdentityApp, AppClientID: builders, PublisherAppClientID: publisher, ReviewerAppClientID: reviewer}},
		"in token mode": {github(IdentityToken, "reviewer_app_client_id = \""+reviewer+"\"\n"), Host{Kind: HostGitHub, Identity: IdentityToken, PublisherAppClientID: publisher, ReviewerAppClientID: reviewer}},
	} {
		path := writeConfig(t, c.body)
		cfg, err := loadFile(path)
		if err != nil || !reflect.DeepEqual(cfg.Hosts["github.com"], c.want) {
			t.Fatalf("%s: %+v, %v", name, cfg, err)
		}
		if err := Write(path, cfg); err != nil {
			t.Fatal(err)
		}
		if cfg, err = loadFile(path); err != nil || !reflect.DeepEqual(cfg.Hosts["github.com"], c.want) {
			t.Errorf("%s, after a rewrite: %+v, %v", name, cfg, err)
		}
	}
	secret := strings.Repeat("0123456789abcdef", 2) + "01234567"
	for name, c := range map[string]struct{ body, want string }{
		"not a client ID":           {github(IdentityToken, "reviewer_app_client_id = \"Ov23liAbCdEf01234567\"\n"), `reviewer_app_client_id "Ov23liAbCdEf01234567" is not a client ID: a GitHub App's begins with Iv`},
		"a client secret":           {github(IdentityToken, "reviewer_app_client_id = \""+secret+"\"\n"), "reviewer_app_client_id holds forty hexadecimal digits, the form of an App's client secret, not of its client ID, and is not repeated here"},
		"the Builders' App's own":   {github(IdentityApp, "reviewer_app_client_id = \""+builders+"\"\n"), "reviewer_app_client_id is app_client_id, the Builders' App's: saasy's reviewer is an App of its own, registered with Pull requests write and Metadata read and never Contents write"},
		"the publishing App's own":  {github(IdentityToken, "reviewer_app_client_id = \""+publisher+"\"\n"), "reviewer_app_client_id is publisher_app_client_id, the publishing App's: saasy's reviewer is an App of its own"},
		"on a gitlab host":          {"schema_version = 1\n[hosts.\"gitlab.com\"]\nkind = \"gitlab\"\nidentity = \"token\"\nreviewer_app_client_id = \"" + reviewer + "\"\n", "reviewer_app_client_id is read for a github host alone"},
		"a key the table lacks yet": {github(IdentityToken, "reviewer_key = \"x\"\n"), "A host's table holds kind, identity, app_client_id, publisher_app_client_id, and reviewer_app_client_id and nothing else"},
	} {
		_, err := loadFile(writeConfig(t, c.body))
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: want an error holding %q, got %v", name, c.want, err)
		}
	}
	if !strings.Contains(configHeader, "#   reviewer_app_client_id = \"...\"") || !strings.Contains(configHeader, "SAASY_GITHUB_REVIEWER_KEY") {
		t.Errorf("the starter config does not name the reviewer App:\n%s", configHeader)
	}
}
