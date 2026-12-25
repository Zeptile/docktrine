package access

import "testing"

// AppliesAt must agree with what Covers actually lets through, for the
// resources each permission is checked on.
func TestAppliesAtMatchesCovers(t *testing.T) {
	resourceFor := map[string]Resource{
		"env":       {Server: "n1", App: "shop", Env: "prod"},
		"container": {Server: "n1", App: "shop", Env: "prod"},
		"server":    {Server: "n1"},
		"app":       {App: "shop"},
		"database":  {Server: "n1", Database: "shop-db"},
	}
	scopes := map[string]Scope{
		"server": {Kind: "server", Server: "n1"},
		"app":    {Kind: "app", App: "shop"},
		"env":    {Kind: "env", App: "shop", Env: "prod"},
		"db":     {Kind: "db", Database: "shop-db"},
	}
	for _, info := range Catalog {
		for kind, scope := range scopes {
			r, ok := resourceFor[info.Applies]
			if !ok {
				if AppliesAt(info.ID, kind) {
					t.Errorf("%s applies to nothing a %s scope covers", info.ID, kind)
				}
				continue
			}
			set := &Set{Grants: []Grant{{Scope: scope, Permissions: []Permission{info.ID}}}}
			if got, want := AppliesAt(info.ID, kind), set.Can(info.ID, r); got != want {
				t.Errorf("AppliesAt(%s, %s) = %v, but a grant there allows it: %v", info.ID, kind, got, want)
			}
		}
	}
}
