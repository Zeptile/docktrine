package access

import "testing"

func grant(role, scope string, team string) Grant {
	s, err := ParseScope(scope)
	if err != nil {
		panic(err)
	}
	return Grant{Scope: s, Role: role, Permissions: BuiltinPermissions(role), Team: team}
}

func TestParseScope(t *testing.T) {
	for in, want := range map[string]string{
		"*": "*", "": "*", "server:local": "server:local", "app:shop": "app:shop", "env:shop/production": "env:shop/production",
	} {
		s, err := ParseScope(in)
		if err != nil || s.String() != want {
			t.Errorf("%q: got %v %v, want %s", in, s, err, want)
		}
	}
	for _, bad := range []string{"server:", "app:a b", "env:shop", "env:/prod", "cluster:x", "app:../etc"} {
		if _, err := ParseScope(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestScopedGrants(t *testing.T) {
	shopProd := Resource{Server: "eu-1", App: "shop", Env: "production"}
	shopStaging := Resource{Server: "eu-2", App: "shop", Env: "staging"}
	blog := Resource{Server: "eu-1", App: "blog", Env: "production"}
	eu1 := Resource{Server: "eu-1"}

	s := &Set{Grants: []Grant{
		grant(RoleViewer, "*", ""),
		grant(RoleDeployer, "env:shop/staging", ""),
		grant(RoleDeployer, "server:eu-1", "ops"),
	}}
	cases := []struct {
		p    Permission
		r    Resource
		want bool
	}{
		{AppsView, blog, true},
		{AppsDeploy, shopStaging, true},
		// The server grant covers every app on eu-1
		{AppsDeploy, shopProd, true},
		{AppsDeploy, blog, true},
		{ContainersShell, eu1, true},
		{AppsDeployHost, eu1, false},
		{AppsDeploy, Resource{Server: "eu-2", App: "blog", Env: "production"}, false},
		{SecretsWrite, Resource{Server: "eu-2", App: "shop", Env: "production"}, false},
	}
	for _, c := range cases {
		if got := s.Can(c.p, c.r); got != c.want {
			t.Errorf("%s on %+v: %v, want %v", c.p, c.r, got, c.want)
		}
	}
	if s.CanGlobally(AppsDeploy) || !s.CanAnywhere(AppsDeploy) {
		t.Error("deploy should be held somewhere but not everywhere")
	}
	if !s.CanDeployTo("eu-2") {
		t.Error("an env grant should allow choosing any server for that env")
	}
	if s.Summary() != RoleViewer {
		t.Errorf("summary %q", s.Summary())
	}
}

func TestGlobalOnlyPermissionsNeedAGlobalGrant(t *testing.T) {
	s := &Set{Grants: []Grant{grant(RoleAdmin, "app:shop", "")}}
	if s.CanAnywhere(UsersManage) || s.Can(AuditView, Resource{App: "shop"}) {
		t.Error("admin on one app must not manage access")
	}
	if !s.Can(SecretsWrite, Resource{App: "shop", Env: "x"}) {
		t.Error("admin on an app should change its secrets")
	}
	if !(&Set{Grants: []Grant{grant(RoleAdmin, "*", "")}}).CanGlobally(UsersManage) {
		t.Error("admin everywhere manages access")
	}
}

func TestBuiltinsMatchTheOldRoles(t *testing.T) {
	viewer := &Set{Grants: []Grant{grant(RoleViewer, "*", "")}}
	deployer := &Set{Grants: []Grant{grant(RoleDeployer, "*", "")}}
	any := Resource{Server: "s", App: "a", Env: "e"}
	if viewer.Can(AppsDeploy, any) || !viewer.Can(AppsView, any) {
		t.Error("viewer")
	}
	if !deployer.Can(ContainersShell, any) || deployer.Can(AppsDeployHost, any) || deployer.CanGlobally(UsersManage) {
		t.Error("deployer")
	}
	if !Everything().Can(AppsDeployHost, any) {
		t.Error("ownerless keys do everything")
	}
	var none *Set
	if none.Can(AppsView, any) {
		t.Error("nil set allowed something")
	}
}

func TestNetworkPermissions(t *testing.T) {
	has := func(role string, p Permission) bool {
		for _, q := range BuiltinPermissions(role) {
			if q == p {
				return true
			}
		}
		return false
	}
	if !has(RoleDeployer, NetworkView) || has(RoleDeployer, NetworkManage) || has(RoleViewer, NetworkView) {
		t.Error("network.view is for deployers and admins, network.manage for admins")
	}
	// Connect is scoped like deploying: a deployer on one environment
	// opens its private services from their devices, a viewer doesn't
	if !has(RoleDeployer, AppsConnect) || !has(RoleAdmin, AppsConnect) || has(RoleViewer, AppsConnect) || GlobalOnly(AppsConnect) {
		t.Error("apps.connect is for deployers and admins, on any scope")
	}
	shop := &Set{Grants: []Grant{grant(RoleDeployer, "env:shop/prod", "")}}
	if !shop.Can(AppsConnect, Resource{Server: "n1", App: "shop", Env: "prod"}) || shop.Can(AppsConnect, Resource{Server: "n1", App: "blog", Env: "prod"}) {
		t.Error("apps.connect on one environment")
	}
	if !has(RoleAdmin, NetworkView) || !has(RoleAdmin, NetworkManage) {
		t.Error("admins have every network permission")
	}
	for _, p := range []Permission{NetworkView, NetworkManage, NetworkRoute} {
		if !Known(p) || !GlobalOnly(p) {
			t.Errorf("%s: known %v, global-only %v", p, Known(p), GlobalOnly(p))
		}
	}
}

func TestExpandAndAdmin(t *testing.T) {
	if got := Expand([]Permission{AppsView, RoutesManage}); len(got) != 3 || got[2] != RoutesView {
		t.Errorf("routes.manage brings %v", got)
	}
	if got := Expand([]Permission{RoutesView, RoutesManage}); len(got) != 2 {
		t.Errorf("twice: %v", got)
	}
	if got := Expand([]Permission{RoutesView}); len(got) != 1 {
		t.Errorf("routes.view brings %v", got)
	}
	for _, c := range []struct {
		set  *Set
		want bool
	}{
		{Everything(), true},
		{&Set{Grants: []Grant{grant(RoleAdmin, "*", "")}}, true},
		{&Set{Grants: []Grant{grant(RoleAdmin, "app:shop", "")}}, false},
		{&Set{Grants: []Grant{grant(RoleDeployer, "*", "")}}, false},
		{nil, false},
	} {
		if got := c.set.Admin(); got != c.want {
			t.Errorf("admin of %+v: %v", c.set, got)
		}
	}
}

// An app's grant gives nothing on databases, not even "somewhere".
func TestAppGrantsCoverNoDatabase(t *testing.T) {
	for scope, want := range map[string]bool{"*": true, "node:eu-1": true, "db:shop-db": true, "app:shop": false, "env:shop/prod": false} {
		at, err := ParseScope(scope)
		if err != nil {
			t.Fatal(err)
		}
		s := &Set{Grants: []Grant{{Scope: at, Role: RoleDeployer, Permissions: BuiltinPermissions(RoleDeployer)}}}
		for _, p := range []Permission{DatabasesView, DatabasesManage, DatabasesConsole, DatabasesDestroy} {
			if got := s.CanAnywhere(p); got != want {
				t.Errorf("%s with %s: %v", p, scope, got)
			}
		}
	}
}
