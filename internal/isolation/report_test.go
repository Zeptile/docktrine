package isolation

import (
	"reflect"
	"testing"

	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

func ref(app, env string) links.Ref { return links.Ref{App: app, Environment: env} }

func TestBuild(t *testing.T) {
	r := Build(Input{
		Node: "n1", Seconds: 10, Gateway: "10.88.0.1",
		Containers: []Container{
			{Name: "shop-prod-1", Ref: ref("shop", "prod"), Addresses: []string{"172.20.0.2", "10.89.0.2"}, OwnNetwork: true, Shared: true},
			{Name: "db-prod-db-1", Ref: ref("db", "prod"), Service: "db", Addresses: []string{"172.20.0.3"}, OwnNetwork: true, Shared: true},
			// Deployed before networks per environment
			{Name: "old-prod-1", Ref: ref("old", "prod"), Addresses: []string{"172.20.0.4"}, Shared: true},
			// On another's namespace: nothing to redeploy
			{Name: "db-prod-side-1", Ref: ref("db", "prod"), SharedNamespace: true},
		},
		Routes: []Route{{Name: "otel-prod-private-udp-4317", Protocol: "udp", Port: 4317, Ref: ref("otel", "prod")}},
		Links:  []links.Link{{Consumer: ref("old", "prod"), Provider: ref("db", "prod"), State: "pending"}},
		Flows: []wgnet.Flow{
			{Protocol: "tcp", Client: "172.20.0.2", Server: "172.20.0.3", Port: 5432},
			{Protocol: "tcp", Client: "10.89.0.2", Server: "172.20.0.3", Port: 5432}, // the same, by its other address
			{Protocol: "tcp", Client: "172.20.0.4", Server: "172.20.0.3", Port: 5432},
			{Protocol: "udp", Client: "10.89.0.2", Server: "10.88.0.1", Port: 4317},
			// The ingress, an unknown address, the gateway on another port
			{Protocol: "tcp", Client: "172.20.0.9", Server: "172.20.0.2", Port: 80},
			{Protocol: "tcp", Client: "172.20.0.2", Server: "1.1.1.1", Port: 443},
			{Protocol: "tcp", Client: "172.20.0.2", Server: "10.88.0.1", Port: 9999},
		},
	})
	want := []Talk{
		{Consumer: ref("old", "prod"), Provider: ref("db", "prod"), Service: "db", Protocol: "tcp", Port: 5432, Via: "network", Link: "pending"},
		{Consumer: ref("shop", "prod"), Provider: ref("db", "prod"), Service: "db", Protocol: "tcp", Port: 5432, Via: "network"},
		{Consumer: ref("shop", "prod"), Provider: ref("otel", "prod"), Protocol: "udp", Port: 4317, Via: "route", Route: "otel-prod-private-udp-4317"},
	}
	if !reflect.DeepEqual(r.Talks, want) {
		t.Fatalf("talks:\n%+v\nwant\n%+v", r.Talks, want)
	}
	wantLines := []Lines{
		{ref("db", "prod"), "private:\n  - port: 5432\n    service: db\n    allow: [old/prod, shop/prod]\n"},
		{ref("old", "prod"), "uses: [db/prod]\n"},
		{ref("otel", "prod"), "private:\n  - port: 4317\n    protocol: udp\n    allow: [shop/prod]\n"},
		{ref("shop", "prod"), "uses: [db/prod, otel/prod]\n"},
	}
	if !reflect.DeepEqual(r.Manifest, wantLines) {
		t.Fatalf("manifest:\n%+v\nwant\n%+v", r.Manifest, wantLines)
	}
	if !reflect.DeepEqual(r.Redeploy, []links.Ref{ref("old", "prod")}) {
		t.Fatalf("redeploy: %+v", r.Redeploy)
	}
	if len(r.Shared) != 0 || len(r.Warnings) != 0 {
		t.Fatalf("shared %v, warnings %v", r.Shared, r.Warnings)
	}

	// Isolated, unsampled: what's still shared, and why there are no talks
	r = Build(Input{Node: "n1", Isolated: true, Containers: []Container{
		{Name: "old-prod-1", Ref: ref("old", "prod"), Shared: true},
		{Name: "shop-prod-1", Ref: ref("shop", "prod"), OwnNetwork: true},
	}})
	if !reflect.DeepEqual(r.Shared, []string{"old-prod-1"}) || len(r.Warnings) != 1 || len(r.Talks) != 0 {
		t.Fatalf("isolated: %+v", r)
	}
}
