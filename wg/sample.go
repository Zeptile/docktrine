package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Sample records, for d, the tcp and udp packets entering the host's
// bridges, and returns them as connections: who talks to whom, for
// isolation's report. Docker doesn't load br_netfilter, so traffic between
// two containers of one bridge never reaches iptables or conntrack; a
// table of the bridge family sees it all. The table is the sample's own
// and goes once it's read. Resets are left out, so a refused connection
// is one way only, which wgnet.Flows drops.
// sampleRules record a packet in the set. A bridge's prerouting sees what
// enters it from containers; its output, what the host sends them, such as
// the replies of the gateway through wg0.
const sampleRules = `ip protocol tcp tcp flags & rst == 0 add @seen { ip saddr . ip daddr . meta l4proto . th sport . th dport }
		ip protocol udp add @seen { ip saddr . ip daddr . meta l4proto . th sport . th dport }`

func Sample(run Runner, procNet string, d time.Duration) (*wgnet.Sample, error) {
	table := fmt.Sprintf("docktrine_wg_sample_%d", os.Getpid())
	rules := fmt.Sprintf(`table bridge %[1]s {
	set seen {
		type ipv4_addr . ipv4_addr . inet_proto . inet_service . inet_service
		size 65535
		flags dynamic
	}
	chain pre {
		type filter hook prerouting priority -300; policy accept;
		%[2]s
	}
	chain out {
		type filter hook output priority -300; policy accept;
		%[2]s
	}
}
`, table, sampleRules)
	if out, err := run.Run([]byte(rules), "nft", "-f", "-"); err != nil {
		return nil, fmt.Errorf("nft: %s", strings.TrimSpace(out))
	}
	defer run.Run(nil, "nft", "delete", "table", "bridge", table)
	// What reaches the node itself is a table of its own (samplenode.go):
	// if the kernel can't do it, isolation still has its report
	node, nodeErr := startNodeSample(run)
	if nodeErr == nil {
		defer node.remove()
	}
	time.Sleep(d)
	out, err := run.Run(nil, "nft", "-j", "list", "set", "bridge", table, "seen")
	if err != nil {
		return nil, fmt.Errorf("nft: %s", strings.TrimSpace(out))
	}
	packets, err := parseSampleSet(out)
	if err != nil {
		return nil, err
	}
	res := &wgnet.Sample{Flows: wgnet.Flows(packets)}
	if nodeErr == nil {
		res.Node, res.Refused, nodeErr = node.read(procNet)
	}
	if nodeErr != nil {
		res.Node, res.Refused, res.NodeError = nil, nil, nodeErr.Error()
	}
	return res, nil
}

// parseSampleSet reads `nft -j list set`: each element is a concatenation
// of source, destination, protocol and ports.
func parseSampleSet(out string) ([]wgnet.Packet, error) {
	elems, err := parseSet(out)
	if err != nil {
		return nil, err
	}
	packets := []wgnet.Packet{}
	for _, c := range elems {
		if len(c) != 5 {
			continue
		}
		src, _ := c[0].(string)
		dst, _ := c[1].(string)
		proto := setProtocol(c[2])
		sport, _ := c[3].(float64)
		dport, _ := c[4].(float64)
		if src == "" || dst == "" || proto == "" {
			continue
		}
		packets = append(packets, wgnet.Packet{Protocol: proto, Src: src, Dst: dst, SrcPort: int(sport), DstPort: int(dport)})
	}
	return packets, nil
}

// parseSet reads the concatenations in `nft -j list set`.
func parseSet(out string) ([][]any, error) {
	var doc struct {
		Nftables []struct {
			Set *struct {
				Elem []json.RawMessage `json:"elem"`
			} `json:"set"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return nil, fmt.Errorf("reading nft's sample: %w", err)
	}
	elems := [][]any{}
	for _, item := range doc.Nftables {
		if item.Set == nil {
			continue
		}
		for _, raw := range item.Set.Elem {
			var e struct {
				Concat []any `json:"concat"`
				// An element with a timeout or counter wraps it
				Elem *struct {
					Val struct {
						Concat []any `json:"concat"`
					} `json:"val"`
				} `json:"elem"`
			}
			if err := json.Unmarshal(raw, &e); err != nil {
				return nil, fmt.Errorf("reading nft's sample: %w", err)
			}
			c := e.Concat
			if e.Elem != nil {
				c = e.Elem.Val.Concat
			}
			elems = append(elems, c)
		}
	}
	return elems, nil
}

// setProtocol is an inet_proto of a set, which nft prints by name or number.
func setProtocol(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return map[float64]string{6: "tcp", 17: "udp"}[v]
	}
	return ""
}
