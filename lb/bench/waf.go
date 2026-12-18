package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/Zeptile/docktrine/internal/lb"
)

// admin is a client for docktrine-lb's admin socket.
func admin(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
}

// heap: the load balancer's Go heap in use and resident memory, in bytes,
// from Caddy's metrics (bench-waf.sh)
func heap(args []string) error {
	fs := flag.NewFlagSet("heap", flag.ExitOnError)
	socket := fs.String("socket", lb.AdminSocket, "docktrine-lb's admin socket")
	fs.Parse(args)
	resp, err := admin(*socket).Get("http://localhost/metrics")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		name, value, ok := strings.Cut(sc.Text(), " ")
		switch name {
		case "go_memstats_heap_inuse_bytes", "process_resident_memory_bytes":
			if ok {
				out[name] = value
			}
		}
	}
	fmt.Println(out["go_memstats_heap_inuse_bytes"], out["process_resident_memory_bytes"])
	return sc.Err()
}

// wafEvents: how many events the gateway has, and the rules they name
// (bench-waf.sh)
func wafEvents(args []string) error {
	fs := flag.NewFlagSet("events", flag.ExitOnError)
	socket := fs.String("socket", lb.AdminSocket, "docktrine-lb's admin socket")
	fs.Parse(args)
	resp, err := admin(*socket).Get("http://localhost/docktrine/waf/events?limit=1000")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var page struct {
		Last   uint64 `json:"last"`
		Events []struct {
			RuleID int `json:"rule_id"`
		} `json:"events"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return err
	}
	rules := map[int]int{}
	for _, e := range page.Events {
		rules[e.RuleID]++
	}
	fmt.Println(page.Last, rules)
	return nil
}
