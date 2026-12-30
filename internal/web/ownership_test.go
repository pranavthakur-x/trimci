package web

import "testing"

func TestOnlyActiveOrgOwnersGetWorkspaceAccess(t *testing.T) {
	raw := []byte(`[
 {"state":"active","role":"member","organization":{"login":"team"}},
 {"state":"pending","role":"admin","organization":{"login":"invite"}},
 {"state":"active","role":"admin","organization":{"login":"owned"}}
 ]`)
	allowed := managedOrganizations(raw)
	if len(allowed) != 1 || allowed[0] != "owned" {
		t.Fatalf("unexpected access %v", allowed)
	}
	if len(managedOrganizations([]byte("bad json"))) != 0 {
		t.Fatal("invalid membership response allowed")
	}
}
