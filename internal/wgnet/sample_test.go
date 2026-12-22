package wgnet

import (
	"reflect"
	"testing"
)

func TestFlows(t *testing.T) {
	got := Flows([]Packet{
		// Both ways of one connection
		{"tcp", "10.0.0.2", "10.0.0.3", 45000, 5432},
		{"tcp", "10.0.0.3", "10.0.0.2", 5432, 45000},
		// Mid-connection, the server's side first
		{"tcp", "10.0.0.5", "10.0.0.4", 8080, 50000},
		{"tcp", "10.0.0.4", "10.0.0.5", 50000, 8080},
		// Two low ports: the lower is the server's; udp may be one way
		{"udp", "10.0.0.6", "10.0.0.7", 5353, 53},
		// Two high ports too
		{"tcp", "10.0.0.8", "10.0.0.9", 40000, 33000},
		{"tcp", "10.0.0.9", "10.0.0.8", 33000, 40000},
		// To itself
		{"tcp", "10.0.0.2", "10.0.0.2", 40000, 80},
		// Refused: one way only
		{"tcp", "10.0.0.2", "10.0.0.10", 40001, 5432},
		{"tcp", "10.0.0.2", "10.0.0.10", 40002, 5432},
	})
	want := []Flow{
		{"tcp", "10.0.0.2", "10.0.0.3", 5432},
		{"tcp", "10.0.0.4", "10.0.0.5", 8080},
		{"udp", "10.0.0.6", "10.0.0.7", 53},
		{"tcp", "10.0.0.8", "10.0.0.9", 33000},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
