package handlers

import (
	"testing"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
)

func TestContainerOwner(t *testing.T) {
	adopted := []database.Environment{
		{App: "shop", Name: "prod", Server: "n1", Adoption: &database.Adoption{Kind: "compose", Project: "shop_stack", Containers: []string{"aaa"}}},
		{App: "blog", Name: "prod", Server: "n1", Adoption: &database.Adoption{Kind: "image", Project: "blog", Containers: []string{"bbb"}}},
		{App: "other", Name: "prod", Server: "n2", Adoption: &database.Adoption{Kind: "compose", Project: "elsewhere", Containers: []string{"ccc"}}},
	}
	cases := []struct {
		name   string
		id     string
		labels map[string]string
		want   access.Resource
	}{
		{"labelled", "x", map[string]string{"docktrine.app": "api", "docktrine.env": "staging"}, access.Resource{Server: "n1", App: "api", Env: "staging"}},
		{"adopted by id", "aaa", nil, access.Resource{Server: "n1", App: "shop", Env: "prod"}},
		{"adopted image", "bbb", map[string]string{}, access.Resource{Server: "n1", App: "blog", Env: "prod"}},
		{"compose project, recreated outside Docktrine", "new", map[string]string{"com.docker.compose.project": "shop_stack"}, access.Resource{Server: "n1", App: "shop", Env: "prod"}},
		{"another node's adoption", "ccc", map[string]string{"com.docker.compose.project": "elsewhere"}, access.Resource{Server: "n1"}},
		{"a Docktrine helper", "aaa", map[string]string{"docktrine.role": "backup"}, access.Resource{Server: "n1"}},
		{"unrelated", "zzz", map[string]string{"com.docker.compose.project": "random"}, access.Resource{Server: "n1"}},
	}
	for _, c := range cases {
		if got := containerOwner("n1", c.id, c.labels, adopted); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}
