import { VIEW_AS_HEADER, viewAsTarget, type ViewingAs } from "./viewas";
import { learn } from "./appKind";
import { confirmIdentity } from "./identity";
import type { PasskeyCredential, PasskeyOptions } from "./passkeys";

const API_BASE = "/api";
const API_KEY_STORAGE = "docktrine.apiKey";

// People sign in with a password (a session cookie). Signing in with an API
// key, kept in localStorage, remains for the first admin and for recovery.
export const auth = {
  getKey(): string | null {
    try {
      return localStorage.getItem(API_KEY_STORAGE);
    } catch {
      return null;
    }
  },

  setKey(key: string) {
    try {
      localStorage.setItem(API_KEY_STORAGE, key);
    } catch {
      // Storage unavailable; the key only lasts for this page load
    }
    memoryKey = key;
  },

  clearKey() {
    try {
      localStorage.removeItem(API_KEY_STORAGE);
    } catch {}
    memoryKey = null;
  },
};

let memoryKey: string | null = auth.getKey();

export interface Container {
  id: string;
  // The app and environment it belongs to, from its labels or, for one an
  // environment took over as it ran, from that environment; empty if none
  app?: string;
  env?: string;
  // Docker's name, with a leading slash
  name: string;
  image: string;
  created: string;
  status: string;
  state: {
    Status: string;
    Running: boolean;
    StartedAt: string;
    FinishedAt: string;
    ExitCode: number;
    OOMKilled?: boolean;
    Health?: { Status: string };
  };
  ports: Array<{
    PrivatePort: number;
    PublicPort?: number;
    Type: string;
    IP?: string;
  }> | null;
  labels: Record<string, string> | null;
  restarts?: number;
}

// A one-time command that turns a machine into a node
export interface NodeJoin {
  id: number;
  // Empty takes the machine's hostname
  name: string;
  ingress_port: number;
  address: string;
  base_url: string;
  status: "waiting" | "joining" | "joined" | "failed";
  server_name: string;
  error: string;
  created_by: string;
  created_at: string;
  expires_at: string;
  updated_at: string;
  // Only when just created
  token?: string;
  command?: string;
}

export interface Server {
  id?: number;
  name: string;
  host: string;
  description?: string;
  is_default?: boolean;
  // Where the gateway (NPM) forwards this node's traffic, e.g. the gateway
  // end of an SSH tunnel to the node's ingress
  ingress_host?: string;
  ingress_port?: number;
  // Its apps reach each other only by declared links (isolation's switch)
  isolated?: boolean;
  // Its containers can't open the node's own ports, but for declared ones
  ports_closed?: boolean;
  // The security profile a deploy needs host access to go below; docker: none
  minimum_profile?: ProfileName;
  created_at?: string;
  updated_at?: string;
}

export interface ServerHealth {
  reachable: boolean;
  error?: string;
  server_version?: string;
  os?: string;
  cpus?: number;
  memory_bytes?: number;
  containers?: number;
  containers_running?: number;
  images?: number;
  ingress?: string;
  // How the ingress reaches Docker: through the filter that only answers what
  // it needs, or its own socket until it's installed again. stopped: the
  // filter isn't running, so new containers get no routes. "" without one
  ingress_socket?: "" | "filtered" | "direct" | "stopped" | "unknown";
  // How it's published, to install it again the same way
  ingress_port?: number;
  ingress_bind?: string;
  // Docker saying its API is open to the network
  warnings?: string[];
}

export type DeploymentStatus = "pending" | "running" | "succeeded" | "failed";

// A compose stack read from a public Git repository at deploy time
export interface GitSource {
  repo: string;
  ref?: string;
  // The compose file, relative to the repository root
  path?: string;
  // The commit a deployment ran, recorded by the server
  commit?: string;
}

export type ProfileName = "docker" | "default" | "strict";

export interface SecurityProfile {
  // Empty for a service that keeps its stack's
  profile: ProfileName | "";
  user?: string;
  writable?: string[];
  pids?: number;
  cap_add?: string[];
  sandbox?: "gvisor" | "none";
  // Compose apps: services with settings of their own
  services?: Record<string, SecurityProfile>;
}

// The most memory and CPU an app may use; no limit where left out
export interface Resources {
  // As 512MB or 2GB
  memory?: string;
  cpus?: number;
  // Compose apps: each service's own, in place of the compose file's
  services?: Record<string, Resources>;
}

export interface Spec {
  app: string;
  environment: string;
  node: string;
  image?: string;
  compose?: string;
  source?: GitSource;
  // Run on the node before a stack from Git starts, e.g. ./install.sh
  setup?: { command: string; always?: boolean; force?: boolean };
  // "ui" for apps launched from the web UI; the CLI leaves it out
  origin?: string;
  expose?: { service: string; port: number };
  hostnames?: string[];
  port?: number;
  // Ports published on the server, as [address:]hostPort:containerPort[/udp]
  publish?: string[];
  env?: Record<string, string>;
  secrets?: string[];
  volumes?: string[];
  command?: string[];
  healthcheck?: string;
  // Keys from docktrine.yaml the form doesn't show, kept as they are
  nodes?: string[];
  replicas?: number;
  placement?: unknown;
  health?: unknown;
  drain?: string;
  http?: unknown;
  routes?: unknown[];
  // The security profile; what a deployment ran with
  security?: SecurityProfile;
  resources?: Resources;
  preview?: boolean;
  branch?: string;
  ttl?: string;
  // When deploys back up the volumes first; before setup commands when left out
  backup?: { before?: BackupPolicy; keep?: number };
  // Ports other apps reach at <environment>.<app>.internal, and who may
  private?: PrivateService[];
  // The private services this environment connects to, as app/environment
  uses?: string[];
  // The node's own ports its containers connect to, as 9100/tcp
  host_ports?: string[];
}

export interface PrivateService {
  port: number;
  protocol?: "tcp" | "udp";
  // Compose apps: the service; expose.service when empty
  service?: string;
  target?: number;
  // app/environment, app/preview (every preview) or app/* (all)
  allow?: string[];
}

// Links between apps and private services (docs/manifest.md, private: and uses:)
export interface LinkRef {
  app: string;
  environment: string;
}

// A live grant or revocation, given by someone who may deploy the provider.
// consumer.environment may be "preview" (every preview) or "*" (all)
export interface LinkDecision {
  consumer: LinkRef;
  provider: LinkRef;
  revoked: boolean;
  by?: string;
  at: string;
}

export type LinkState = "allowed" | "pending" | "revoked";
export type LinkReason = "no_provider" | "no_service" | "not_allowed";

// A consumer's uses: entry
export interface AppLink {
  consumer: LinkRef;
  provider: LinkRef;
  state: LinkState;
  reason?: LinkReason;
  // The provider's docktrine.yaml allows it
  in_file: boolean;
  ports: { port: number; protocol: string; allowed: boolean }[];
  // The grant or revocation that applies
  decision?: LinkDecision;
}

export interface LinksView {
  links: AppLink[];
  decisions: LinkDecision[];
  // Of the managed databases you can see
  databases: DatabaseLink[];
}

export interface LinkChange {
  decision: LinkDecision | null;
  links: AppLink[];
  pushed: string[];
  warnings: string[];
}

// A node's isolation report (GET /nodes/:name/isolation)
export interface IsolationTalk {
  consumer: LinkRef;
  provider: LinkRef;
  service?: string;
  protocol: string;
  port: number;
  // network: over the node's shared network; route: an old private route
  via: "network" | "route";
  route?: string;
  // The link, if the consumer uses the provider already; allowed means it
  // must connect by the service's name to keep working
  link?: LinkState;
}

export interface IsolationReport {
  node: string;
  isolated: boolean;
  // 0 when connections couldn't be sampled
  seconds: number;
  talks: IsolationTalk[];
  manifest: { environment: LinkRef; yaml: string }[];
  // Environments to deploy again before isolation goes on
  redeploy: LinkRef[];
  // Containers still on the shared network although isolation is on
  shared: string[];
  warnings: string[];
}

export interface IsolationResult {
  node: string;
  isolated: boolean;
  moved: string[];
  redeploy: LinkRef[];
  warnings: string[];
  pushed: string[];
}

// Who connects to a node's own ports (GET /nodes/:name/host-ports)
export interface NodePortConnection {
  // None for a container that isn't an app's
  environment?: LinkRef;
  containers: string[];
  // Docktrine's own container
  own: boolean;
  protocol: string;
  port: number;
  // The node's addresses they dialed
  addresses: string[];
  // The container behind the port, on a network the client is on too
  published_by?: string;
  // The client's address, when it's no container's
  client?: string;
  // Dropped, not answered
  refused: boolean;
  // Why closing the ports leaves it open; empty when it's cut off
  open?: "declared" | "resolver" | "load_balancer" | "own_network";
  // To a cloud's metadata address, which can't be declared
  metadata?: boolean;
}

export interface NodePortsReport {
  node: string;
  closed: boolean;
  // Docktrine's own networks, which closing leaves out
  left_out: { network: string; containers: string[] }[];
  // 0 when connections couldn't be sampled
  seconds: number;
  connections: NodePortConnection[];
  manifest: { environment: LinkRef; yaml: string }[];
  // Containers on the host's network, which reach every port
  host_network: string[];
  warnings: string[];
}

export interface NodePortsResult {
  node: string;
  closed: boolean;
  // What answered before, and again after
  checked: string[];
  warnings: string[];
}

// Checks of a machine (GET /nodes/:name/checks and /gateway/checks)
export interface MachineCheck {
  id: string;
  // failed is serious, with an alert; unknown never means fine
  status: "ok" | "warning" | "failed" | "unknown";
  title: string;
  detail?: string;
  // What to do about it
  fix?: string;
}

export interface CheckReport {
  // Empty for a gateway that isn't a node
  node: string;
  gateway: boolean;
  at: string;
  // The day the known versions of Docker and runc are from
  versions_date: string;
  // Why it couldn't be asked
  error?: string;
  checks: MachineCheck[];
}

// What runs on a node that there's something to say about (container-checks)
export interface RunningContainer {
  status: "looser" | "foreign" | "unknown";
  name: string;
  id: string;
  image: string;
  app?: string;
  environment?: string;
  service?: string;
  deployment?: number;
  // What it has that its deployment didn't give it, as in "is privileged"
  more: string[];
  // How it reaches the node, given or not
  reaches: string[];
  note?: string;
  fix?: string;
  accepted?: { container: string; image: string; reaches: string[]; reason: string; by: string; at: string };
}

export interface ContainerReport {
  node: string;
  at: string;
  error?: string;
  running: number;
  containers: RunningContainer[];
}

export interface NodeMinimum {
  node: string;
  // docker is none
  minimum: ProfileName;
  // The profile below is about
  profile: ProfileName;
  below: { app: string; environment: string; security?: SecurityProfile | null; what: string[]; unknown?: boolean }[];
}

// An environment's profile, and the latest try of another (GET .../security)
export interface SecurityView {
  app: string;
  environment: string;
  // What a deploy that doesn't name one gets
  security?: SecurityProfile | null;
  // Not there when nothing runs
  running?: SecurityProfile;
  nodes: { node: string; minimum: ProfileName; below: string[]; unknown?: boolean }[];
  trial?: SecurityTrial;
}

export interface SecurityTrial {
  id: number;
  state: "deploying" | "watching" | "going_back" | "kept" | "put_back" | "failed" | "unsure";
  security: SecurityProfile;
  previous: SecurityProfile;
  minutes: number;
  from_deployment_id: number;
  deployment_id: number;
  back_deployment_id?: number;
  until?: string;
  message?: string;
  reasons: { service?: string; text: string; add?: string }[];
  created_by: string;
  created_at: string;
  ended_at?: string;
}

export interface TryRequest {
  security: SecurityProfile;
  minutes?: number;
  anyway?: boolean;
  dry_run?: boolean;
}

// What trying a profile would do
export interface TryPlan {
  from: SecurityProfile;
  to: SecurityProfile;
  minutes: number;
  gap?: string;
  // Files it can write to now, and couldn't then
  volumes: { node: string; service?: string; volume: string; path: string; user: string; files: number; looked: number; example: string; owner: string }[];
  notes: string[];
  blocked: string[];
}

export interface QuarantineView {
  app: string;
  environment: string;
  quarantined: boolean;
  // Every node and the routes are done
  complete: boolean;
  quarantine?: {
    // lifting: over, but for nodes that weren't reached yet
    state: "on" | "deploying" | "lifting";
    reason?: string;
    by: string;
    at: string;
    lifted_by?: string;
    lifted_at?: string;
    // The clean deploy that ends it
    deployment_id?: number;
    routes_done: boolean;
    routes_error?: string;
    nodes: { server: string; done: boolean; error?: string; containers: { name: string; state: string }[] }[];
  };
  // What it could read, by name
  reads: {
    secrets_of: string;
    secrets: string[];
    databases: { database: string; secret: string }[];
    links: LinkRef[];
    node: string[];
    // node is all of it
    node_known: boolean;
  };
}

export type BackupPolicy = "setup" | "upgrade" | "never";

// The load balancer (docs/routes.md)
// The most requests one visitor makes to a path in some time (Go's "1m0s")
export interface RateLimit {
  path?: string;
  methods?: string[];
  requests: number;
  per: string;
  mode: FirewallMode;
}

export interface LBRoute {
  id: number;
  name: string;
  kind: "http" | "tcp" | "udp";
  hostnames: string[];
  // tcp and udp: the gateway port they take
  listen_port?: number;
  match: { path_prefixes?: string[]; methods?: string[]; headers?: Record<string, string[]> };
  // backup: used only when every other backend is down
  backends: { address: string; weight?: number; backup?: boolean }[];
  tls: string;
  options: {
    websockets?: boolean;
    max_body_size?: number;
    response_timeout?: string;
    hsts?: boolean;
    compression?: boolean;
    redirect?: { to: string; keep_path?: boolean; code?: number };
    // Passwords go in, never come back
    basic_auth?: { username: string; password?: string }[];
    allow_ips?: string[];
    deny_ips?: string[];
    // http: most requests per visitor; per is "1m"
    rate_limits?: RateLimit[];
    // tcp and udp
    proxy_protocol?: "off" | "v1" | "v2";
    // Only on the WireGuard network: hostnames for its devices, ports at the
    // gateway's private address
    private?: boolean;
    // A private service (private: in docktrine.yaml): the address and port
    // apps connect to, which lead to listen_port
    service?: string;
    idle_timeout?: string;
    starttls?: string;
    alpn?: string[];
    // Several backends (phase 4); any of these also turns on passive
    // checks and retries
    health?: { path?: string; port?: number; interval?: string; timeout?: string; fall?: number; rise?: number; status?: string };
    balance?: "round_robin" | "least_conn" | "random_two" | "first";
    sticky?: "off" | "cookie" | "client_ip";
    retries?: { methods?: string[]; duration?: string };
    max_requests?: number;
    close_if_unhealthy?: boolean;
    [k: string]: unknown;
  };
  priority: number;
  source: "generated" | "custom" | "system" | "imported" | "database";
  enabled: boolean;
  created_at: string;
  updated_at: string;
  // A generated route's environment
  app?: string;
  env?: string;
  // http: its own firewall settings; what it leaves out follows the default
  firewall?: Firewall;
}

// The web application firewall (docs/firewall.md#settings). On a route,
// fields left out follow the default in the load balancer's settings.
export type FirewallMode = "off" | "detect" | "block";
export interface Firewall {
  mode?: FirewallMode;
  // The Core Rule Set's paranoia level, 1 to 4
  paranoia?: number;
  // Bytes of a request body inspected
  body_limit?: number;
  // Bodies over the limit: uploads and others (JSON, forms, XML)
  over_limit?: { uploads?: "pass" | "refuse"; others?: "pass" | "refuse"; upload_types?: string[] };
  // Routes only
  exclusions?: FirewallExclusion[];
  // Virtual patches the route doesn't run, by ID; routes only
  patches_off?: string[];
}

// GET /firewall/patch-set: the virtual patch set the gateway gets
export interface PatchSetChanges {
  added: string[];
  removed: string[];
  changed: string[];
}

export interface PatchSetRow {
  id: number;
  version: string;
  previous: string;
  changes: PatchSetChanges;
  status: "applied" | "refused";
  error?: string;
  fetched_at: string;
}

export interface PatchSetView {
  // "bundled" for the image's own, or the published set's date
  version: string;
  current: PatchSetRow | null;
  // What the gateway says it runs, when it has said
  running?: string;
  updates: boolean;
  last_check: { at: string; result: string; newest?: string; error?: string } | null;
  history: PatchSetRow[];
}

// GET /firewall/patches: the virtual patches the gateway runs
// CVE findings: the scans of the images environments run
export interface FindingCounts {
  critical: number;
  high: number;
  medium: number;
  low: number;
  unknown: number;
  exploited: number;
  fixable: number;
  alerting: number;
  patched: number;
}

export interface Finding {
  vuln_id: string;
  severity: "CRITICAL" | "HIGH" | "MEDIUM" | "LOW" | "UNKNOWN";
  pkg_name: string;
  pkg_type?: string;
  installed_version: string;
  fixed_version?: string;
  status?: string;
  title?: string;
  url?: string;
  kev?: { added: string; ransomware?: boolean };
  epss?: number;
  percentile?: number;
  services?: string[];
  images: string[];
  patch?: string;
  // The environment's acceptance of its risk, while active
  accepted?: RiskAcceptance;
}

// Deploy holds: an environment that refuses images with a critical or
// exploited vulnerability with a fix, unless its risk is accepted
export interface RiskAcceptance {
  id: number;
  vuln_id: string;
  reason: string;
  accepted_by: string;
  accepted_at: string;
  expires_at: string;
  revoked_by?: string;
  revoked_at?: string;
}

export interface DeployHold {
  enabled: boolean;
  changed_by?: string;
  changed_at?: string;
  scanning: boolean;
  acceptances: RiskAcceptance[];
  history?: RiskAcceptance[];
}

// Where the registry's image scanner stands
export interface ScannerStatus {
  running: boolean;
  // When Trivy's database in use was built; absent before the first
  db_updated_at?: string;
  db_attempted_at?: string;
  db_error?: string;
  // The registry's images: all, scanned at least once, last scan failed
  images: number;
  scanned: number;
  failed: number;
  // When what failed is tried again
  retry_at?: string;
}

export interface FindingsHead {
  scanning: boolean;
  scanner?: ScannerStatus;
  feeds?: { kev_version?: string; epss_date?: string; fetched_at?: string; attempted_at: string; error?: string };
}

export interface RunningImage {
  deployment_id: number;
  service?: string;
  image: string;
  platform?: string;
  digest?: string;
  recorded_at: string;
  scan?: { scanned_at?: string; attempted_at?: string; error?: string; os?: string; critical: number; high: number; medium: number; low: number; unknown: number };
}

export interface EnvFindings extends FindingsHead {
  app: string;
  env: string;
  images: RunningImage[];
  counts: FindingCounts;
  findings: Finding[];
  more: number;
  hold: DeployHold;
}

export interface FindingsOverview extends FindingsHead {
  environments: { app: string; env: string; images: number; scanned: number; counts: FindingCounts }[];
  findings: (Finding & { app: string; env: string })[];
  more: number;
}

export interface FindingFilter {
  severity?: string;
  exploited?: boolean;
  fixable?: boolean;
  alerting?: boolean;
  limit?: number;
}

function findingQuery(f: FindingFilter): string {
  const q = new URLSearchParams();
  if (f.severity) q.set("severity", f.severity);
  for (const k of ["exploited", "fixable", "alerting"] as const) if (f[k]) q.set(k, "true");
  if (f.limit !== undefined) q.set("limit", String(f.limit));
  return q.toString();
}

export interface WAFPatch {
  id: string;
  cves: string[];
  title: string;
  software: string;
  versions: string[];
  fixed?: string[];
  advisory?: string;
}

// GET /firewall/local-patches: the patches added to this install only
export interface PatchTestCount {
  total: number;
  ok: number;
}

export interface LocalPatch {
  id: string;
  file: WAFPatch & {
    sources: { kind: "advisory" | "request-template" | "rule"; url: string; licence?: string; note?: string }[];
    rules: string;
  };
  enabled: boolean;
  // Still only logs, until detect_until
  detect: boolean;
  detect_until: string;
  promoted_at?: string;
  // Its test when it was added
  test?: { passed: boolean; caught: PatchTestCount; pass: PatchTestCount; corpus: PatchTestCount; tested_at: string };
  added_by: string;
  added_at: string;
}

// What switching one on or off, or removing it, changes
export interface LocalPatchPlan {
  action: "add" | "enable" | "disable" | "remove" | "none";
  routes: { id: number; name: string; mode: FirewallMode }[];
  warning?: string;
  loaded: boolean;
}

// A rule turned off on a route, everywhere or under a path prefix
export interface FirewallExclusion {
  rule: number;
  path?: string;
}

// GET /firewall/events: newest first
export interface WAFEvent {
  id: number;
  gateway: string;
  time: string;
  request_id: string;
  route_id: number | null;
  environment_id?: number;
  client: string;
  method: string;
  host: string;
  path: string;
  // 0: a body over the limit, 429: a rate limit, 403: a new ban
  rule_id: number;
  message: string;
  severity?: string;
  variable?: string;
  value?: string;
  action: "blocked" | "would_block" | "logged";
  over_limit?: "pass" | "refuse";
  // How it was answered (0: refused), the visitor's ordinary requests before
  // it, and whether it had a cookie or Authorization. Null: not known
  status: number | null;
  client_ok: number | null;
  credentials: boolean | null;
  route_name?: string;
  app?: string;
  env?: string;
  // API paths
  links: { route?: string; logs?: string };
}

export interface WAFEventFilter {
  route?: number;
  rule?: number;
  client?: string;
  action?: string;
  app?: string;
  env?: string;
  since?: string;
  until?: string;
}

// An exclusion a route may need, from what its firewall refused
export interface FirewallSuggestion {
  rule: number;
  message: string;
  // Empty: all over the route
  path: string;
  answer: "likely" | "unclear" | "left_alone";
  exclusion: FirewallExclusion | null;
  for: string[];
  against: string[];
  requests: number;
  visitors: number;
  customers: number;
  sessions: number;
  // Requests nobody knows this of: an older gateway sent no evidence
  unknown: number;
  methods: string[];
  variables: string[];
  paths: string[];
  path_count: number;
  also: string[];
  also_count: number;
  joined: boolean;
  first: string;
  last: string;
}

// One somebody said isn't the app's
export interface PutAwaySuggestion {
  rule: number;
  path: string;
  reason: string;
  put_away_by: string;
  put_away_at: string;
}

export interface RouteSuggestions {
  route_id: number;
  route_name: string;
  app?: string;
  env?: string;
  // "ui": launched from the web UI, so it has no docktrine.yaml yet
  origin?: string;
  mode: FirewallMode;
  since: string;
  events: number;
  // There were more, older ones
  cut: boolean;
  unknown: number;
  over_limit: number;
  exclusions: FirewallExclusion[];
  likely: number;
  unclear: number;
  left_alone: number;
  suggestions: FirewallSuggestion[];
  put_away: PutAwaySuggestion[];
}

export type WAFGroupBy = "rule" | "route" | "client";
export interface WAFEventCount {
  key: string;
  events: number;
  blocked: number;
  requests: number;
  first: string;
  last: string;
  message?: string;
  route_name?: string;
  app?: string;
  env?: string;
}

// An app route's load balancing (GET/PATCH /routes/{id}/balancing)
export interface Balancing {
  balance?: "round_robin" | "least_conn" | "random_two" | "first";
  sticky?: "off" | "cookie" | "client_ip";
  max_requests?: number;
  retries?: { methods?: string[]; duration?: string };
  health?: { interval?: string; timeout?: string; fall?: number; rise?: number; status?: string };
  drain?: string;
}

export interface BalancingPlan {
  app: string;
  env: string;
  route_id: number;
  // What applies now and what docktrine.yaml says, defaults filled in
  settings: Required<Balancing>;
  file: Required<Balancing>;
  // Only what differs, and those keys ("health.interval")
  changed: Balancing;
  keys: string[];
  // Keeps it in docktrine.yaml
  yaml?: string;
  by?: string;
  at?: string;
  action?: "update" | "none";
  before?: LBRoute;
  route?: LBRoute;
  dry_run: boolean;
  loaded: boolean;
  notes: string[];
}

// GET /routes/state: every enabled route's backends and traffic now.
// null is "not measured", never 0 (docs/routes.md#health-and-traffic).
export interface BackendState {
  address?: string;
  weight?: number;
  backup?: boolean;
  state: "healthy" | "unhealthy" | "draining" | "not_checked" | "unknown";
  error?: string;
  takes_traffic: boolean | null;
  in_flight: number | null;
  requests: number | null;
  errors_5xx: number | null;
  node?: string;
  replica?: { ordinal: number; state: string; extra?: boolean; node_status?: string; lost?: boolean };
}

export interface RouteTraffic {
  measured: boolean;
  why?: string;
  seconds: number;
  requests: number | null;
  errors_4xx: number | null;
  errors_5xx: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
  connections: number | null;
}

export interface RouteState {
  id: number;
  name: string;
  kind: "http" | "tcp" | "udp";
  backends: BackendState[];
  traffic: RouteTraffic;
  // Its backups take the traffic; null when that isn't known
  on_backups: boolean | null;
  // Why the load balancer can't use them
  backups_unused?: string;
}

export interface RoutesState {
  at: string;
  error?: string;
  routes: RouteState[];
}

export interface TrafficPoint {
  at: string;
  requests: number | null;
  errors_4xx: number | null;
  errors_5xx: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
  connections: number | null;
}

export interface TrafficHistory {
  route_id: number;
  since: string;
  step_seconds: number;
  points: TrafficPoint[];
  total: TrafficPoint;
}

// GET /routes/traffic: hourly counts over a day, for the list's sparklines
export interface RouteSparklines {
  since: string;
  step_seconds: number;
  routes: { id: number; counts: (number | null)[]; errors_5xx?: (number | null)[] }[];
}

export interface RoutePlan {
  action: "create" | "update" | "delete" | "none";
  route?: LBRoute;
  before?: LBRoute;
  certificates?: string[];
  // tcp and udp: gateway ports the change opens and closes, as tcp/5432
  open_ports?: string[];
  close_ports?: string[];
  dry_run: boolean;
  // http: the firewall the route runs with the change
  firewall?: Firewall;
  // http, turning block mode on: what it would have refused in the last 7
  // days, from the events it logged in detect
  block_preview?: { since: string; requests: number; rules: WAFEventCount[] };
  loaded: boolean;
  warning?: string;
}

// POST /routes/test with tcp://host:port or udp://:port
export interface PortTest {
  url: string;
  kind: "tcp" | "udp";
  port: number;
  sni?: string;
  matched: boolean;
  route?: LBRoute;
  rule_hostname?: string;
  why: string;
  // With connect: the backends dialed, and the TLS handshake through the gateway
  connect?: {
    backends?: { address: string; ok: boolean; error?: string; ms: number }[];
    certificate?: ServedCertificate;
    note?: string;
  };
}

export interface LBPortStatus {
  port: string;
  routes: string[];
  state: "open" | "failed" | "unmanaged" | "taken" | "not loaded";
  // Open on the WireGuard network only
  private?: boolean;
  held_by?: string;
  message?: string;
}

export interface RouteTest {
  url: string;
  hostname: string;
  path: string;
  matched: boolean;
  route?: LBRoute;
  rule_hostname?: string;
  rule_path_prefix?: string;
  why: string;
}

export interface HostnameMove {
  hostname: string;
  to: "lb" | "npm";
  changed: boolean;
  route?: string;
  with?: string[];
  loaded: boolean;
  warning?: string;
  certificates?: string[];
  dry_run: boolean;
}

export interface NPMImportHost {
  npm_id: number;
  hostnames: string[];
  forward: string;
  status: "app" | "import" | "exists" | "flagged" | "skipped";
  app?: string;
  env?: string;
  route?: string;
  route_id?: number;
  flags?: string[];
  notes?: string[];
  on_lb: string[];
}

export interface NPMImportPlan {
  hosts: NPMImportHost[];
  created: number;
  dry_run: boolean;
}

export interface LBConfigVersion {
  id: number;
  instance_id: number;
  config_json?: string;
  hash: string;
  cause: string;
  accepted?: boolean | null;
  error?: string;
  created_at: string;
}

export interface LBStatus {
  mode: "off" | "live" | "paused" | "reverted" | "safe";
  router: "npm" | "lb";
  npm?: string;
  container: string;
  image: string;
  want_image: string;
  container_state: string;
  running_hash?: string;
  want_hash?: string;
  in_sync: boolean;
  pinned?: LBConfigVersion;
  last?: LBConfigVersion;
  error?: string;
  // tcp and udp routes: the gateway's firewall and the ports routes listen on
  firewall?: string;
  ports?: LBPortStatus[];
  // The WireGuard network's CIDR while it's on: routing to an address in it
  // needs network.route
  network?: string;
}

export interface LBSettings {
  router: "npm" | "lb";
  acme_email: string;
  acme_ca: string;
  unknown_host: "404" | "reject";
  nosni_default: "reject" | "default";
  npm_http?: string;
  npm_https?: string;
  http3: boolean;
  default_certificate_id?: number;
  dns_provider: string;
  dns_token_set: boolean;
  dns_wildcards: string[] | null;
  // Ports apps may ask for TCP and UDP routes on, e.g. "5432,27015-27030"
  app_ports?: string;
  // The firewall's default for HTTP routes that don't set their own
  firewall: Firewall;
  // A body limit for the gateway's CPUs and memory, never applied by itself
  firewall_suggestion?: { bytes: number; cpus: number; memory_bytes: number; reason: string };
  firewall_events: { days?: number; events?: number };
  // Proxies in front of the gateway, whose X-Forwarded-For counts
  trusted_proxies: string[];
  bans: BanSettings;
}

// When visitors who keep being refused are banned; times like "10m0s"
export interface BanSettings {
  enabled: boolean;
  hits: number;
  window: string;
  first: string;
  longest: string;
  // Never refused: addresses and CIDRs
  allow: string[];
  own_hostnames: boolean;
}

// GET /firewall/bans: those that aren't over, the latest first
export interface BanList {
  settings: BanSettings;
  // Why nobody is banned although bans are on
  unused?: string;
  bans: Ban[];
  total: number;
}

export interface Ban {
  // An IPv4 address, or an IPv6 /64
  address: string;
  since: string;
  until: string;
  // 0 for a manual one
  count: number;
  reason: string;
  route_id?: number;
  route_name?: string;
  request_id: string;
  manual: boolean;
  created_by?: string;
  // The gateway doesn't have it yet
  pending: boolean;
}

// PATCH /lb/settings: dns_token is write-only ("" removes it), and
// default_certificate_id 0 means none
export type LBSettingsChange = Partial<Omit<LBSettings, "default_certificate_id" | "firewall_suggestion">> & {
  dns_token?: string;
  default_certificate_id?: number;
};

export interface LBCertificate {
  id: number;
  name: string;
  domains: string[];
  cert_pem: string;
  expires_at: string;
  created_at: string;
}

export interface ServedCertificate {
  hostname: string;
  // The gateway port it was checked on: 443, or a tcp route's
  port?: number;
  issuer?: string;
  names?: string[];
  not_before: string;
  not_after: string;
  certificate_id?: number;
  missing?: boolean;
  error?: string;
  checked_at: string;
}

export interface LBCertificates {
  uploaded: LBCertificate[];
  default_certificate_id?: number;
  dns_wildcards: string[];
  served: ServedCertificate[];
}

export interface AlertRow {
  id: number;
  kind: string;
  subject: string;
  severity: "warning" | "critical";
  message: string;
  first_seen: string;
  last_seen: string;
  resolved_at?: string;
}

// A channel alerts are sent to. Its secrets' values are never returned
export type ChannelFormat = "json" | "discord" | "slack" | "ntfy";
export type AlertSeverity = "info" | "warning" | "critical";

export type MailSecurity = "starttls" | "tls" | "none";

export interface Heartbeat {
  on: boolean;
  // The server its url is on; this and what follows only when it's on
  host?: string;
  every_minutes?: number;
  last_attempt?: string;
  last_success?: string;
  next_ping?: string;
  failures?: number;
  failing: boolean;
  last_error?: string;
}

export interface AlertChannel {
  id: number;
  name: string;
  type: "webhook" | "email";
  // A webhook: format, and host, the server its url is on. Email: the mail
  // server's host, port, security, username, and from and to
  settings: Partial<Record<"host" | "port" | "from" | "to" | "username", string>> & { format?: ChannelFormat; security?: MailSecurity };
  // Empty: every kind
  kinds: string[];
  min_severity: AlertSeverity;
  enabled: boolean;
  secrets_set: string[];
  failing: boolean;
  last_delivery?: AlertDelivery;
  // Secrets Docktrine made, in the answer to a save only
  new_secrets?: Record<string, string>;
}

export interface AlertDelivery {
  id: number;
  message_id: string;
  kind: string;
  title: string;
  status: "pending" | "sent" | "failed" | "cancelled";
  attempts: number;
  failures: number;
  last_error?: string;
  created_at: string;
  next_attempt: string;
  finished_at?: string;
}

export interface AlertChannelList {
  channels: AlertChannel[];
  kinds: { kind: string; description: string }[];
}

export interface AlertChannelInput {
  name?: string;
  type?: AlertChannel["type"];
  settings?: AlertChannel["settings"];
  secrets?: Record<string, string>;
  kinds?: string[];
  min_severity?: AlertSeverity;
  enabled?: boolean;
}

// The private WireGuard network (no keys: they never leave the API)
export type MemberStatus = "joining" | "up" | "stale" | "down" | "asleep" | "leaving";

export interface NetworkMember {
  id: number;
  kind: "gateway" | "docktrine" | "node";
  // The node's name; empty for the gateway and Docktrine
  server?: string;
  address: string;
  status: MemberStatus;
  intermittent: boolean;
  mtu?: number;
  last_handshake_at?: string;
  endpoint?: string;
  rx_bytes: number;
  tx_bytes: number;
  rotation?: "pending" | "switching";
  rotation_started_at?: string;
  rotation_error?: string;
  created_at: string;
}

// Someone's own machine on the network (no key)
export interface NetworkDevice {
  id: number;
  name: string;
  owner: string;
  address: string;
  // joining, up, stale, asleep (away, no alert) or expired
  status: string;
  last_handshake_at?: string;
  endpoint?: string;
  rx_bytes: number;
  tx_bytes: number;
  // None: it doesn't expire
  expires_at?: string;
  // Expires within 7 days, or has
  expires_soon: boolean;
  temporary: boolean;
  created_at: string;
}

// A device's config but its private key, which the browser adds
export interface DeviceConfig {
  address: string;
  mtu: number;
  gateway_public_key: string;
  endpoint: string;
  allowed_ips: string[];
  persistent_keepalive: number;
  dns?: string[];
}

export interface NetworkHub {
  container: string;
  image: string;
  want_image: string;
  state: string;
  mode: string;
  listen_port?: number;
  in_sync: boolean;
  warnings: string[];
  error?: string;
}

export interface NetworkView {
  enabled: boolean;
  network: { cidr: string; listen_port: number; endpoint: string; mtu: number; keepalive: number; device_expiry_days: number } | null;
  members: NetworkMember[];
  hub: NetworkHub | null;
  firewall: string[] | null;
}

// Importing from Portainer: a plan to review, then a run that applies it
export interface ImportEndpoint {
  id: number;
  name: string;
  type: string;
  engine_id?: string;
  hostname?: string;
  server?: string;
  matched_by?: string;
  problem?: string;
  notes?: string[];
}

export interface ImportVolume {
  name: string;
  driver: string;
  created_at?: string;
  mountpoint?: string;
  anonymous?: boolean;
  containers: string[];
  targets: string[];
}

export interface ImportItem {
  key: string;
  kind: "stack" | "container";
  name: string;
  endpoint: string;
  server?: string;
  status: "ready" | "refused" | "imported";
  reasons?: string[];
  imported_as?: string;
  app: string;
  environment: string;
  project: string;
  spec?: Spec;
  secret_keys: string[] | null;
  containers: { id: string; name: string; service?: string; image: string; state: string }[] | null;
  volumes: ImportVolume[] | null;
  binds: { source: string; target: string; read_only?: boolean; container: string }[] | null;
  hostnames: { host: string; service?: string; port?: number; from: string; used: boolean }[] | null;
  changes: string[] | null;
  warnings: string[] | null;
}

export interface ImportPlan {
  id: string;
  created_at: string;
  expires_at: string;
  source: { url: string; version: string; instance_id: string };
  endpoints: ImportEndpoint[];
  items: ImportItem[];
  notes: string[] | null;
}

export type ImportMode = "adopt" | "redeploy";

export interface ImportSelection {
  key: string;
  app?: string;
  environment?: string;
  mode?: ImportMode;
  hostnames?: string[];
  secret_keys?: string[];
}

export interface ImportRunItem {
  key: string;
  name: string;
  kind: string;
  app: string;
  environment: string;
  mode: ImportMode;
  status: "pending" | "checking" | "adopting" | "backing_up" | "deploying" | "done" | "failed";
  message?: string;
  volumes: string[] | null;
  adopted_as?: number;
  backup_id?: number;
  deployment_id?: number;
  log: string[] | null;
}

export interface ImportRun {
  id: string;
  plan_id: string;
  source: string;
  status: "running" | "succeeded" | "failed";
  created_by: string;
  started_at: string;
  finished_at?: string;
  skip_backup: boolean;
  items: ImportRunItem[];
}

export interface BackupItem {
  kind: "volume" | "stack";
  // The volume, or the stack directory's path on the server
  name: string;
  file: string;
  size: number;
  archive_size: number;
}

export interface SkippedMount {
  type: string;
  source: string;
  target: string;
  container?: string;
  reason: string;
}

export interface Backup {
  id: number;
  app: string;
  environment: string;
  server: string;
  // Its directory on the server
  path: string;
  // Reads after "since"
  reason: string;
  status: "running" | "succeeded" | "failed";
  message?: string;
  // What ran when it was taken
  deployment_id?: number;
  spec?: Spec;
  // The deploy that took it
  triggered_by?: number;
  items: BackupItem[];
  skipped: SkippedMount[];
  size: number;
  created_by?: string;
  created_at: string;
  finished_at?: string;
  restored_at?: string;
}

export interface BackupList {
  backups: Backup[];
  // The environment's directory on the server
  dir: string;
  // How many the server keeps by default
  keep: number;
  // A backup or restore in progress
  busy?: string;
}

export interface Environment {
  id: number;
  app: string;
  name: string;
  server: string;
  is_preview: boolean;
  branch?: string;
  expires_at?: string;
  current_deployment_id?: number;
  // Set when the environment took over running containers from an import
  adoption?: {
    from: string;
    source: string;
    project: string;
    kind: "compose" | "image";
    volumes?: string[];
    at: string;
  };
  // Replicas wanted, and where they run (one per node)
  replicas?: number;
  replica_list?: Replica[];
  // The profile of deploys that don't name one
  security?: SecurityProfile;
  quarantine?: "on" | "deploying" | "lifting";
  created_at: string;
  updated_at: string;
}

export interface Replica {
  ordinal: number;
  server: string;
  // pending, starting, running, draining, stopping, stopped, failed, lost
  state: string;
  // The gateway's checks: unknown, healthy or unhealthy
  health: string;
  health_at?: string;
  deployment_id?: number;
  pinned: boolean;
  // On an intermittent node, on top of the count
  extra?: boolean;
  // Its node on the WireGuard network: up, stale, down, asleep
  node_status?: string;
  // Since when its node is lost
  lost_at?: string;
  created_at: string;
  updated_at: string;
}

// Where a scale puts each replica, and which stop
export interface ScaleResult {
  schedule: {
    replicas: { ordinal: number; server: string; pinned: boolean; extra?: boolean; new: boolean }[];
    remove: { ordinal: number; server: string }[];
    // On nodes that are lost or asleep: removed, or updated, once they're back
    lost?: { ordinal: number; server: string }[];
    waiting?: { ordinal: number; server: string }[];
    candidates: string[];
    skipped?: Record<string, string>;
  };
  deployment?: Deployment;
  dry_run: boolean;
}

// What destroying an environment did. Purging keeps volumes the
// environment took over from an import; remove_kept_command removes them.
export interface DestroyResult {
  message: string;
  server: string;
  removed_volumes: string[];
  kept_volumes: string[];
  remove_kept_command?: string;
}

export interface Deployment {
  id: number;
  environment_id: number;
  app: string;
  environment: string;
  image: string;
  spec: Spec | null;
  status: DeploymentStatus;
  message?: string;
  log?: string;
  created_by?: string;
  created_at: string;
  finished_at?: string;
}

// Whether what an environment runs has a newer version: a new commit on
// its Git ref, or a tag that points to a new image
export interface UpdateInfo {
  // The deployment it compared against, which is the one running
  deployment_id: number;
  status: "current" | "available" | "pinned" | "error";
  git?: {
    repo: string;
    ref?: string;
    // "default" is the remote's default branch
    ref_kind: "branch" | "tag" | "default" | "commit";
    current: string;
    latest?: string;
    // Commits ahead of what runs; absent when not known
    behind?: number;
    compare_url?: string;
    update: boolean;
  };
  images?: {
    service?: string;
    image: string;
    current?: string;
    latest?: string;
    update: boolean;
    error?: string;
  }[];
  error?: string;
  checked_at: string;
  next_check_at: string;
  // The setup command updating runs again, e.g. ./install.sh
  setup?: string;
}

export interface AppSummary {
  environment: Environment;
  // The last dozen deployments, oldest first
  history: { id: number; status: DeploymentStatus; created_at: string }[];
  latest_deployment?: Deployment;
  current_deployment?: Deployment;
  update?: UpdateInfo;
}

export interface ContainerStatus {
  id: string;
  name: string;
  service?: string;
  image: string;
  state: string;
  status: string;
  deployment: number;
}

// What a container uses now and may use; a limit of 0 is none. Without
// memory_bytes or cpus it isn't running, or couldn't be measured
export interface ContainerUse {
  id: string;
  service?: string;
  memory_limit_bytes: number;
  cpu_limit: number;
  memory_bytes?: number;
  // 0.5 is half a CPU
  cpus?: number;
}

export interface EnvironmentDetail {
  environment: Environment;
  deployments: Deployment[];
  hostnames: string[];
  // Its load balancer routes are written but not loaded yet
  routes_pending?: boolean;
  // Its HTTP route's firewall, when it has a route on the load balancer
  firewall?: {
    route_id: number;
    // What the route runs: docktrine.yaml's http.firewall over the default
    firewall: Firewall;
    from: "docktrine.yaml" | "default";
    // The gateway's image has no firewall yet
    unused?: boolean;
    // docktrine.yaml's http.rate_limits, and whether the image has none yet
    rate_limits?: RateLimit[];
    rate_limits_unused?: boolean;
  };
  containers?: ContainerStatus[];
  containers_error?: string;
  // Whether it runs anything updates can be checked for
  update_checkable?: boolean;
  update?: UpdateInfo;
}

export interface StackPort {
  target: number;
  // Published on the node, e.g. "9000" or "$SENTRY_BIND"
  published?: string;
}

export interface StackService {
  name: string;
  image?: string;
  build?: boolean;
  ports: StackPort[];
  // The compose file's own limits
  memory_bytes?: number;
  cpus?: number;
  // It only runs with one of these on
  profiles?: string[];
}

export interface StackVariable {
  name: string;
  // What applies when it isn't set
  default?: string;
  has_default?: boolean;
  // A starting value from .env.example
  suggested?: string;
  required?: boolean;
  secret?: boolean;
  description?: string;
}

export interface StackInfo {
  compose_file?: string;
  // Offered when the repository root has no compose file
  compose_files?: string[];
  commit?: string;
  services?: StackService[];
  variables?: StackVariable[];
  service?: string;
  port?: number;
  // A setup command suggested from the repository's install script
  setup?: string;
  // What it needs of the server, for the preflight checks
  requirements?: Requirements;
  // What the file gives its services beyond each security profile
  beyond?: Record<string, string[]>;
  // It runs a service in gVisor
  sandbox?: boolean;
}

export interface Requirements {
  // The script the minimums come from, e.g. install/_min-requirements.sh
  source?: string;
  // The first whose condition holds applies
  variants?: { when?: { variable: string; value: string; not?: boolean }; memory_mb?: number; cpus?: number }[];
  docker_version?: string;
  reserved_memory_mb?: number;
  reserved_cpus?: number;
}

export interface PreflightRequest {
  node: string;
  app: string;
  environment: string;
  hostnames?: string[];
  requirements?: Requirements;
  // Published ports as the compose file writes them
  ports?: { service: string; published: string }[];
  // Values variables will have; secrets are left out
  variables?: Record<string, string>;
  // For the node's security minimum: it's a compose app, and what its file
  // gives beyond each profile
  stack?: boolean;
  beyond?: Record<string, string[]>;
  // The stack runs a service in gVisor
  sandbox?: boolean;
  security?: SecurityProfile;
  resources?: Resources;
  // The services that have profiles, and which
  profiles?: Record<string, string[]>;
}

export type CheckStatus = "ok" | "info" | "warning" | "failed";

export interface Check {
  id: string;
  status: CheckStatus;
  title: string;
  detail?: string;
}

// A managed PostgreSQL server (docs/roadmap/managed-databases.md)
export type DatabaseState = "creating" | "running" | "starting" | "stopping" | "stopped" | "destroying" | "destroyed" | "failed";

export interface ManagedDatabase {
  id: number;
  name: string;
  engine: string;
  // The major version; image has the minor one
  version: string;
  image: string;
  memory_mb: number;
  // 0 for no limit
  cpus: number;
  state: DatabaseState;
  message?: string;
  created_by: string;
  created_at: string;
  // Beside the primary: one that is being restored, or, until that is
  // confirmed, the one it replaced (retired)
  instances: DatabaseInstance[];
  // The newest minor version, when that isn't what it has
  upgrade?: DatabaseUpgrade;
}

export interface DatabaseInstance {
  number: number;
  server: string;
  role: string;
  volume: string;
  restored_to?: string;
  retired_at?: string;
  // Of a replica, as it was when it was last looked at
  state?: "copying" | "streaming" | "catching-up" | "stopped" | "unreachable" | "no-primary" | "lost" | "outdated";
  message?: string;
  // How far it's behind, measured at lag_at. Left out when it's 0
  lag_bytes?: number;
  lag_seconds?: number;
  lag_at?: string;
  streamed_at?: string;
  // What the primary keeps of its log for it, and at how much it gives up
  held_bytes?: number;
  held_limit?: number;
  // The replicas' name leads to it
  reads?: boolean;
  // Of an old primary that was replaced by force: not seen stopped yet, stopped,
  // or only its data is left
  fence?: "pending" | "stopped" | "kept";
}

// What promoting a replica would do
export interface PromotionPlan {
  checks: Check[];
  from: string;
  node: string;
  // The primary can't be asked to stop, so it takes force; and why
  force: boolean;
  why?: string;
  apps: string[];
}

export interface DatabaseUpgrade {
  version: string;
  // An address: what changed in it
  notes: string;
  // Why it can't be taken
  problem?: string;
}

export interface UpgradePlan {
  checks: Check[];
  from: string;
  // Empty when it has the newest already
  to: string;
  notes?: string;
  node: string;
  apps: string[];
}

export interface DatabaseStatus {
  number: number;
  node: string;
  // Docker's word, or missing, or unknown when the node doesn't answer
  container: string;
  healthy: boolean;
  error?: string;
  health?: {
    version: string;
    primary: boolean;
    started_at: string;
    size_bytes: number;
    connections: number;
    max_connections: number;
    // The linked apps' connections, by the name of their database
    apps: Record<string, number>;
  };
}

export interface DatabaseOperation {
  id: number;
  kind: "create" | "start" | "stop" | "restart" | "configure" | "destroy" | "link" | "unlink" | "rotate" | "restore" | "restore-confirm" | "restore-undo" | "import" | "upgrade"
    | "replica-add" | "replica-rebuild" | "replica-remove" | "promote";
  phase: string;
  // While it runs
  phases?: string[];
  params: {
    delete_data?: boolean;
    app?: string;
    environment?: string;
    before?: DatabaseState;
    // Of configure: the settings that change, and what it runs with after
    changed?: string[];
    restart?: boolean;
    config?: { memory_mb: number; cpus: number };
    // Of restore, and of a create that begins with restored data
    restore?: { database: string; target: "node" | "s3"; moment: string; snapshot: string };
    import?: DatabaseImport;
    upgrade?: { from: string; to: string };
    // Which primary a replica replaces
    promotion?: { from: string; old: number; force?: boolean };
    // Of a replica: where it is
    node?: string;
  };
  status: "running" | "undoing" | "succeeded" | "failed";
  message?: string;
  log: string;
  created_by: string;
  created_at: string;
  finished_at?: string;
}

// An app's environment and its database in the server
export interface DatabaseLink {
  database: string;
  app: string;
  // Or preview, for every preview of the app
  environment: string;
  preview?: boolean;
  dbname?: string;
  secret: string;
  // One more, only to read, that leads to the replicas
  replicas_secret?: string;
  state: "pending" | "approved" | "linking" | "linked" | "unlinking" | "unlinked";
  old_password_works?: boolean;
  revoked?: boolean;
  by?: string;
  at: string;
}

export interface DatabaseDetails extends ManagedDatabase {
  status: DatabaseStatus[];
  // Newest first
  operations: DatabaseOperation[];
  // On the private network; not there before the first link when that was off
  hostname?: string;
  address?: string;
  // The name that is only to read, once it had a replica
  replicas_hostname?: string;
  replicas_address?: string;
  links: DatabaseLink[];
  snapshots: SnapshotSummary;
  monitoring: MonitorSummary;
  // When it was last looked up which versions are out
  releases_at?: string;
}

// When a database alerts
export interface AlertLimits {
  disk_days: number;
  lag_minutes: number;
  connections_percent: number;
}

// What was last measured of a database; not there before the first time
export interface MonitorSummary {
  alerts: AlertLimits;
  measured_at?: string;
  // Of the disk it's on, for everything on it
  disk_free_bytes?: number;
  disk_bytes?: number;
  // A day, over the last week; not there before there is a day of it
  disk_grows_bytes?: number;
  grows_bytes?: number;
  // At that rate, if it's within a year
  disk_full_at?: string;
  // Their alerts are open
  disk_soon: boolean;
  connections_high: boolean;
}

export interface SlowQuery {
  database: string;
  // Without its values
  text: string;
  calls: number;
  // All of those together
  ms: number;
  // Percent of what all queries took
  share: number;
}

export interface DatabaseMonitoring extends MonitorSummary {
  from: string;
  to: string;
  size: Point[];
  connections: Point[];
  lag: { number: number; node: string; points: Point[] }[];
  queries: SlowQuery[];
}

// One snapshot, or a try at one
export interface DatabaseSnapshot {
  id: number;
  // The target it's in
  target: string;
  label?: string;
  type?: "full" | "incremental";
  reason: "scheduled" | "manual" | "restore" | "restore-undo" | "upgrade";
  note?: string;
  created_by: string;
  // Cancelled when the database was stopped meanwhile
  status: "running" | "ok" | "failed" | "cancelled";
  // With ok: that damaged pages were found
  message?: string;
  // What it added to the target, and the data it is of
  size_bytes: number;
  data_bytes: number;
  started_at: string;
  finished_at?: string;
}

// A place snapshots are kept in
export interface SnapshotTarget {
  kind: "node" | "s3";
  keep_days: number;
  // HH:MM, UTC
  daily_at: string;
  state: "setup" | "ok" | "failing" | "behind" | "filling" | "paused";
  message?: string;
  paused_at?: string;
  used_bytes: number;
  // Where S3 is. Its keys are in no answer
  s3?: { endpoint: string; region: string; bucket: string; path: string; ca_cert?: string };
  // Nobody has confirmed that its encryption key is saved: nothing is sent
  unconfirmed?: boolean;
  // Any moment between them can be restored, but for the gaps
  from?: string;
  to?: string;
  gaps: { from: string; to?: string }[];
  next_at: string;
  waiting_bytes: number;
  disk_free_bytes: number;
  disk_bytes: number;
}

export interface SnapshotSummary {
  targets: SnapshotTarget[];
  // The newest that can be restored
  last?: DatabaseSnapshot;
  // The newest try, when it failed
  failed?: DatabaseSnapshot;
  running?: DatabaseSnapshot;
  overdue: boolean;
}

export interface DatabaseSnapshots extends SnapshotSummary {
  // Newest first
  snapshots: DatabaseSnapshot[];
}

// What is left out stays as it is
export interface S3Request {
  endpoint?: string;
  region?: string;
  bucket?: string;
  path?: string;
  access_key?: string;
  secret_key?: string;
  // PEM, or "none" for the public authorities
  ca_cert?: string;
  // The encryption key of snapshots that are there already
  key?: string;
  keep_days?: number;
  daily_at?: string;
}

// Only in the answer that made it: the key, and a text to save it with
export interface NewS3Key {
  key: string;
  recovery: string;
}

export interface DatabaseRequest {
  name: string;
  node: string;
  version: string;
  memory_mb: number;
  cpus: number;
}

// Either a time or a snapshot, and either a name for a new one or in place
export interface RestoreRequest {
  time?: string;
  snapshot?: number;
  from?: "node" | "s3";
  in_place?: boolean;
  name?: string;
  node?: string;
}

export interface RestorePlan {
  checks: Check[];
  moment: string;
  from: "node" | "s3";
  node: string;
  apps: string[];
}

// Where an import copies from, and once it's copied what came of it
export interface DatabaseImport {
  // An app, or else a host and port
  app?: string;
  environment?: string;
  service?: string;
  address?: string;
  // Its name there and here
  source: string;
  database: string;
  version?: string;
  moment?: string;
  tables?: number;
  rows?: number;
  // To the source, while it was copied
  written?: boolean;
}

// Either an app or a connection string
export interface DatabaseImportRequest {
  app?: string;
  environment?: string;
  service?: string;
  source_database?: string;
  url?: string;
  // Its name here; the app's or its own without one
  database?: string;
}

export interface DatabaseImportPlan {
  checks: Check[];
  from: string;
  source: string;
  database: string;
}

// PostgreSQL found in an app
export interface DatabaseImportSource {
  app: string;
  environment: string;
  service?: string;
  node: string;
  version?: string;
  databases: { name: string; size_bytes: number }[] | null;
  // Why it can't be asked
  error?: string;
}

export interface GuideStep {
  text: string;
  note?: string;
  command?: string;
}

export interface DatabaseChange {
  database: ManagedDatabase;
  // Nothing had to run without one
  operation: DatabaseOperation | null;
}

// What is in a server, asked of PostgreSQL itself
export interface InnerDatabase {
  name: string;
  owner: string;
  size_bytes: number;
  extensions: string[];
  // Not one that someone made in the console
  ours: boolean;
  // Linked to it, or was
  app?: string;
  linked?: boolean;
  // How the app goes over to the copy, and back
  imported?: DatabaseImport & { operation: number; by: string; from: string; switch: GuideStep[]; back: GuideStep[] };
}

export interface DatabaseUser {
  name: string;
  // other: made in the console, and only shown
  kind: "app" | "person" | "other";
  database?: string;
  rights?: "read" | "write";
  connections: number;
  // 0 for none of its own
  limit: number;
  password_at?: string;
  app?: string;
}

export interface DatabaseExtension {
  name: string;
  about: string;
  // Not in the image
  missing?: boolean;
}

export interface DatabaseContents {
  databases: InnerDatabase[];
  users: DatabaseUser[];
  max_connections: number;
  extensions: DatabaseExtension[];
}

// Shown once: Docktrine doesn't keep it
export interface NewDatabasePassword {
  user: string;
  database: string;
  password: string;
  // Not there while the database isn't on the private network
  url?: string;
}

export interface DatabaseSetting {
  name: string;
  type?: "bool" | "integer" | "real" | "enum" | "string";
  about?: string;
  // Without a change; empty while the database doesn't run
  preset?: string;
  options?: string[];
  restart?: boolean;
}

export interface DatabaseSettings {
  memory_mb: number;
  cpus: number;
  changed: (DatabaseSetting & { value: string })[];
  available?: DatabaseSetting[];
}

// What is left out stays; a setting that is null goes back to the preset
export interface DatabaseSettingsRequest {
  memory_mb?: number;
  cpus?: number;
  settings?: Record<string, string | null>;
}

export type DNSStatus = "ok" | "warning" | "mismatch" | "proxied" | "missing" | "error" | "unknown" | "invalid";

// Whether a hostname resolves to the gateway
export interface DNSResult {
  hostname: string;
  // The name looked up for a wildcard or {branch} template
  checked?: string;
  status: DNSStatus;
  title: string;
  detail?: string;
  addresses?: string[];
  mismatched?: string[];
}

export interface DNSReport {
  gateway: {
    addresses: string[];
    // DOCKTRINE_PUBLIC_IP, DOCKTRINE_URL or request; none when unknown
    source?: string;
    host?: string;
    note?: string;
  };
  results: DNSResult[];
}

export interface ImageInfo {
  image: string;
  ports: number[];
  volumes: string[];
  healthcheck?: boolean;
  port?: number;
}

// A random value for a secret variable: alnum and hex count characters,
// base64 counts random bytes, as the secret generator takes them
export interface GenerateFormat {
  kind: "alnum" | "hex" | "base64";
  length: number;
}

export interface PresetVariable {
  name: string;
  value?: string;
  description?: string;
  required?: boolean;
  secret?: boolean;
  generate?: GenerateFormat;
  // Filled from the first hostname, e.g. "https://{hostname}"
  from_hostname?: string;
}

// A known app from the catalog, which fills the launch form
export interface Preset {
  id: string;
  name: string;
  description: string;
  homepage: string;
  kind: "image" | "git" | "compose";
  version: string;
  image?: string;
  source?: { repo: string; ref: string; path?: string };
  compose?: string;
  expose?: { service: string; port: number };
  port?: number;
  volumes?: string[];
  healthcheck?: string;
  setup?: string;
  variables?: PresetVariable[];
  requirements?: Requirements;
  notes?: string[];
}

export interface SecretInfo {
  key: string;
  // The managed database whose connection string it is: Docktrine keeps it
  database?: string;
  updated_at: string;
}

export interface ApiKeyInfo {
  id: number;
  name: string;
  prefix: string;
  created_at: string;
  last_used_at?: string | null;
  // Keys without an owner, made before there were users, can do everything
  user_id: number | null;
  owner: string;
  // The key this browser is signed in with
  current: boolean;
  // Null: it doesn't expire
  expires_at: string | null;
  expired: boolean;
  // Within 7 days, or it has
  expires_soon: boolean;
  // IP addresses and networks it works from; empty: any
  allowed_addresses: string[];
  // Sensitive actions don't wait for the owner's approval, for CI
  unattended: boolean;
}

export interface ApiKeyLimits {
  // From now; 0: it doesn't expire. Left out: the default for a new key
  expires_in_days?: number;
  allowed_addresses?: string[];
  unattended?: boolean;
}

// A sensitive request made with an API key, waiting for its owner
export interface ApprovalState {
  id: string;
  status: "waiting" | "approved" | "denied" | "used" | "expired";
  expires_at: string;
}

export interface Approval extends ApprovalState {
  key: string;
  // The address it came from
  from: string;
  // What it does, in words, and why that's sensitive
  title: string;
  reason: string;
  method: string;
  path: string;
  // Null without one, and once it was used or denied
  body: unknown;
  created_at: string;
}

// owner: the username to give a key without an owner to, for good
export type ApiKeyChange = ApiKeyLimits & { name?: string; owner?: string };

// The built-in registry
export interface RegistryUsage {
  // Everything stored, uploads in progress included
  bytes: number;
  blobs: number;
  // What cleaning up would free now, besides untagged images
  unused: number;
  upload_bytes: number;
  uploads: number;
}

// The admin dashboard (dashboard.view). Series are oldest first.
export interface Point {
  at: string;
  value: number;
}

export interface ServerUsage {
  at: string;
  cpus: number;
  cpu_percent: number;
  load1: number;
  memory_bytes: number;
  memory_used_bytes: number;
  disk_bytes: number;
  disk_used_bytes: number;
  containers: number;
  containers_running: number;
}

export interface DashboardServer {
  name: string;
  is_default: boolean;
  usage?: ServerUsage;
  error?: string;
  measured_at?: string;
  // Last 24 hours, in percent
  cpu: Point[];
  memory: Point[];
  disk: Point[];
  // Last 30 days, six-hourly, in percent
  disk_30d: Point[];
  disk_growth_per_day?: number;
  disk_fills_at?: string;
}

export interface Attention {
  severity: "failed" | "warning";
  kind: "deploy" | "server" | "disk" | "memory" | "backup" | "sign-in" | "backend" | "errors" | "on-backups" | "backup-backend" | "blocks" | "waf-client" | "waf-suggestion";
  subject: string;
  title: string;
  detail: string;
  link: string;
}

// The load balancer at a glance; null is "not known" or "not measured"
export interface DashboardLB {
  mode: "live" | "paused" | "reverted" | "safe";
  in_sync: boolean;
  error?: string;
  routes: number;
  backends: { healthy: number; checked: number; not_checked: number } | null;
  short: { route_id: number; app: string; environment: string; serving: number; wanted: number }[] | null;
  next_certificate: { hostname: string; expires_at: string; expiring: boolean } | null;
  missing_certificates: number;
  traffic: {
    hours: TrafficPoint[];
    total: TrafficPoint;
    busiest: { id: number; name: string; requests: number; errors_5xx: number; blocked: number }[];
    // Requests the firewall blocked, per hour as hours, and together
    blocked: number[];
    blocked_total: number;
  };
}

export interface Dashboard {
  at: string;
  attention: Attention[];
  servers: DashboardServer[];
  deploys: {
    id: number;
    app: string;
    environment: string;
    image: string;
    status: DeploymentStatus;
    message?: string;
    created_by: string;
    created_at: string;
  }[];
  backups: { app: string; environment: string; last_good?: string; size: number; last_error?: string; failed_at?: string }[];
  backup_bytes: number;
  backups_30d: Point[];
  registry_30d: Point[];
  registry_unused_30d: Point[];
  access: {
    hours: { at: string; actions: number; denied: number; bad_sign_ins: number }[];
    actions: number;
    actors: number;
    denied: number;
    denied_by: string[];
    bad_sign_ins: number;
    bad_sign_in_sources: { ip: string; count: number; usernames: string[]; last: string }[];
  };
  // Left out while the load balancer is off
  load_balancer?: DashboardLB;
}

export interface RegistryPush {
  repo: string;
  tag: string;
  image: string;
  digest: string;
  pushed_by: string;
  pushed_at: string;
}

export interface RegistryOverview {
  enabled: boolean;
  // DOCKTRINE_REGISTRY, when deploys push there instead
  external: string;
  push_to: string;
  // Where images are, like docktrine.example.com
  host?: string;
  public_url_set?: boolean;
  usage?: RegistryUsage;
  repositories?: number;
  tags?: number;
  recent_pushes?: RegistryPush[];
  // Absent with image scanning off
  scanner?: ScannerStatus;
}

// The scans of what a tag points to: an image, or an index's, one per
// platform. A vulnerability counts once per package.
export interface RegistryImageScan {
  images: number;
  scanned: number;
  failed: number;
  scanned_at?: string;
  error?: string;
  critical: number;
  high: number;
  medium: number;
  low: number;
  unknown: number;
  exploited: number;
}

export interface RegistryRepo {
  name: string;
  app: string;
  tags: number;
  size: number;
  pushed_at?: string;
  pushed_by?: string;
}

export interface RegistryTag {
  repo: string;
  tag: string;
  digest: string;
  media_type: string;
  index: boolean;
  size: number;
  platforms: string[];
  pushed_at: string;
  pushed_by: string;
  image: string;
  // Environments running it now, as app/env
  used_by: string[];
  scan?: RegistryImageScan;
}

export interface RegistryGCResult {
  manifests: number;
  blobs: number;
  uploads: number;
  bytes: number;
}

// Built-in roles; admins can also make custom ones
export type Role = string;
export type Permission =
  | "apps.view" | "apps.deploy" | "apps.deploy_host" | "apps.connect" | "apps.destroy" | "secrets.write" | "backups.manage"
  | "databases.view" | "databases.manage" | "databases.connect" | "databases.console" | "databases.destroy"
  | "containers.view" | "containers.control" | "containers.create" | "containers.shell"
  | "servers.view" | "servers.manage"
  | "registry.pull" | "registry.push" | "registry.delete"
  | "users.manage" | "keys.manage" | "audit.view" | "import.run" | "dashboard.view" | "alerts.manage" | "docktrine.update"
  | "routes.view" | "routes.manage" | "network.route" | "network.view" | "network.manage";

// Updates of Docktrine itself, through the installer's updater on the host
export interface SelfUpdate {
  current: string;
  // The newest patch or minor release, when newer: what an update installs
  due?: string;
  // A newer major release, which only a manual upgrade installs
  major?: string;
  // The updater is set up, so Update now works
  updater: boolean;
  settings?: { enabled: boolean; policy: string; schedule: string; manager: string };
  last?: { at: string; outcome: "current" | "waiting" | "updating" | "updated" | "failed" | "rolled_back"; message: string; version: string; by: string };
  requested: boolean;
  checked_at?: string;
  check_error?: string;
}

// Whether an update is about to stop Docktrine, for everyone signed in
export interface SystemNotice {
  updating: boolean;
  message?: string;
  stops_at?: string;
  // Another time than before: Docktrine was stopped since
  started_at: string;
}

// What changed in one release, from CHANGELOG.md
export interface ReleaseNotes {
  version: string;
  title?: string;
  date: string;
  // An item's text can have **bold**, `code` and [links](url)
  sections: { title: string; items: string[] }[];
}

export interface Changelog {
  current: string;
  // Releases an update would install, for those who may update Docktrine
  newer: ReleaseNotes[];
  newer_error?: string;
  releases: ReleaseNotes[];
}

export interface PermissionInfo {
  id: Permission;
  group: string;
  label: string;
  description: string;
  // Ignored in grants narrower than everywhere
  global_only: boolean;
  // What it applies to: "env", "container", "server", "app" (registry
  // images, by the app they are named for), "database" or "" (administration)
  applies: string;
}

// Where a grant applies
export interface Scope {
  kind: "global" | "server" | "app" | "env" | "db";
  server?: string;
  app?: string;
  env?: string;
  database?: string;
}

// A role on a scope, as it applies to someone
export interface Grant {
  scope: Scope;
  role: Role;
  permissions: Permission[];
  // Set when it comes through a team
  team?: string;
}

export interface AccessSet {
  // Ownerless API keys may do everything
  all: boolean;
  grants: Grant[];
}

export interface User {
  id: number;
  username: string;
  display_name: string;
  created_at: string;
  last_seen_at?: string | null;
  // Hasn't chosen a password yet
  invited: boolean;
  invite_expires_at?: string;
  suspended_at?: string;
  suspended_by?: string;
  suspend_reason?: string;
  // Has a passkey or authenticator codes: the password isn't enough
  second_factor: boolean;
}

// A right password that isn't enough: api.auth.code or passkey finishes, or
// api.auth.enrol for someone without a second factor who needs one
export interface SecondStep {
  second_factor: boolean;
  codes: boolean;
  // Some work at this hostname
  passkeys: boolean;
  // Where theirs work, when none do here
  passkey_hosts?: string[];
  expires_at: string;
}

export interface Passkey {
  id: number;
  name: string;
  hostname: string;
  created_at: string;
  last_used_at?: string;
}

// Proof that it's them: the password, with a code if there is a second
// factor; or an answer from one of their passkeys
export type Confirm = { password: string; code: string } | { passkey: PasskeyCredential };

export interface SecondFactor {
  // Codes, a passkey or both
  enabled: boolean;
  codes: boolean;
  since?: string;
  passkeys: Passkey[];
  // Everyone needs one here
  required: boolean;
  recovery_codes_left: number;
}

export interface TOTPSetup {
  secret: string;
  uri: string;
  expires_at: string;
}

// A stored grant, to a user or a team
export interface GrantRecord {
  id: number;
  user_id?: number;
  team_id?: number;
  role_id: number;
  role: Role;
  scope: Scope;
  created_at: string;
  created_by: string;
}

export interface UserView extends User {
  // Made to the user directly; team grants are in access
  grants: GrantRecord[];
  teams: number[];
  access: AccessSet;
  // The broadest built-in role held everywhere, "custom" or "none"
  summary: string;
  keys: number;
}

export interface Team {
  id: number;
  name: string;
  description: string;
  members: number[];
  grants: GrantRecord[];
  created_at: string;
}

export interface RoleDef {
  id: number;
  name: string;
  description: string;
  builtin: boolean;
  permissions: Permission[];
  // Custom roles only: permissions it doesn't have that didn't exist when it
  // was last saved
  new_permissions?: Permission[];
  // Users and teams holding it
  grants: number;
  created_at: string;
}

export interface NewGrant {
  role: Role;
  // "*", "server:<name>", "app:<name>" or "env:<app>/<env>"
  scope: string;
}

export interface AuditEvent {
  id: number;
  at: string;
  actor_id?: number;
  actor: string;
  via: "session" | "key" | "mcp" | "anonymous" | "system" | "join";
  key_name?: string;
  ip: string;
  user_agent?: string;
  action: string;
  target: string;
  outcome: "ok" | "denied" | "failed";
  status: number;
  detail?: Record<string, unknown>;
}

export interface AuditFilter {
  actor_id?: number;
  actor?: string;
  action?: string;
  outcome?: string;
  target?: string;
  q?: string;
  since?: string;
  until?: string;
  before?: number;
  limit?: number;
}

export interface AuditStats {
  stats: {
    total: number;
    events_24h: number;
    denied_24h: number;
    failed_signins_24h: number;
    actors_24h: number;
    oldest?: string;
  };
  retention_days: number;
}

export interface Me {
  // Null when signed in with a key that has no owner
  user: User | null;
  // The broadest built-in role held everywhere, "custom" or "none"
  role: string;
  access: AccessSet;
  permissions: Permission[];
  via: "session" | "key";
  key_name?: string;
  // Not for a key without an owner
  second_factor?: SecondFactor;
  // May look as someone else ($lib/viewas); while they do, everything here
  // is that someone's
  can_view_as?: boolean;
  viewing_as?: ViewingAs;
}

export interface CreateContainerRequest {
  image: string;
  name?: string;
  env?: string[];
  ports?: Record<
    string,
    Array<{
      HostIp: string;
      HostPort: string;
    }>
  >;
  volumes?: string[];
  command?: string[];
  server?: string;
}

class ApiError extends Error {
  constructor(
    public status: number,
    message: string
  ) {
    super(message);
    this.name = "ApiError";
  }
}

async function request<T>(
  endpoint: string,
  options: RequestInit = {},
  confirmed = false
): Promise<T> {
  const response = await fetch(`${API_BASE}${endpoint}`, {
    ...options,
    headers: {
      "Content-Type": "application/json",
      ...headers(),
      ...options.headers,
    },
  });

  if (response.status === 401 && !endpoint.startsWith("/auth/")) {
    auth.clearKey();
    window.dispatchEvent(new Event("docktrine:unauthorized"));
  }

  if (!response.ok) {
    const error = await response
      .json()
      .catch(() => ({ error: response.statusText }));
    // A sensitive action: once they confirm that it's them, it goes again
    if (response.status === 403 && error.confirm && !confirmed) {
      if (await confirmIdentity(error.reason ?? "")) return request(endpoint, options, true);
      throw new ApiError(403, "Cancelled: this needs you to confirm that it's you");
    }
    throw new ApiError(response.status, error.error || response.statusText);
  }

  if (response.status === 204) return undefined as T;
  return response.json();
}

function headers(): Record<string, string> {
  // The API refuses cookie-authenticated writes without this header (CSRF)
  const h: Record<string, string> = { "X-Docktrine-Client": "web" };
  if (memoryKey) h["X-API-Key"] = memoryKey;
  const as = viewAsTarget();
  if (as) h[VIEW_AS_HEADER] = as;
  return h;
}

// Where a shell opens: in a container, or a managed database's psql
export type ShellTarget = { server: string; id: string } | { database: string };

// Status messages from a shell socket; terminal bytes arrive as binary
export type ShellMessage =
  | { type: "ready"; shell: string }
  | { type: "exit"; code: number }
  | { type: "closed"; reason: string }
  | { type: "error"; message: string };

function shellPath(target: ShellTarget, size: { cols: number; rows: number }) {
  const q = new URLSearchParams({ cols: String(size.cols), rows: String(size.rows) });
  if ("database" in target) return `${API_BASE}/databases/${enc(target.database)}/console?${q}`;
  q.set("server", target.server);
  return `${API_BASE}/containers/${enc(target.id)}/shell?${q}`;
}

// Opens a shell. A browser can't set headers on a WebSocket, so an API key
// goes as a second subprotocol, which the server reads but never echoes.
export function openShell(target: ShellTarget, size: { cols: number; rows: number }): WebSocket {
  const scheme = location.protocol === "https:" ? "wss:" : "ws:";
  const protocols = ["docktrine"];
  if (memoryKey) protocols.push(`docktrine-key.${memoryKey}`);
  // Refused by the server, instead of opened as the admin
  const as = viewAsTarget();
  if (as) protocols.push(`docktrine-view-as.${as.replace(":", ".")}`);
  const ws = new WebSocket(`${scheme}//${location.host}${shellPath(target, size)}`, protocols);
  ws.binaryType = "arraybuffer";
  return ws;
}

// A failed WebSocket handshake hides its status from the page. Asking the
// same URL over plain HTTP gets the reason; 426 means access is fine and
// the failure was elsewhere. "again" once they confirmed that it's them.
export async function shellRefusal(target: ShellTarget): Promise<{ again: boolean; message?: string } | null> {
  try {
    const response = await fetch(shellPath(target, { cols: 80, rows: 24 }), { headers: headers() });
    if (response.status === 426) return null;
    if (response.status === 401) window.dispatchEvent(new Event("docktrine:unauthorized"));
    const body = await response.json().catch(() => ({}));
    if (response.status === 403 && body.confirm) {
      return (await confirmIdentity("database" in target ? (body.reason ?? "") : "")) ? { again: true } : { again: false, message: "A shell needs you to confirm that it's you." };
    }
    return { again: false, message: body.error || response.statusText };
  } catch {
    return null;
  }
}

// Plain-text logs, calling onChunk as text arrives. With follow, it keeps
// streaming until the signal aborts.
export interface LogsRequest {
  // Of a managed database: one of its replicas, instead of the primary
  instance?: number;
  tail?: number;
  follow?: boolean;
  since?: string;
  until?: string;
  signal?: AbortSignal;
}

async function streamLogs(path: string, opts: LogsRequest, onChunk: (text: string) => void): Promise<void> {
  const params = new URLSearchParams({ tail: String(opts.tail ?? 200) });
  if (opts.follow) params.set("follow", "true");
  if (opts.since) params.set("since", opts.since);
  if (opts.until) params.set("until", opts.until);
  if (opts.instance) params.set("instance", String(opts.instance));
  const response = await fetch(`${API_BASE}${path}?${params}`, { headers: headers(), signal: opts.signal });
  if (!response.ok || !response.body) {
    const body = await response.json().catch(() => ({}));
    throw new ApiError(response.status, body.error || response.statusText);
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    onChunk(decoder.decode(value, { stream: true }));
  }
}

const json = (method: string, body?: unknown): RequestInit => ({
  method,
  body: body === undefined ? undefined : JSON.stringify(body),
});

// The firewall events' filters as a query, leaving out empty ones
function wafQuery(f: WAFEventFilter, extra: Record<string, string>): URLSearchParams {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(f)) if (v !== undefined && v !== "") q.set(k, String(v));
  for (const [k, v] of Object.entries(extra)) q.set(k, v);
  return q;
}

export const api = {
  // The server's version, and the oldest CLI that works with it
  version: (): Promise<{ version: string; commit: string; date?: string; min_cli: string }> => request("/version"),
  changelog: (): Promise<Changelog> => request("/changelog"),
  selfUpdate: {
    notice: (): Promise<SystemNotice> => request("/system/notice"),
    get: (): Promise<SelfUpdate> => request("/system/update"),
    now: (): Promise<{ message: string }> => request("/system/update", { method: "POST" }),
    check: (): Promise<SelfUpdate> => request("/system/update/check", { method: "POST" }),
  },

  routes: {
    list: (): Promise<LBRoute[]> => request("/routes"),
    get: (id: number): Promise<LBRoute> => request(`/routes/${id}`),
    save: (r: Partial<LBRoute>, dryRun = false): Promise<RoutePlan> =>
      request(r.id ? `/routes/${r.id}${dryRun ? "?dry_run=true" : ""}` : `/routes${dryRun ? "?dry_run=true" : ""}`,
        json(r.id ? "PUT" : "POST", r)),
    remove: (id: number, dryRun = false): Promise<RoutePlan> =>
      request(`/routes/${id}${dryRun ? "?dry_run=true" : ""}`, json("DELETE")),
    test: (url: string, method = "GET"): Promise<RouteTest> => request("/routes/test", json("POST", { url, method })),
    testPort: (url: string, sni = "", connect = false): Promise<PortTest> => request("/routes/test", json("POST", { url, sni, connect })),
    move: (hostname: string, to: "lb" | "npm", dry_run = false): Promise<HostnameMove> =>
      request("/routes/move", json("POST", { hostname, to, dry_run })),
    state: (): Promise<RoutesState> => request("/routes/state"),
    sparklines: (): Promise<RouteSparklines> => request("/routes/traffic"),
    traffic: (id: number, hours = 24): Promise<TrafficHistory> => request(`/routes/${id}/traffic?hours=${hours}`),
    balancing: (id: number): Promise<BalancingPlan> => request(`/routes/${id}/balancing`),
    setBalancing: (id: number, patch: Record<string, unknown>, dryRun = false): Promise<BalancingPlan> =>
      request(`/routes/${id}/balancing${dryRun ? "?dry_run=true" : ""}`, json("PATCH", patch)),
    // null follows the default entirely
    setFirewall: (id: number, f: Firewall | null, dryRun = false): Promise<RoutePlan> =>
      request(`/routes/${id}/firewall${dryRun ? "?dry_run=true" : ""}`, json("PUT", f)),
    // Replaces the route's limits; [] is none
    setRateLimits: (id: number, limits: RateLimit[], dryRun = false): Promise<RoutePlan> =>
      request(`/routes/${id}/rate-limits${dryRun ? "?dry_run=true" : ""}`, json("PUT", { rate_limits: limits })),
    // Turns a rule off on the route, or under a path prefix; or back on
    exclude: (id: number, e: FirewallExclusion, remove = false, dryRun = false): Promise<RoutePlan> =>
      request(`/routes/${id}/firewall/exclusions${dryRun ? "?dry_run=true" : ""}`, json(remove ? "DELETE" : "POST", e)),
  },

  firewall: {
    events: (f: WAFEventFilter, before?: number, limit = 50): Promise<{ events: WAFEvent[]; before: number | null }> =>
      request(`/firewall/events?${wafQuery(f, { ...(before ? { before: String(before) } : {}), limit: String(limit) })}`),
    counts: (by: WAFGroupBy, f: WAFEventFilter, limit = 50): Promise<{ by: WAFGroupBy; groups: WAFEventCount[] }> =>
      request(`/firewall/events/counts?${wafQuery(f, { by, limit: String(limit) })}`),
    // Judges the route's events of the last 7 days, which can take seconds
    suggestions: (route: number): Promise<RouteSuggestions> => request(`/firewall/suggestions?route=${route}`),
    putAway: (route: number, s: Pick<FirewallSuggestion, "rule" | "path">, reason: string): Promise<PutAwaySuggestion> =>
      request(`/routes/${route}/firewall/put-away`, json("POST", { rule: s.rule, path: s.path, reason })),
    undoPutAway: (route: number, p: Pick<PutAwaySuggestion, "rule" | "path">): Promise<void> =>
      request(`/routes/${route}/firewall/put-away?${new URLSearchParams({ rule: String(p.rule), path: p.path })}`, json("DELETE")),
    bans: (q = "", limit = 200): Promise<BanList> => request(`/firewall/bans?${new URLSearchParams({ ...(q ? { q } : {}), limit: String(limit) })}`),
    addBan: (address: string, length: string, reason: string): Promise<Ban> => request("/firewall/bans", json("POST", { address, for: length, reason })),
    // Every one without an address
    liftBans: (address?: string): Promise<{ lifted: number; pending: boolean }> =>
      request(`/firewall/bans?${new URLSearchParams(address ? { address } : { all: "true" })}`, json("DELETE")),
    patches: (): Promise<WAFPatch[]> => request("/firewall/patches"),
    localPatches: (): Promise<LocalPatch[]> => request<{ patches: LocalPatch[] }>("/firewall/local-patches").then((l) => l.patches),
    setLocalPatch: (id: string, enabled: boolean, dryRun = false): Promise<LocalPatchPlan> =>
      request(`/firewall/local-patches/${encodeURIComponent(id)}${dryRun ? "?dry_run=true" : ""}`, json("PATCH", { enabled })),
    removeLocalPatch: (id: string): Promise<LocalPatchPlan> => request(`/firewall/local-patches/${encodeURIComponent(id)}`, json("DELETE")),
    patchSet: (): Promise<PatchSetView> => request("/firewall/patch-set"),
    // Looks for a newer set now, and applies it
    checkPatchSet: (): Promise<PatchSetView> => request("/firewall/patch-set/check", { method: "POST" }),
    // Scans now what isn't scanned or failed, in the background
    scan: (): Promise<ScannerStatus> => request("/firewall/scan", { method: "POST" }),
    findings: (f: FindingFilter = {}): Promise<FindingsOverview> => request(`/firewall/findings?${findingQuery(f)}`),
  },

  links: {
    // app and env keep one app's or environment's, as consumer or provider
    list: (app?: string, env?: string): Promise<LinksView> => {
      const q = new URLSearchParams();
      if (app) q.set("app", app);
      if (env) q.set("env", env);
      return request(`/links${q.size ? `?${q}` : ""}`);
    },
    // On the provider; consumer is app/environment, app/preview or app/*
    approve: (provider: LinkRef, consumer: string): Promise<LinkChange> =>
      request(`/apps/${enc(provider.app)}/${enc(provider.environment)}/links/approve`, json("POST", { consumer })),
    revoke: (provider: LinkRef, consumer: string): Promise<LinkChange> =>
      request(`/apps/${enc(provider.app)}/${enc(provider.environment)}/links/revoke`, json("POST", { consumer })),
    // Forgets the grant or revocation of exactly this consumer
    lift: (provider: LinkRef, consumer: string): Promise<LinkChange> =>
      request(`/apps/${enc(provider.app)}/${enc(provider.environment)}/links?consumer=${enc(consumer)}`, json("DELETE")),
  },

  network: {
    get: (): Promise<NetworkView> => request("/network"),
    join: (server: string): Promise<Server> => request("/network/members", json("POST", { server })),
    leave: (node: string): Promise<Server> =>
      request(`/network/members/${encodeURIComponent(node)}?confirm=${encodeURIComponent(node)}`, json("DELETE")),
    set: (node: string, intermittent: boolean): Promise<NetworkMember> =>
      request(`/network/members/${encodeURIComponent(node)}`, json("PATCH", { intermittent })),
    rotate: (node: string): Promise<NetworkMember> =>
      request(`/network/members/${encodeURIComponent(node)}/rotate?confirm=${encodeURIComponent(node)}`, json("POST")),
    // Everyone's own; all: everyone's, with network.manage
    devices: (all = false): Promise<NetworkDevice[]> => request(`/network/devices${all ? "?all=true" : ""}`),
    addDevice: (name: string, public_key: string): Promise<{ device: NetworkDevice; config: DeviceConfig }> =>
      request("/network/devices", json("POST", { name, public_key })),
    renewDevice: (id: number): Promise<NetworkDevice> => request(`/network/devices/${id}/renew`, json("POST")),
    removeDevice: (id: number): Promise<void> => request(`/network/devices/${id}`, json("DELETE")),
    // 0: devices don't expire
    setDeviceExpiry: (days: number): Promise<NonNullable<NetworkView["network"]>> =>
      request("/network", json("PATCH", { device_expiry_days: days })),
  },

  alertChannels: {
    list: (): Promise<AlertChannelList> => request("/alerts/channels"),
    add: (c: AlertChannelInput): Promise<AlertChannel> => request("/alerts/channels", json("POST", c)),
    update: (id: number, c: AlertChannelInput): Promise<AlertChannel> => request(`/alerts/channels/${id}`, json("PATCH", c)),
    remove: (id: number): Promise<void> => request(`/alerts/channels/${id}`, { method: "DELETE" }),
    // Resolves with how it went: a refused message isn't an error here
    test: (id: number): Promise<AlertDelivery> => request(`/alerts/channels/${id}/test`, { method: "POST" }),
    deliveries: (id: number): Promise<AlertDelivery[]> => request(`/alerts/channels/${id}/deliveries`),
  },
  // Saving and pinging resolve with how the ping went, in last_error
  heartbeat: {
    get: (): Promise<Heartbeat> => request("/alerts/heartbeat"),
    save: (h: { url?: string; every_minutes?: number }): Promise<Heartbeat> => request("/alerts/heartbeat", json("PUT", h)),
    ping: (): Promise<Heartbeat> => request("/alerts/heartbeat/ping", { method: "POST" }),
    off: (): Promise<void> => request("/alerts/heartbeat", { method: "DELETE" }),
  },
  alerts: (resolved = false): Promise<AlertRow[]> => request(`/alerts${resolved ? "?resolved=true" : ""}`),

  lb: {
    status: (): Promise<LBStatus> => request("/lb/status"),
    history: (limit = 50): Promise<LBConfigVersion[]> => request(`/lb/history?limit=${limit}`),
    version: (id: number): Promise<LBConfigVersion> => request(`/lb/history/${id}`),
    revert: (id: number): Promise<LBConfigVersion> => request(`/lb/revert/${id}`, json("POST")),
    resume: (): Promise<LBStatus> => request("/lb/resume", json("POST")),
    settings: (): Promise<LBSettings> => request("/lb/settings"),
    updateSettings: (s: LBSettingsChange, dryRun = false): Promise<LBSettings> =>
      request(`/lb/settings${dryRun ? "?dry_run=true" : ""}`, json("PATCH", s)),
    certificates: (check = false): Promise<LBCertificates> => request(`/lb/certificates${check ? "?check=true" : ""}`),
    uploadCertificate: (c: { name: string; cert_pem: string; key_pem: string }): Promise<LBCertificate> =>
      request("/lb/certificates", json("POST", c)),
    deleteCertificate: (id: number): Promise<void> => request(`/lb/certificates/${id}`, json("DELETE")),
    importPreview: (): Promise<NPMImportPlan> => request("/lb/import"),
    import: (): Promise<NPMImportPlan> => request("/lb/import", json("POST")),
  },

  auth: {
    status: (): Promise<{ has_users: boolean }> => request("/auth/status"),
    login: (username: string, password: string): Promise<User | SecondStep> =>
      request("/auth/login", json("POST", { username, password })),
    // The second step, with a code from the app or a recovery code
    code: (code: string): Promise<User> => request("/auth/code", json("POST", { code })),
    // Any passkey for this hostname, or with pending only those of who gave
    // their password
    passkeyOptions: (pending = false): Promise<PasskeyOptions> => request("/auth/passkey/options", json("POST", { pending })),
    passkey: (credential: PasskeyCredential): Promise<User> => request("/auth/passkey", json("POST", { credential })),
    // Setting up a second factor to finish signing in; the confirms sign in
    enrol: {
      startTOTP: (): Promise<TOTPSetup> => request("/auth/enrol/totp", json("POST")),
      confirmTOTP: (code: string): Promise<{ recovery_codes: string[] }> => request("/auth/enrol/totp/confirm", json("POST", { code })),
      startPasskey: (): Promise<PasskeyOptions> => request("/auth/enrol/passkey", json("POST")),
      confirmPasskey: (name: string, credential: PasskeyCredential): Promise<{ recovery_codes: string[] }> =>
        request("/auth/enrol/passkey/confirm", json("POST", { name, credential })),
    },
    cancelCode: (): Promise<void> => request("/auth/code", json("DELETE")),
    logout: (): Promise<void> => request("/auth/logout", json("POST")),
    invite: (token: string): Promise<User> => request(`/auth/invite/${enc(token)}`),
    acceptInvite: (token: string, password: string): Promise<User | SecondStep> =>
      request(`/auth/invite/${enc(token)}`, json("POST", { password })),
  },

  me: {
    get: (): Promise<Me> => request("/me"),
    update: (display_name: string): Promise<User> => request("/me", json("PATCH", { display_name })),
    changePassword: (current: string, next: string): Promise<void> =>
      request("/me/password", json("PUT", { current, new: next })),
    // Lets sensitive actions through for a while; request() asks for it
    confirm: (who: Confirm): Promise<{ confirmed_until: string }> => request("/me/confirm", json("POST", who)),
    startTOTP: (): Promise<TOTPSetup> => request("/me/totp", json("POST")),
    confirmTOTP: (code: string): Promise<{ recovery_codes: string[] }> => request("/me/totp/confirm", json("POST", { code })),
    disableTOTP: (): Promise<void> => request("/me/totp/off", json("POST")),
    renewRecoveryCodes: (): Promise<{ recovery_codes: string[] }> => request("/me/recovery-codes", json("POST")),
    // For a Confirm with a passkey
    passkeyOptions: (): Promise<PasskeyOptions> => request("/me/passkeys/options", json("POST")),
    startPasskey: (): Promise<PasskeyOptions> => request("/me/passkeys", json("POST")),
    // Recovery codes come with the first second factor, else none
    confirmPasskey: (name: string, credential: PasskeyCredential): Promise<{ recovery_codes: string[] }> =>
      request("/me/passkeys/confirm", json("POST", { name, credential })),
    removePasskey: (id: number): Promise<void> => request(`/me/passkeys/${id}/remove`, json("POST")),
  },

  users: {
    list: (): Promise<UserView[]> => request("/users"),
    settings: (): Promise<{ second_factor_required: boolean }> => request("/users/settings"),
    updateSettings: (second_factor_required: boolean): Promise<{ second_factor_required: boolean }> =>
      request("/users/settings", json("PATCH", { second_factor_required })),
    get: (id: number): Promise<UserView> => request(`/users/${id}`),
    // The token goes in the invite link: /#/invite/<token>
    create: (u: {
      username: string;
      display_name: string;
      grants: NewGrant[];
      teams: number[];
    }): Promise<UserView & { invite_token: string }> => request("/users", json("POST", u)),
    update: (id: number, display_name: string): Promise<UserView> =>
      request(`/users/${id}`, json("PATCH", { display_name })),
    reset: (id: number): Promise<UserView & { invite_token: string }> => request(`/users/${id}/reset`, json("POST")),
    suspend: (id: number, reason: string): Promise<UserView> =>
      request(`/users/${id}/suspend`, json("POST", { reason })),
    reinstate: (id: number): Promise<UserView> => request(`/users/${id}/reinstate`, json("POST")),
    remove: (id: number): Promise<void> => request(`/users/${id}`, json("DELETE")),
    grant: (id: number, g: NewGrant): Promise<GrantRecord> => request(`/users/${id}/grants`, json("POST", g)),
  },

  grants: {
    remove: (id: number): Promise<void> => request(`/grants/${id}`, json("DELETE")),
  },

  teams: {
    list: (): Promise<Team[]> => request("/teams"),
    create: (name: string, description: string): Promise<Team> =>
      request("/teams", json("POST", { name, description })),
    update: (id: number, name: string, description: string): Promise<Team> =>
      request(`/teams/${id}`, json("PATCH", { name, description })),
    remove: (id: number): Promise<void> => request(`/teams/${id}`, json("DELETE")),
    addMember: (id: number, user_id: number): Promise<Team> =>
      request(`/teams/${id}/members`, json("POST", { user_id })),
    removeMember: (id: number, user: number): Promise<Team> =>
      request(`/teams/${id}/members/${user}`, json("DELETE")),
    grant: (id: number, g: NewGrant): Promise<GrantRecord> => request(`/teams/${id}/grants`, json("POST", g)),
  },

  roles: {
    list: (): Promise<RoleDef[]> => request("/roles"),
    permissions: (): Promise<PermissionInfo[]> => request("/permissions"),
    create: (r: { name: string; description: string; permissions: Permission[] }): Promise<RoleDef> =>
      request("/roles", json("POST", r)),
    update: (id: number, r: { name: string; description: string; permissions: Permission[] }): Promise<RoleDef> =>
      request(`/roles/${id}`, json("PUT", r)),
    remove: (id: number): Promise<void> => request(`/roles/${id}`, json("DELETE")),
  },

  audit: {
    list: (f: AuditFilter = {}): Promise<{ events: AuditEvent[]; next_before?: number }> =>
      request(`/audit?${auditQuery(f)}`),
    stats: (): Promise<AuditStats> => request("/audit/stats"),
    verify: (): Promise<{ ok: boolean; checked: number; broken_at?: number; reason?: string }> =>
      request("/audit/verify"),
    // Fetched with the page's credentials, then saved by the browser
    download: async (f: AuditFilter, format: "csv" | "jsonl"): Promise<void> => {
      const q = auditQuery({ ...f, before: undefined, limit: undefined });
      const response = await fetch(`${API_BASE}/audit/export?${q}&format=${format}`, { headers: headers() });
      if (!response.ok) {
        const body = await response.json().catch(() => ({}));
        throw new ApiError(response.status, body.error || response.statusText);
      }
      const name =
        /filename="([^"]+)"/.exec(response.headers.get("Content-Disposition") ?? "")?.[1] ?? `audit.${format}`;
      const url = URL.createObjectURL(await response.blob());
      const a = document.createElement("a");
      a.href = url;
      a.download = name;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    },
  },

  // Container operations
  containers: {
    list: (server?: string): Promise<Container[]> => {
      const params = server ? `?server=${encodeURIComponent(server)}` : "";
      return request(`/containers${params}`);
    },

    get: (id: string, server?: string): Promise<Container> => {
      const params = server ? `?server=${encodeURIComponent(server)}` : "";
      return request(`/containers/${id}${params}`);
    },

    start: (id: string, server?: string): Promise<{ message: string }> => {
      const params = server ? `?server=${encodeURIComponent(server)}` : "";
      return request(`/containers/start/${id}${params}`, { method: "POST" });
    },

    stop: (id: string, server?: string): Promise<{ message: string }> => {
      const params = server ? `?server=${encodeURIComponent(server)}` : "";
      return request(`/containers/stop/${id}${params}`, { method: "POST" });
    },

    restart: (
      id: string,
      server?: string,
      pullLatest?: boolean
    ): Promise<{ message: string }> => {
      const params = new URLSearchParams();
      if (server) params.set("server", server);
      if (pullLatest) params.set("pull_latest", "true");
      const queryString = params.toString() ? `?${params.toString()}` : "";
      return request(`/containers/restart/${id}${queryString}`, {
        method: "POST",
      });
    },

    create: (
      container: CreateContainerRequest
    ): Promise<{ message: string }> => {
      return request("/containers/create", {
        method: "POST",
        body: JSON.stringify(container),
      });
    },
  },

  // Server operations
  servers: {
    list: (): Promise<Server[]> => request("/nodes"),

    get: (name: string): Promise<Server> => request(`/nodes/${name}`),

    // Samples the node's connections for this many seconds (1 to 60)
    isolation: (name: string, seconds = 10): Promise<IsolationReport> =>
      request(`/nodes/${enc(name)}/isolation?seconds=${seconds}`),
    setIsolation: (name: string, on: boolean): Promise<IsolationResult> =>
      request(`/nodes/${enc(name)}/isolation`, json("PUT", { on })),

    // Who connects to the node's own ports, sampled like isolation
    hostPorts: (name: string, seconds = 10): Promise<NodePortsReport> =>
      request(`/nodes/${enc(name)}/host-ports?seconds=${seconds}`),
    setHostPorts: (name: string, closed: boolean): Promise<NodePortsResult> =>
      request(`/nodes/${enc(name)}/host-ports`, json("PUT", { closed })),

    // Looks at the node now, which takes a few seconds
    checks: (name: string): Promise<CheckReport> => request(`/nodes/${enc(name)}/checks`),
    gatewayChecks: (): Promise<CheckReport> => request("/gateway/checks"),
    containerChecks: (name: string): Promise<ContainerReport> => request(`/nodes/${enc(name)}/container-checks`),
    acceptContainer: (name: string, container: string, reason: string): Promise<RunningContainer> =>
      request(`/nodes/${enc(name)}/container-checks/accept`, json("POST", { container, reason })),
    unacceptContainer: (name: string, container: string): Promise<void> =>
      request(`/nodes/${enc(name)}/container-checks/accept/${enc(container)}`, json("DELETE")),

    // Its minimum, and what runs there below profile
    minimum: (name: string, profile: ProfileName): Promise<NodeMinimum> =>
      request(`/nodes/${enc(name)}/minimum?profile=${profile}`),
    setMinimum: (name: string, minimum: ProfileName): Promise<NodeMinimum> =>
      request(`/nodes/${enc(name)}/minimum`, json("PUT", { minimum })),

    create: (
      server: Omit<Server, "id" | "created_at" | "updated_at">
    ): Promise<Server> => {
      return request("/nodes", {
        method: "POST",
        body: JSON.stringify(server),
      });
    },

    update: (name: string, server: Partial<Server>): Promise<Server> => {
      return request(`/nodes/${enc(name)}`, {
        method: "PUT",
        body: JSON.stringify(server),
      });
    },

    delete: (name: string): Promise<{ message: string }> => {
      return request(`/nodes/${name}`, { method: "DELETE" });
    },

    health: (name: string): Promise<ServerHealth> =>
      request(`/nodes/${enc(name)}/health`),

    installIngress: (
      name: string,
      opts: { port: number; bind?: string }
    ): Promise<{ message: string }> =>
      request(`/nodes/${enc(name)}/ingress`, {
        method: "POST",
        body: JSON.stringify(opts),
      }),

    prune: (
      name: string,
      all: boolean
    ): Promise<{ images_deleted: number; space_reclaimed: number }> =>
      request(`/nodes/${enc(name)}/prune${all ? "?all=true" : ""}`, {
        method: "POST",
      }),
  },

  joins: {
    list: (): Promise<NodeJoin[]> => request("/joins"),
    // DOCKTRINE_URL, and the machine's own addresses when not in a container
    defaults: (): Promise<{ public_url: string; suggestions: string[] | null; in_container: boolean }> =>
      request("/joins/defaults"),
    get: (id: number): Promise<NodeJoin> => request(`/joins/${id}`),
    create: (opts: {
      name?: string;
      ingress_port?: number;
      address?: string;
      base_url: string;
    }): Promise<NodeJoin> =>
      request("/joins", { method: "POST", body: JSON.stringify(opts) }),
    revoke: (id: number): Promise<{ message: string }> =>
      request(`/joins/${id}`, { method: "DELETE" }),
  },

  apps: {
    list: (): Promise<AppSummary[]> => request<AppSummary[]>("/apps").then(learn),

    get: (app: string, env: string): Promise<EnvironmentDetail> =>
      request(`/apps/${enc(app)}/${enc(env)}`),
    usage: (app: string, env: string): Promise<ContainerUse[]> => request(`/apps/${enc(app)}/${enc(env)}/usage`),

    findings: (app: string, env: string, f: FindingFilter = {}): Promise<EnvFindings> =>
      request(`/apps/${enc(app)}/${enc(env)}/findings?${findingQuery(f)}`),
    hold: (app: string, env: string, history = false): Promise<DeployHold> =>
      request(`/apps/${enc(app)}/${enc(env)}/hold${history ? "?history=true" : ""}`),
    setHold: (app: string, env: string, enabled: boolean): Promise<DeployHold> =>
      request(`/apps/${enc(app)}/${enc(env)}/hold`, { method: "PUT", body: JSON.stringify({ enabled }) }),
    acceptRisk: (app: string, env: string, body: { vuln_ids: string[]; reason: string; until?: string; for?: string }): Promise<RiskAcceptance[]> =>
      request(`/apps/${enc(app)}/${enc(env)}/hold/accept`, { method: "POST", body: JSON.stringify(body) }),
    revokeRisk: (app: string, env: string, vuln: string): Promise<void> =>
      request(`/apps/${enc(app)}/${enc(env)}/hold/accept/${enc(vuln)}`, { method: "DELETE" }),

    security: (app: string, env: string): Promise<SecurityView> =>
      request(`/apps/${enc(app)}/${enc(env)}/security`),
    // Without a trial it only checked (dry_run)
    trySecurity: (app: string, env: string, body: TryRequest): Promise<{ plan: TryPlan; trial?: SecurityTrial }> =>
      request(`/apps/${enc(app)}/${enc(env)}/security/try`, json("POST", body)),

    quarantine: (app: string, env: string): Promise<QuarantineView> =>
      request(`/apps/${enc(app)}/${enc(env)}/quarantine`),
    putInQuarantine: (app: string, env: string, reason: string): Promise<QuarantineView> =>
      request(`/apps/${enc(app)}/${enc(env)}/quarantine`, json("POST", { reason })),
    liftQuarantine: (app: string, env: string, how: "deploy" | "resume"): Promise<QuarantineView & { deployment?: Deployment }> =>
      request(`/apps/${enc(app)}/${enc(env)}/quarantine/lift`, json("POST", { how })),

    rollback: (
      app: string,
      env: string,
      deploymentId?: number
    ): Promise<Deployment> =>
      request(`/apps/${enc(app)}/${enc(env)}/rollback`, {
        method: "POST",
        body: deploymentId
          ? JSON.stringify({ deployment_id: deploymentId })
          : undefined,
      }),

    // Redeploys the running spec as this many replicas, one per node
    scale: (
      app: string,
      env: string,
      replicas: number,
      dryRun = false,
      nodes?: string[]
    ): Promise<ScaleResult> =>
      request(
        `/apps/${enc(app)}/${enc(env)}/scale${dryRun ? "?dry_run=true" : ""}`,
        json("POST", nodes ? { replicas, nodes } : { replicas })
      ),

    // Deploys the running spec at the newest commit and images
    update: (app: string, env: string): Promise<Deployment> =>
      request(`/apps/${enc(app)}/${enc(env)}/update`, json("POST")),

    checkUpdates: (app: string, env: string): Promise<UpdateInfo> =>
      request(`/apps/${enc(app)}/${enc(env)}/update/check`, json("POST")),

    destroy: (
      app: string,
      env: string,
      purge: boolean,
      deleteBackups = false,
      // Although it's in quarantine, which keeps what tells what happened
      quarantined = false
    ): Promise<DestroyResult> => {
      const params = new URLSearchParams();
      if (purge) params.set("purge", "true");
      if (deleteBackups) params.set("delete_backups", "true");
      if (quarantined) params.set("quarantined", "true");
      const query = params.toString() ? `?${params}` : "";
      return request(`/apps/${enc(app)}/${enc(env)}${query}`, { method: "DELETE" });
    },

    backups: {
      list: (app: string, env: string): Promise<BackupList> =>
        request(`/apps/${enc(app)}/${enc(env)}/backups`),
      // Starts one; poll the list for how it goes
      create: (app: string, env: string): Promise<Backup> =>
        request(`/apps/${enc(app)}/${enc(env)}/backups`, json("POST")),
      restore: (
        app: string,
        env: string,
        id: number,
        redeploy: boolean
      ): Promise<{ backup: Backup; deployment?: Deployment; message: string }> =>
        request(`/apps/${enc(app)}/${enc(env)}/backups/${id}/restore`, json("POST", { redeploy })),
      remove: (app: string, env: string, id: number): Promise<{ message: string }> =>
        request(`/apps/${enc(app)}/${enc(env)}/backups/${id}`, json("DELETE")),
    },

    secrets: {
      list: (app: string, env: string): Promise<SecretInfo[]> =>
        request(`/apps/${enc(app)}/${enc(env)}/secrets`),

      set: (
        app: string,
        env: string,
        values: Record<string, string>
      ): Promise<{ message: string }> =>
        request(`/apps/${enc(app)}/${enc(env)}/secrets`, {
          method: "PUT",
          body: JSON.stringify({ values }),
        }),

      delete: (
        app: string,
        env: string,
        key: string
      ): Promise<{ message: string }> =>
        request(`/apps/${enc(app)}/${enc(env)}/secrets/${enc(key)}`, {
          method: "DELETE",
        }),
    },

    logs: (app: string, env: string, opts: LogsRequest, onChunk: (text: string) => void) =>
      streamLogs(`/apps/${enc(app)}/${enc(env)}/logs`, opts, onChunk),
  },

  databases: {
    list: (): Promise<ManagedDatabase[]> => request("/databases"),
    // How each is right now too, asked of its node
    details: (): Promise<DatabaseDetails[]> => request("/databases?details=true"),
    get: (name: string): Promise<DatabaseDetails> => request(`/databases/${enc(name)}`),
    options: (): Promise<{
      versions: { major: string; minor: string; end_of_life: string; default?: boolean }[];
      min_memory_mb: number;
      memory_mb: number[];
    }> => request("/databases/options"),
    preflight: (body: DatabaseRequest, signal?: AbortSignal): Promise<{ checks: Check[] }> =>
      request("/databases/preflight", { ...json("POST", body), signal }),
    create: (body: DatabaseRequest): Promise<DatabaseChange> => request("/databases", json("POST", body)),
    start: (name: string): Promise<DatabaseChange> => request(`/databases/${enc(name)}/start`, json("POST")),
    stop: (name: string): Promise<DatabaseChange> => request(`/databases/${enc(name)}/stop`, json("POST")),
    restart: (name: string): Promise<DatabaseChange> => request(`/databases/${enc(name)}/restart`, json("POST")),
    contents: (name: string): Promise<DatabaseContents> => request(`/databases/${enc(name)}/contents`),
    addInner: (name: string, inner: string): Promise<void> => request(`/databases/${enc(name)}/databases`, json("POST", { name: inner })),
    setExtensions: (name: string, inner: string, body: { add: string[]; remove: string[] }): Promise<void> =>
      request(`/databases/${enc(name)}/databases/${enc(inner)}`, json("PATCH", body)),
    planDropInner: (name: string, inner: string): Promise<{ size_bytes: number; users: string[]; app?: string }> =>
      request(`/databases/${enc(name)}/databases/${enc(inner)}?dry_run=true`, json("DELETE")),
    dropInner: (name: string, inner: string): Promise<DatabaseChange> => request(`/databases/${enc(name)}/databases/${enc(inner)}`, json("DELETE")),
    addUser: (name: string, body: { name: string; database: string; rights: "read" | "write"; limit: number }): Promise<NewDatabasePassword> =>
      request(`/databases/${enc(name)}/users`, json("POST", body)),
    setUserPassword: (name: string, user: string): Promise<NewDatabasePassword> =>
      request(`/databases/${enc(name)}/users/${enc(user)}/password`, json("POST")),
    setUserLimit: (name: string, user: string, limit: number): Promise<void> =>
      request(`/databases/${enc(name)}/users/${enc(user)}`, json("PATCH", { limit })),
    removeUser: (name: string, user: string): Promise<void> => request(`/databases/${enc(name)}/users/${enc(user)}`, json("DELETE")),
    // all: also those that can be changed, which takes a running database
    settings: (name: string, all = false): Promise<DatabaseSettings> => request(`/databases/${enc(name)}/settings${all ? "?all=true" : ""}`),
    preflightSettings: (name: string, body: DatabaseSettingsRequest, signal?: AbortSignal): Promise<{ checks: Check[]; changed: string[]; restart: boolean }> =>
      request(`/databases/${enc(name)}/settings/preflight`, { ...json("POST", body), signal }),
    setSettings: (name: string, body: DatabaseSettingsRequest): Promise<DatabaseChange> => request(`/databases/${enc(name)}/settings`, json("PATCH", body)),
    preflightUpgrade: (name: string, version: string, signal?: AbortSignal): Promise<UpgradePlan> =>
      request(`/databases/${enc(name)}/upgrade/preflight`, { ...json("POST", { version }), signal }),
    upgrade: (name: string, version: string): Promise<DatabaseChange> => request(`/databases/${enc(name)}/upgrade`, json("POST", { version })),
    preflightReplica: (name: string, node: string, signal?: AbortSignal): Promise<{ checks: Check[]; node: string; size_bytes: number }> =>
      request(`/databases/${enc(name)}/replicas/preflight`, { ...json("POST", { node }), signal }),
    addReplica: (name: string, node: string): Promise<DatabaseChange> => request(`/databases/${enc(name)}/replicas`, json("POST", { node })),
    rebuildReplica: (name: string, number: number): Promise<DatabaseChange> => request(`/databases/${enc(name)}/replicas/${number}/rebuild`, json("POST")),
    removeReplica: (name: string, number: number): Promise<DatabaseChange> => request(`/databases/${enc(name)}/replicas/${number}`, json("DELETE")),
    // Changes nothing
    planPromotion: (name: string, number: number): Promise<PromotionPlan> => request(`/databases/${enc(name)}/replicas/${number}/promote/preflight`, json("POST")),
    promote: (name: string, number: number, force: boolean): Promise<DatabaseChange> =>
      request(`/databases/${enc(name)}/replicas/${number}/promote`, json("POST", { force })),
    destroy: (name: string, deleteData: boolean): Promise<DatabaseChange> =>
      request(`/databases/${enc(name)}?delete_data=${deleteData}`, json("DELETE")),
    planDestroy: (name: string, deleteData: boolean): Promise<{ node: string; removes: string[]; keeps: string[]; apps: string[] }> =>
      request(`/databases/${enc(name)}?dry_run=true&delete_data=${deleteData}`, json("DELETE")),
    snapshots: (name: string): Promise<DatabaseSnapshots> => request(`/databases/${enc(name)}/snapshots`),
    snapshot: (name: string, note = ""): Promise<DatabaseSnapshot> => request(`/databases/${enc(name)}/snapshots`, json("POST", { note })),
    preflightRestore: (name: string, body: RestoreRequest, signal?: AbortSignal): Promise<RestorePlan> =>
      request(`/databases/${enc(name)}/restore/preflight`, { ...json("POST", body), signal }),
    // The answer has the new one, unless it's in place
    restore: (name: string, body: RestoreRequest): Promise<DatabaseChange> => request(`/databases/${enc(name)}/restore`, json("POST", body)),
    confirmRestore: (name: string): Promise<DatabaseChange> => request(`/databases/${enc(name)}/restore/confirm`, json("POST")),
    undoRestore: (name: string): Promise<DatabaseChange> => request(`/databases/${enc(name)}/restore/undo`, json("POST")),
    importSources: (name: string): Promise<DatabaseImportSource[]> => request(`/databases/${enc(name)}/import/sources`),
    preflightImport: (name: string, body: DatabaseImportRequest, signal?: AbortSignal): Promise<DatabaseImportPlan> =>
      request(`/databases/${enc(name)}/import/preflight`, { ...json("POST", body), signal }),
    import: (name: string, body: DatabaseImportRequest): Promise<DatabaseChange> => request(`/databases/${enc(name)}/import`, json("POST", body)),
    // What is left out stays
    setSnapshots: (name: string, body: { keep_days?: number; daily_at?: string }): Promise<DatabaseSnapshots> =>
      request(`/databases/${enc(name)}/snapshots`, json("PUT", body)),
    // Tested from the node first, which can take a minute
    setS3: (name: string, body: S3Request): Promise<DatabaseSnapshots & { new_key?: NewS3Key }> =>
      request(`/databases/${enc(name)}/snapshots/s3`, json("PUT", body)),
    confirmS3: (name: string, key: string): Promise<DatabaseSnapshots> => request(`/databases/${enc(name)}/snapshots/s3/confirm`, json("POST", { key })),
    testS3: (name: string): Promise<DatabaseSnapshots> => request(`/databases/${enc(name)}/snapshots/s3/test`, json("POST")),
    removeS3: (name: string): Promise<DatabaseSnapshots> => request(`/databases/${enc(name)}/snapshots/s3`, json("DELETE")),
    monitoring: (name: string, days: number): Promise<DatabaseMonitoring> => request(`/databases/${enc(name)}/monitoring?days=${days}`),
    // What is left out stays
    setAlerts: (name: string, body: Partial<AlertLimits>): Promise<MonitorSummary> => request(`/databases/${enc(name)}/alerts`, json("PATCH", body)),
    logs: (name: string, opts: LogsRequest, onChunk: (text: string) => void) => streamLogs(`/databases/${enc(name)}/logs`, opts, onChunk),
    // Also approves one that a deploy asked for
    link: (name: string, body: { app: string; environment: string; dbname?: string; secret?: string; replicas_secret?: string }): Promise<DatabaseChange> =>
      request(`/databases/${enc(name)}/links`, json("POST", body)),
    // Also refuses one
    unlink: (name: string, app: string, env: string): Promise<DatabaseChange> =>
      request(`/databases/${enc(name)}/links/${enc(app)}/${enc(env)}`, json("DELETE")),
    planUnlink: (name: string, app: string, env: string): Promise<{ apps: string[]; deletes: string[]; keeps: string[] }> =>
      request(`/databases/${enc(name)}/links/${enc(app)}/${enc(env)}?dry_run=true`, json("DELETE")),
    rotate: (name: string, app: string, env: string): Promise<DatabaseChange> =>
      request(`/databases/${enc(name)}/links/${enc(app)}/${enc(env)}/rotate`, json("POST")),
  },

  config: (): Promise<{
    registry: string;
    registry_builtin: boolean;
    builtin_registry: string;
    npm_configured: boolean;
    // The load balancer or NPM takes new hostnames
    routes_hostnames: boolean;
  }> => request("/config"),

  // The built-in registry
  dashboard: (): Promise<Dashboard> => request("/dashboard"),

  registry: {
    get: (): Promise<RegistryOverview> => request("/registry"),
    repos: (): Promise<RegistryRepo[]> => request("/registry/repos"),
    // Every repository's tags without repo, newest first
    tags: (repo?: string): Promise<RegistryTag[]> =>
      request(`/registry/tags${repo ? `?repo=${enc(repo)}` : ""}`),
    deleteTag: (repo: string, tag: string): Promise<{ message: string }> =>
      request(`/registry/tags?repo=${enc(repo)}&tag=${enc(tag)}`, { method: "DELETE" }),
    gc: (keepUntagged = false): Promise<RegistryGCResult> =>
      request(`/registry/gc${keepUntagged ? "?keep_untagged=true" : ""}`, { method: "POST" }),
  },

  // Reading what to launch, to fill in the form
  launch: {
    inspectStack: (body: { source: GitSource } | { compose: string }): Promise<StackInfo> =>
      request("/stacks/inspect", json("POST", body)),
    inspectImage: (image: string): Promise<ImageInfo> =>
      request(`/images/inspect?image=${enc(image)}`),
    // Whether the server can run it: resources, ports, ingress, DNS
    preflight: (body: PreflightRequest, signal?: AbortSignal): Promise<{ checks: Check[] }> =>
      request("/launch/preflight", { ...json("POST", body), signal }),
    // Known apps, to start the form from
    catalog: (): Promise<Preset[]> => request("/catalog"),
    // Whether hostnames resolve to the gateway; fresh skips the server's cache
    checkDNS: (hostnames: string[], fresh = false, signal?: AbortSignal): Promise<DNSReport> =>
      request(`/dns/check?hostnames=${enc(hostnames.join(","))}${fresh ? "&fresh=true" : ""}`, { signal }),
  },

  keys: {
    list: (): Promise<ApiKeyInfo[]> => request("/keys"),

    // The response is the only time the full key is available
    create: (name: string, limits: ApiKeyLimits = {}): Promise<ApiKeyInfo & { key: string }> =>
      request("/keys", json("POST", { name, ...limits })),

    update: (id: number, change: ApiKeyChange): Promise<ApiKeyInfo> => request(`/keys/${id}`, json("PATCH", change)),

    // How many days new keys last by default; 0: they don't expire
    settings: (): Promise<{ expiry_days: number }> => request("/keys/settings"),
    setDefaultExpiry: (expiry_days: number): Promise<{ expiry_days: number }> =>
      request("/keys/settings", json("PATCH", { expiry_days })),

    revoke: (id: number): Promise<{ message: string }> =>
      request(`/keys/${id}`, { method: "DELETE" }),
  },

  // Requests of one's API keys: only their owner, signed in, sees them
  approvals: {
    get: (id: string): Promise<Approval> => request(`/approvals/${enc(id)}`),
    approve: (id: string): Promise<ApprovalState> => request(`/approvals/${enc(id)}/approve`, { method: "POST" }),
    deny: (id: string): Promise<ApprovalState> => request(`/approvals/${enc(id)}/deny`, { method: "POST" }),
  },

  // Taking over what Portainer runs; needs import.run
  imports: {
    analyze: (body: { url: string; token: string; insecure?: boolean }): Promise<ImportPlan> =>
      request("/import/portainer/analyze", json("POST", body)),
    apply: (body: { plan_id: string; items: ImportSelection[]; skip_backup?: boolean }): Promise<ImportRun> =>
      request("/import/portainer/apply", json("POST", body)),
    run: (id: string): Promise<ImportRun> => request(`/import/runs/${enc(id)}`),
    runs: (): Promise<ImportRun[]> => request("/import/runs"),
  },

  deployments: {
    list: (limit = 100): Promise<Deployment[]> => request(`/deployments?limit=${limit}`),

    get: (id: number): Promise<Deployment> => request(`/deployments/${id}`),

    // Redeploys a stored spec as-is: same image, no build
    create: (spec: Spec): Promise<Deployment> =>
      request("/deployments", { method: "POST", body: JSON.stringify(spec) }),
  },
};

const enc = encodeURIComponent;

function auditQuery(f: AuditFilter): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(f)) {
    if (v !== undefined && v !== null && v !== "") q.set(k, String(v));
  }
  return q.toString();
}

export { ApiError };
