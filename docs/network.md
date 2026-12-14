# The private network

Docktrine can run one private WireGuard network for the gateway, your nodes
and itself. The gateway is its hub; nodes dial out to it, so they need no
open port, and they can change IP or sit behind NAT. The **Network** page
shows every member with its address, status, last handshake, endpoint and
traffic; `docktrine network` shows the same.

Statuses: **up** (a handshake in the last 3 minutes), **stale** (3 to 10),
**down** (over 10: a `network-member` alert), **asleep** instead of stale
or down for a node marked intermittent (no alert), **joining** before the
first handshake. A gateway whose agent stops or refuses its config raises
`network-hub`. Both alerts resolve by themselves.

## Rotating a node's key

Each member makes its own key; Docktrine only ever sees public keys.
`docktrine network rotate <node>` (or **Rotate key** on the Network page,
or MCP `rotate_keys`) gives a node a new one:

1. The node's agent makes the new key next to the old one.
2. The gateway swaps the node's peer to the new key (same address, same
   routes), and the node switches a few seconds later.
3. Once the gateway sees a handshake with the new key, it's the key. With
   none within a minute the node goes back to its old key, and within two
   the gateway does too, so the node stays reachable. The Network page
   shows why it failed.

A node that's asleep, stale or down can't be reached, so its rotation waits
(**key rotation pending**) and runs after its next handshake. To shut out a
key that may be stolen at once, don't rotate: remove the node (`docktrine
network leave`, or `docktrine nodes remove`), which takes its peer off the
gateway immediately. Only nodes' keys rotate for now.

## Playbooks for assistants

An assistant with the [MCP server](mcp.md) follows these. Moving a node,
removing a member and rotating keys need `network.manage`, and `confirm`
set to the node's name: ask the user first.

### Joining a node over the network

1. `list_network`: is the network on, and is the gateway up with its config
   applied (`hub.in_sync`, no `hub.error`)? If it's off, the user turns it
   on (`docktrine network enable --endpoint <name>`) and opens the UDP port
   on the gateway's firewall (`firewall` lists the commands).
2. A new machine: give the user the join command (`docktrine nodes join`);
   it joins over the network by default, with no inbound port on the node.
3. A node Docktrine already reaches over SSH: `join_network`. It checks SSH,
   Docker and the ingress over the tunnel before switching, and undoes
   everything if a check fails.
4. Check: `list_network` shows the node `up` with a recent handshake, and
   `node_health` answers.

### A node that went quiet

1. `list_network`: what's its status? **asleep** is an intermittent node
   that's away: nothing to do. **stale** may come back by itself (a
   handshake renews every two minutes); **down** is an alert.
2. Is it on at all? Ask the user whether the machine is running and online.
3. `endpoint` and `last_handshake_at`: where the gateway last saw it, and
   when. A node behind a NAT that changed address comes back by itself on
   its next keepalive.
4. The gateway: `hub.error` and `hub.state` in `list_network`, and
   `list_alerts` for `network-hub`. A gateway that isn't up strands every
   node.
5. The firewall: the gateway's (and its cloud provider's) must let the UDP
   port in, and the node must be able to send UDP out. The gateway's DNS
   name must still point at it: `check_dns` it.
6. A laptop or a home machine that sleeps: suggest `set_member` with
   `intermittent: true`, so it shows as asleep and stops alerting.

### Rotating keys

1. `list_network`: is the node `up`? If not, tell the user the rotation
   will wait until it's back.
2. With the user's go-ahead, `rotate_keys` (`confirm` = the node's name).
   It waits up to two minutes and says how it ended.
3. An error means no handshake with the new key: both sides went back to
   the old one, and the node is still reachable. Go through "A node that
   went quiet" (UDP blocked one way is the usual cause) before trying
   again.
4. A key that may be stolen: rotating isn't enough while the thief can
   still use the old one. Remove the member (`remove_member`, or remove the
   node) to cut it off at once, then join it again.
