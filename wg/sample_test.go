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
	res, err := Sample(r, t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []wgnet.Flow{
		{Protocol: "tcp", Client: "172.19.0.2", Server: "172.19.0.3", Port: 5432},
		{Protocol: "udp", Client: "172.19.0.4", Server: "10.90.0.1", Port: 53},
	}
	if !reflect.DeepEqual(res.Flows, want) {
		t.Fatalf("flows = %+v, want %+v", res.Flows, want)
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
	if _, err := Sample(r, t.TempDir(), 0); err == nil {
		t.Fatal("no error")
	}
	if !r.ran("nft delete table bridge " + table) {
		t.Fatalf("the table stays: %v", r.calls)
	}
}

// What reaches the node: tcp only when it answered, udp only on a bound
// port. If the kernel can't record it, isolation's part still comes.
func TestSampleNode(t *testing.T) {
	bridge := fmt.Sprintf("nft -j list set bridge docktrine_wg_sample_%d seen", os.Getpid())
	set := func(elems string) fakeAnswer {
		return fakeAnswer{out: `{"nftables": [{"metainfo": {}}, {"set": {"elem": [` + elems + `]}}]}`}
	}
	list := func(name string) string {
		return fmt.Sprintf("nft -j list set inet docktrine_wg_node_%d %s", os.Getpid(), name)
	}
	answers := map[string]fakeAnswer{
		bridge: {out: sampleSet},
		list("in4"): set(`{"concat": ["172.19.0.2", "tcp", "192.0.2.1", 9100]}, {"concat": ["172.19.0.2", "tcp", "192.0.2.1", 9999]},
			{"concat": ["172.19.0.2", 17, "192.0.2.1", 8125]}, {"concat": ["172.19.0.2", "udp", "192.0.2.1", 8126]}, {"concat": ["172.19.0.2", "udp", "192.0.2.1", 53]}`),
		// 9200 listens but was dropped; nothing listens on 9201
		list("try4"): set(`{"concat": ["172.19.0.2", "tcp", "192.0.2.1", 9100]}, {"concat": ["172.19.0.2", "tcp", "192.0.2.1", 9200]},
			{"concat": ["172.19.0.2", "tcp", "192.0.2.1", 9201]}, {"concat": ["172.19.0.2", "udp", "192.0.2.1", 53]}`),
		list("try6"): set(`{"concat": ["fd00::2", "tcp", "fd00::1", 9100]}`),
		list("out4"): set(`{"concat": ["172.19.0.2", "tcp", "192.0.2.1", 9100]}`),
		list("in6"):  set(`{"concat": ["fd00::2", "tcp", "fd00::1", 9100]}`),
		list("out6"): set(`{"concat": ["fd00::2", "tcp", "fd00::1", 9100]}`),
	}
	proc := t.TempDir()
	// 0.0.0.0:8125, and 127.0.0.53:53, which containers don't reach
	udp := "  sl  local_address rem_address   st\n 1: 00000000:1FBD 00000000:0000 07\n 2: 3500007F:0035 00000000:0000 07\n"
	if err := os.WriteFile(proc+"/udp", []byte(udp), 0o600); err != nil {
		t.Fatal(err)
	}
	tcp := "  sl  local_address rem_address   st\n 1: 00000000:23F0 00000000:0000 0A\n"
	if err := os.WriteFile(proc+"/tcp", []byte(tcp), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{answers: answers}
	res, err := Sample(r, proc, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []wgnet.NodeFlow{
		{Protocol: "udp", Client: "172.19.0.2", Address: "192.0.2.1", Port: 8125},
		{Protocol: "tcp", Client: "172.19.0.2", Address: "192.0.2.1", Port: 9100},
		{Protocol: "tcp", Client: "fd00::2", Address: "fd00::1", Port: 9100},
	}
	if !reflect.DeepEqual(res.Node, want) || res.NodeError != "" {
		t.Errorf("node = %+v (%s), want %+v", res.Node, res.NodeError, want)
	}
	if want := []wgnet.NodeFlow{{Protocol: "tcp", Client: "172.19.0.2", Address: "192.0.2.1", Port: 9200}}; !reflect.DeepEqual(res.Refused, want) {
		t.Errorf("refused = %+v, want %+v", res.Refused, want)
	}
	if !r.ran(fmt.Sprintf("nft delete table inet docktrine_wg_node_%d", os.Getpid())) {
		t.Errorf("the table stays: %v", r.calls)
	}

	answers[list("in6")] = fakeAnswer{out: "Error: oops", err: true}
	res, err = Sample(&fakeRunner{answers: answers}, proc, 0)
	if err != nil || res.Node != nil || res.NodeError == "" || len(res.Flows) != 2 {
		t.Errorf("no node sample: %+v, %v", res, err)
	}
}
