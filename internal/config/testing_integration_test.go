//go:build integration

package config

import "testing"

func TestTestingTableAcceptedInIntegrationBuild(t *testing.T) {
	c, err := Load(write(t, `[testing]
fake_approver = "allow"
[testing.fake_provider]
scheme = "keyring"
[testing.fake_provider.values]
t = "v"
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Testing == nil || c.Testing.FakeApprover != "allow" ||
		c.Testing.FakeProvider.Scheme != "keyring" || c.Testing.FakeProvider.Values["t"] != "v" {
		t.Fatalf("%+v", c.Testing)
	}
}

func TestTestingFakeApproverValidated(t *testing.T) {
	if _, err := Load(write(t, "[testing]\nfake_approver = \"maybe\"\n")); err == nil {
		t.Fatal("want error")
	}
}
