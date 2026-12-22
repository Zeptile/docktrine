package main

import (
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// What nft 1.1 printed on the bed for one connection, both ways, a udp
// packet and a refused connection (no reset: one way)
const sampleSet = `{"nftables": [{"metainfo": {"version": "1.1.7"}}, {"set": {"family": "bridge", "name": "seen", "table": "t", "type": ["ipv4_addr", "ipv4_addr", "inet_proto", "inet_service", "inet_service"], "handle": 2, "elem": [{"concat": ["172.19.0.2", "172.19.0.3", "tcp", 45151, 5432]}, {"concat": ["172.19.0.3", "172.19.0.2", "tcp", 5432, 45151]}, {"concat": ["172.19.0.2", "172.19.0.9", "tcp", 45152, 5432]}, {"elem": {"val": {"concat": ["172.19.0.4", "10.90.0.1", 17, 40000, 53]}, "timeout": 30}}]}}]}`

func TestSample(t *testing.T) {
	table := fmt.Sprintf("docktrine_wg_sample_%d", os.Getpid())
	r := &fakeRunner{answers: map[string]fakeAnswer{
		"nft -j list set bridge " + table + " seen": {out: sampleSet},
	}}
	flows, err := Sample(r, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []wgnet.Flow{
		{Protocol: "tcp", Client: "172.19.0.2", Server: "172.19.0.3", Port: 5432},
		{Protocol: "udp", Client: "172.19.0.4", Server: "10.90.0.1", Port: 53},
	}
	if !reflect.DeepEqual(flows, want) {
		t.Fatalf("flows = %+v, want %+v", flows, want)
	}
	if !r.ran("nft -f -") || !r.ran("nft delete table bridge "+table) {
		t.Fatalf("the table isn't made and removed: %v", r.calls)
	}
}

func TestSampleRemovesTableOnError(t *testing.T) {
	table := fmt.Sprintf("docktrine_wg_sample_%d", os.Getpid())
	r := &fakeRunner{answers: map[string]fakeAnswer{
		"nft -j list set bridge " + table + " seen": {out: "Error: oops", err: true},
	}}
	if _, err := Sample(r, 0); err == nil {
		t.Fatal("no error")
	}
	if !r.ran("nft delete table bridge " + table) {
		t.Fatalf("the table stays: %v", r.calls)
	}
}
