# Milestone 1: Load balancer

**Status:** next · **Replaces:** Nginx Proxy Manager on the gateway

A load balancer built into Docktrine that routes TCP, UDP and HTTP traffic
by rules. It knows every app, environment, node and hostname already, so
routes are created, changed and removed as apps are deployed, with no
hand-made proxy hosts. It is built for performance and for redundant setups:
several instances, health-checked backends, and clones started on demand.

## Why

- **One less dependency.** Today the gateway runs Nginx Proxy Manager and
  Docktrine drives it through its API (`internal/npm`). NPM only does HTTP
  well, its state lives in its own database, and it can drift from what
  Docktrine thinks is deployed.
- **More than HTTP.** Databases (milestone 2), game servers, MQTT, SMTP,
  DNS and anything else on raw TCP or UDP can't go through NPM's proxy hosts
  today. Apps publish ports on nodes instead, with no failover.
- **Redundancy.** The gateway is a single point of failure, and one
  environment runs on one node. A real load balancer is the base for
  running an environment on several nodes and on several gateways.
- **Groundwork.** Managed databases need stable endpoints that follow the
  primary on failover. Blob storage needs one entry point in front of many
  nodes.

## Goals

- Route HTTP and HTTPS by hostname, path, header and method, and TCP and UDP
  by port, with TLS passthrough or termination (SNI for TCP).
- Generate routes from apps automatically: an environment's hostnames,
  published ports and ingress become routes without extra configuration.
  Custom rules sit next to the generated ones.
- Certificates: Let's Encrypt (HTTP-01 and DNS-01 for wildcards) and
  uploaded certificates, renewed automatically.
- Several backends per route: across replicas of an environment, across
  nodes, with health checks, weights, and draining during deploys.
- Run more than one instance, on the gateway and on nodes, sharing one
  configuration, and start a clone on demand when load or a failure calls
  for it.
- Fast: configuration changes apply without dropping connections, and the
  data path adds as little latency as possible.
- Visibility: per-route traffic, errors and latency in the dashboard, plus
  access logs.
- A migration path: import NPM's proxy hosts and certificates, run both
  side by side, then switch over.

## Non-goals (for now)

- A global, multi-region anycast network or a CDN.
- A full WAF. Basic rate limits and IP allow and deny lists are in scope.
- Replacing the per-node Traefik ingress in the first version. It can stay
  as the in-node router until the load balancer can reach containers
  directly.

## How it fits

| Today | With the load balancer |
| --- | --- |
| NPM proxy host per hostname, created through `internal/npm` | A route per hostname, generated from the environment |
| One ingress port per node behind NPM | The same, or the load balancer routes to containers directly |
| Publish a port on the node for raw TCP | A TCP or UDP route with a stable public port |
| DNS check against the gateway | DNS check against the load balancer's addresses |
| One gateway | One or more load balancer instances |

## Design sketch

- **Control plane in Docktrine.** Routes, backends, certificates and
  instances are stored in Docktrine's database. A route has a listener
  (protocol, port, hostnames), match rules, a backend pool and policies
  (timeouts, retries, rate limits, headers).
- **Data plane as a container Docktrine deploys.** Each instance is a
  container on the gateway or a node, deployed and upgraded like an app.
  It pulls its configuration from Docktrine, or Docktrine pushes it, and
  applies it without restarting.
- **Engine choice is open.** Candidates: Envoy (xDS API, L4 and L7, hot
  reload), HAProxy (fast, runtime API), Caddy (automatic TLS), or a custom
  Go proxy for full control. Benchmarks and the TLS story decide.
- **Generated routes.** On deploy, Docktrine computes the routes of each
  environment from its hostnames and ports, and diffs them against what the
  load balancer has, the same way it creates NPM proxy hosts today.
- **Redundancy.** Several instances share configuration. Failover between
  gateways can use a floating IP (keepalived/VRRP), DNS with health checks,
  or both. "Clone on demand" starts another instance from the same
  configuration on any node.

## Phases

1. HTTP and HTTPS routes generated from apps, certificates, side by side
   with NPM, import from NPM.
2. TCP and UDP routes, TLS passthrough, published ports as routes.
3. Several backends per route: environments on more than one node, health
   checks, draining during deploys.
4. Several instances, failover between gateways, clones on demand.
5. Remove NPM.

## Open questions

- Which engine, and do we embed it or run it as a sidecar container?
- Where does TLS end: on the gateway, or passthrough to nodes?
- How do instances get configuration: push from Docktrine, or pull with a
  watch? What happens when Docktrine is down? (Traffic must keep flowing.)
- How do we failover the public IP on hosts without floating IPs?
- What do custom rules look like in `docktrine.yaml`?
- Do environments on several nodes come with this milestone or after it?
