package hub

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

// The agent as Docktrine makes it on a throwaway node, read from inside: it
// has what it needs and no more, and so have the containers beside it.
func TestAgentLimits(t *testing.T) {
	host, image := os.Getenv("DOCKTRINE_NODEPORTS_TEST_HOST"), os.Getenv("DOCKTRINE_NODEPORTS_TEST_IMAGE")
	if host == "" || image == "" {
		t.Skip("run by wg/node-ports-test.sh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cli, err := client.NewClientWithOpts(client.WithHost(host), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	volumes := func() int {
		list, err := cli.VolumeList(ctx, volume.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return len(list.Volumes)
	}
	opts := Options{Image: image, Container: "docktrine-wg-limits", DataVolume: "docktrine-wg-limits", Network: "host"}
	config := []byte(`{"interface":{"name":"wg0","address":"10.88.0.16/16","mtu":1420},"peers":[],
		"firewall":[{"name":"DOCKTRINE-WG-INPUT","from":"INPUT","jump":["-i","wg0"],"rules":[["-j","DROP"]]}]}`)
	// NET_BIND_SERVICE is bit 10, NET_ADMIN 12, NET_RAW 13
	for _, c := range []struct {
		node bool
		caps string
	}{{true, "0000000000003000"}, {false, "0000000000003400"}} {
		agent := &dockerNode{dockerRuntime{opts: opts, cli: cli, node: c.node}}
		if _, err := agent.Ensure(ctx); err != nil {
			t.Fatal(err)
		}
		made, err := cli.ContainerInspect(ctx, opts.Container)
		if err != nil {
			t.Fatal(err)
		}
		if !made.HostConfig.ReadonlyRootfs {
			t.Error("the agent's filesystem is writable")
		}
		exec, err := cli.ContainerExecCreate(ctx, opts.Container, container.ExecOptions{AttachStdout: true, Cmd: []string{"cat", "/proc/1/status"}})
		if err != nil {
			t.Fatal(err)
		}
		out, err := cli.ContainerExecAttach(ctx, exec.ID, container.ExecAttachOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var status strings.Builder
		if _, err := out.Reader.WriteTo(&status); err != nil {
			t.Fatal(err)
		}
		out.Close()
		for _, want := range []string{"CapEff:\t" + c.caps, "CapBnd:\t" + c.caps, "NoNewPrivs:\t1"} {
			if !strings.Contains(status.String(), want) {
				t.Errorf("node %v: no %q in %s", c.node, want, status.String())
			}
		}
		// wg0 and its chain, and applying again finds them there
		for _, want := range []string{"DOCKTRINE-WG-INPUT", `"changed": []`} {
			if got, err := agent.Exec(ctx, config, "apply"); err != nil || !strings.Contains(string(got), want) {
				t.Errorf("node %v: apply: %v, want %s in %s", c.node, err, want, got)
			}
		}
		before := volumes()
		if keys, err := agent.HostKeys(ctx); err != nil || len(keys) != 1 || !strings.HasPrefix(keys[0], "ssh-ed25519 ") {
			t.Errorf("host keys: %q, %v", keys, err)
		}
		if after := volumes(); after != before {
			t.Errorf("reading the host keys left %d volumes", after-before)
		}

		// Teardown's container takes wg0 and the key along: the next agent
		// starts from nothing
		if err := agent.Teardown(ctx); err != nil {
			t.Fatal(err)
		}
		for i := 0; ; i++ {
			list, err := cli.ContainerList(ctx, container.ListOptions{All: true})
			if err != nil {
				t.Fatal(err)
			}
			left := 0
			for _, l := range list {
				if l.Labels["docktrine.role"] == "wg-down" {
					left++
				}
			}
			if left == 0 {
				break
			}
			if i == 100 {
				t.Fatal("the container that tears down is still there")
			}
			time.Sleep(100 * time.Millisecond)
		}
		if _, err := agent.Ensure(ctx); err != nil {
			t.Fatal(err)
		}
		if got, err := agent.Exec(ctx, nil, "status"); err != nil || !strings.Contains(string(got), `"mode": ""`) {
			t.Errorf("after the teardown: %v, %s", err, got)
		}
		if err := agent.Remove(ctx); err != nil {
			t.Fatal(err)
		}
	}
	cli.VolumeRemove(ctx, opts.DataVolume, true)
}
