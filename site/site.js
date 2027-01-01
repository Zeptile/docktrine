// Docktrine's front page, docs viewer and API reference. No build step: the
// docs are the repository's own Markdown, fetched and rendered here, so the
// site can never drift from them. Routes live in the hash:
//   #/                      home
//   #/docs/<slug>[/<id>]    a guide, optionally at a heading
//   #/api[/<id>]            the API reference, optionally at a tag or endpoint

const REPO = "https://github.com/Zeptile/docktrine";
const MARKED = "https://cdn.jsdelivr.net/npm/marked@15.0.12/lib/marked.esm.js";
const HLJS = "https://cdn.jsdelivr.net/gh/highlightjs/cdn-release@11.11.1/build/es/highlight.min.js";

const DOCS = [
  { group: "Get started", items: [
    { slug: "gateway", path: "deploy/README.md", title: "Install the server", blurb: "One command on your gateway, then add nodes" },
    { slug: "migrating", path: "docs/migrating.md", title: "Migrating an existing install", blurb: "From NPM or SSH tunnels to the load balancer" },
    { slug: "cli", path: "docs/cli.md", title: "CLI", blurb: "Install, commands and the Claude Code skill" },
    { slug: "manifest", path: "docs/manifest.md", title: "docktrine.yaml", blurb: "Every field, images, Compose apps, previews" },
  ]},
  { group: "Running apps", items: [
    { slug: "launching", path: "docs/launching.md", title: "Launching apps", blurb: "Known apps, Git stacks, preflight, updates" },
    { slug: "operations", path: "docs/operations.md", title: "Deploys, backups & shells", blurb: "How deploys work, backups and restores" },
    { slug: "databases", path: "docs/databases.md", title: "Managed databases", blurb: "PostgreSQL for your apps: links, snapshots, restore, replicas, a lost node" },
    { slug: "dashboard", path: "docs/dashboard.md", title: "Dashboard", blurb: "What needs attention, usage and disk projections" },
    { slug: "import-portainer", path: "docs/import-portainer.md", title: "Moving from Portainer", blurb: "Take over stacks and containers, data included" },
  ]},
  { group: "Teams & automation", items: [
    { slug: "access", path: "docs/access.md", title: "Access & audit log", blurb: "Roles, scoped grants, teams, passkeys and codes, API keys" },
    { slug: "alerts", path: "docs/alerts.md", title: "Alerts", blurb: "Webhooks, Discord, Slack, ntfy and email; the heartbeat; checking signatures" },
    { slug: "routes", path: "docs/routes.md", title: "Routes & load balancer", blurb: "Custom routes, TCP and UDP, troubleshooting" },
    { slug: "firewall", path: "docs/firewall.md", title: "Web application firewall", blurb: "Detect and block attacks, read events, false positives, rate limits, bans" },
    { slug: "containers", path: "docs/containers.md", title: "Container security", blurb: "Profiles, a node's minimum and own ports, checks, quarantine" },
    { slug: "network", path: "docs/network.md", title: "Private network", blurb: "Private services, your devices, isolation and key rotation" },
    { slug: "mcp", path: "docs/mcp.md", title: "AI assistants (MCP)", blurb: "Run Docktrine from Claude Code and others" },
  ]},
  { group: "Reference", items: [
    { slug: "server", path: "docs/server.md", title: "Server configuration", blurb: "Environment variables and the registry" },
  ]},
  { group: "Roadmap", items: [
    { slug: "roadmap", path: "docs/roadmap.md", title: "What's next", blurb: "The next milestones and why in that order" },
    { slug: "load-balancer", path: "docs/roadmap/load-balancer.md", title: "Load balancer (shipped)", blurb: "Why it exists and the decisions behind it" },
    { slug: "waf", path: "docs/roadmap/waf.md", title: "Web application firewall", blurb: "Blocked attacks, CVE patches and an event log" },
    { slug: "private-network", path: "docs/roadmap/private-network.md", title: "Private services and dial-in", blurb: "Apps and people on the network by name: why, and the decisions" },
    { slug: "security", path: "docs/roadmap/security.md", title: "Security", blurb: "Alerts, second factor, approvals, limits and bans: why, and the decisions" },
    { slug: "managed-databases", path: "docs/roadmap/managed-databases.md", title: "Managed databases (built)", blurb: "Why it exists and the decisions behind it" },
    { slug: "blob-storage", path: "docs/roadmap/blob-storage.md", title: "Blob storage", blurb: "Object storage spread across your nodes" },
    { slug: "static-hosting", path: "docs/roadmap/static-hosting.md", title: "Static hosting and CDN", blurb: "Sites served from blob storage, like CloudFront" },
    { slug: "compute-queue", path: "docs/roadmap/compute-queue.md", title: "Compute queue", blurb: "Jobs on any node with room, spare machines included" },
  ]},
];
const PAGES = DOCS.flatMap((g) => g.items.map((d) => ({ ...d, group: g.group })));
const byPath = new Map(PAGES.map((d) => [d.path, d]));
const bySlug = new Map(PAGES.map((d) => [d.slug, d]));

const view = document.getElementById("view");
const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);

/* ---------------- Icons (Lucide shapes, drawn in currentColor) ---------------- */
const ICONS = {
  rocket: '<path d="M4.5 16.5c-1.5 1.26-2 5-2 5s3.74-.5 5-2c.71-.84.7-2.13-.09-2.91a2.18 2.18 0 0 0-2.91-.09z"/><path d="m12 15-3-3a22 22 0 0 1 2-3.95A12.88 12.88 0 0 1 22 2c0 2.72-.78 7.5-6 11a22.35 22.35 0 0 1-4 2z"/><path d="M9 12H4s.55-3.03 2-4c1.62-1.08 5 0 5 0"/><path d="M12 15v5s3.03-.55 4-2c1.08-1.62 0-5 0-5"/>',
  zap: '<path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z"/>',
  branch: '<line x1="6" x2="6" y1="3" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>',
  server: '<rect width="20" height="8" x="2" y="2" rx="2"/><rect width="20" height="8" x="2" y="14" rx="2"/><line x1="6" x2="6.01" y1="6" y2="6"/><line x1="6" x2="6.01" y1="18" y2="18"/>',
  package: '<path d="m7.5 4.27 9 5.15"/><path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z"/><path d="m3.3 7 8.7 5 8.7-5"/><path d="M12 22V12"/>',
  lock: '<rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>',
  archive: '<rect width="20" height="5" x="2" y="3" rx="1"/><path d="M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8"/><path d="M10 12h4"/>',
  grid: '<rect width="7" height="7" x="3" y="3" rx="1"/><rect width="7" height="7" x="14" y="3" rx="1"/><rect width="7" height="7" x="14" y="14" rx="1"/><rect width="7" height="7" x="3" y="14" rx="1"/>',
  refresh: '<path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16"/><path d="M16 16h5v5"/>',
  import: '<path d="M12 3v12"/><path d="m8 11 4 4 4-4"/><path d="M8 5H4a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V7a2 2 0 0 0-2-2h-4"/>',
  shield: '<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/>',
  terminal: '<polyline points="4 17 10 11 4 5"/><line x1="12" x2="20" y1="19" y2="19"/>',
  activity: '<path d="M22 12h-4l-3 9L9 3l-3 9H2"/>',
  bot: '<path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/>',
  copy: '<rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>',
  check: '<path d="M20 6 9 17l-5-5"/>',
  arrow: '<path d="M5 12h14"/><path d="m12 5 7 7-7 7"/>',
  book: '<path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20"/>',
  chevron: '<path d="m9 18 6-6-6-6"/>',
  file: '<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4"/>',
  pencil: '<path d="M21.17 6.81a1 1 0 0 0-3.99-3.99L3.84 16.17a2 2 0 0 0-.5.83l-1.32 4.35a.5.5 0 0 0 .62.62l4.35-1.32a2 2 0 0 0 .83-.5z"/>',
  hash: '<line x1="4" x2="20" y1="9" y2="9"/><line x1="4" x2="20" y1="15" y2="15"/><line x1="10" x2="8" y1="3" y2="21"/><line x1="16" x2="14" y1="3" y2="21"/>',
  bell: '<path d="M10.27 21a2 2 0 0 0 3.46 0"/><path d="M3.26 15.33A1 1 0 0 0 4 17h16a1 1 0 0 0 .74-1.67C19.41 13.96 18 12.5 18 8A6 6 0 0 0 6 8c0 4.5-1.41 5.96-2.74 7.33"/>',
  key: '<circle cx="7.5" cy="15.5" r="5.5"/><path d="m21 2-9.6 9.6"/><path d="m15.5 7.5 3 3L22 7l-3-3"/>',
  route: '<circle cx="6" cy="19" r="3"/><path d="M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15"/><circle cx="18" cy="5" r="3"/>',
  laptop: '<path d="M20 16V7a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v9m16 0H4m16 0 1.28 2.55a1 1 0 0 1-.9 1.45H3.62a1 1 0 0 1-.9-1.45L4 16"/>',
  scan: '<path d="M3 7V5a2 2 0 0 1 2-2h2M17 3h2a2 2 0 0 1 2 2v2M21 17v2a2 2 0 0 1-2 2h-2M7 21H5a2 2 0 0 1-2-2v-2"/><circle cx="12" cy="12" r="3"/><path d="m16 16-1.9-1.9"/>',
  ban: '<circle cx="12" cy="12" r="10"/><path d="m4.9 4.9 14.2 14.2"/>',
  menu: '<line x1="4" x2="20" y1="6" y2="6"/><line x1="4" x2="20" y1="12" y2="12"/><line x1="4" x2="20" y1="18" y2="18"/>',
};
const icon = (name) => `<svg viewBox="0 0 24 24" aria-hidden="true">${ICONS[name] || ""}</svg>`;

/* ---------------- Shared helpers ---------------- */
let libs;
function loadLibs() {
  libs ??= Promise.all([import(MARKED), import(HLJS)]).then(([m, h]) => ({ marked: m.marked, hljs: h.default }));
  return libs;
}

const fetched = new Map();
function fetchText(path) {
  if (!fetched.has(path)) {
    fetched.set(path, fetch(path).then((r) => {
      if (!r.ok) throw new Error(`${path}: ${r.status}`);
      return r.text();
    }));
  }
  return fetched.get(path);
}

// GitHub's heading ids, so links written for GitHub land in the same place.
function slugger() {
  const seen = new Map();
  return (text) => {
    let s = text.toLowerCase().trim().replace(/[^\p{L}\p{N}\s_-]/gu, "").replace(/\s/g, "-");
    const n = seen.get(s) ?? 0;
    seen.set(s, n + 1);
    return n ? `${s}-${n}` : s;
  };
}

const LANGS = { sh: "bash", shell: "bash", console: "bash", yml: "yaml", env: "ini", dotenv: "ini" };
function codeBlock(text, lang = "", highlightFn) {
  const wrap = document.createElement("div");
  wrap.className = "code";
  const label = lang && !["text", "plaintext"].includes(lang) ? `<span class="lang">${esc(lang)}</span>` : "";
  wrap.innerHTML = `${label}<pre><code></code></pre><button class="copy" type="button" aria-label="Copy">${icon("copy")}</button>`;
  const code = $("code", wrap);
  if (highlightFn) code.innerHTML = highlightFn(text, lang);
  else code.textContent = text;
  wrap.dataset.copy = text;
  return wrap;
}
function codeHTML(text, lang = "", highlighted) {
  const label = lang ? `<span class="lang">${esc(lang)}</span>` : "";
  return `<div class="code" data-copy="${esc(text)}">${label}<pre><code>${highlighted ?? esc(text)}</code></pre><button class="copy" type="button" aria-label="Copy">${icon("copy")}</button></div>`;
}
function highlighter(hljs) {
  return (text, lang) => {
    const l = LANGS[lang] || lang;
    if (l && hljs.getLanguage(l)) return hljs.highlight(text, { language: l, ignoreIllegals: true }).value;
    return esc(text);
  };
}

document.addEventListener("click", async (e) => {
  const btn = e.target.closest(".copy");
  if (!btn) return;
  const text = btn.closest("[data-copy]")?.dataset.copy ?? "";
  try {
    await navigator.clipboard.writeText(text.replace(/\n$/, ""));
    btn.classList.add("done");
    btn.innerHTML = icon("check");
    setTimeout(() => { btn.classList.remove("done"); btn.innerHTML = icon("copy"); }, 1600);
  } catch { /* clipboard refused: nothing useful to do */ }
});

function setNav(name) {
  $$(".topnav a").forEach((a) => a.classList.toggle("active", a.dataset.nav === name));
}

/* ---------------- Theme ---------------- */
$("#theme-toggle").addEventListener("click", () => {
  const dark = document.documentElement.classList.toggle("dark");
  localStorage.setItem("theme", dark ? "dark" : "light");
});

/* ---------------- Home ---------------- */
const MANIFEST = `app: invoicer
build:
  dockerfile: Dockerfile
environments:
  prod:
    node: node1
    hostnames: [invoicer.example.com]
    port: 8080
    secrets: [DATABASE_URL]
    healthcheck: /healthz
  dev:
    node: homelab
    hostnames: [invoicer.dev.example.com]
    port: 8080`;

// The four milestones since the first release, each with a look inside
const PLATFORM = [
  { icon: "route", title: "Load balancer", link: "routes", more: "Routes & load balancer",
    text: "HTTP, TCP and UDP on one public address, with certificates it renews itself. Routes come from your apps, and replicas on several nodes cover for each other.",
    points: ["Health checks, failover and backups", "Balancing and sticky sessions", "Every change can be reverted"],
    demo: `<div class="demo flow-demo" aria-hidden="true">
      <span class="fd-host">shop.example.com</span>
      <svg viewBox="0 0 300 60" preserveAspectRatio="none"><path d="M150 0C150 34 50 26 50 60"/><path d="M150 0V60"/><path class="off" d="M150 0C150 34 250 26 250 60"/></svg>
      <span class="fd-nodes"><span><i class="light light-live"></i>node1<b>52%</b></span><span><i class="light light-live"></i>node2<b>48%</b></span><span class="down"><i class="light light-down"></i>homelab<b>down</b></span></span>
    </div>` },
  { icon: "shield", title: "Web application firewall", link: "firewall", more: "The firewall",
    text: "The OWASP Core Rule Set in front of every HTTP route, in detect or block. Signed patches for exploited CVEs arrive between releases.",
    points: ["Virtual patches, and your own", "Rate limits, and bans that stick", "Image scanning that can hold a deploy"],
    demo: `<div class="demo log-demo" aria-hidden="true">
      <p><b class="bad">403</b><span>GET /?x=\${jndi:ldap://…}</span><em>VP-0002 Log4Shell</em></p>
      <p><b class="bad">403</b><span>GET /search?q=' OR 1=1--</span><em>942100 SQL injection</em></p>
      <p><b class="warn">429</b><span>POST /login</span><em>Rate limit</em></p>
      <p><b class="ok">200</b><span>GET /products/walnut-desk</span><em>passed</em></p>
    </div>` },
  { icon: "lock", title: "Private network", link: "network", more: "The private network",
    text: "Apps say what they offer and what they use. They reach each other by name over WireGuard, on any node, and everything else is refused.",
    points: ["Nodes behind NAT, no open ports", "Dial in from your laptop or phone", "Hostnames only your devices can open"],
    demo: `<div class="demo yaml-demo" aria-hidden="true">
      <pre><i># shop-db</i>\n<b>private:</b>\n  - <b>port:</b> 5432\n    <b>allow:</b> [shop/prod]</pre>
      <pre><i># shop</i>\n<b>uses:</b> [shop-db/prod]\n\n<u>prod.shop-db.internal:5432</u></pre>
    </div>` },
  { icon: "key", title: "Security", link: "access", more: "Access and security",
    text: "Passkeys and one-time codes for people, expiring keys for machines, and a question to you before a key does something sensitive.",
    points: ["Roles down to one environment", "Alerts by Discord, Slack, ntfy, email", "An audit log that shows tampering"],
    demo: `<div class="demo ask-demo" aria-hidden="true">
      <p class="ask-line">${icon("bell")}<span><strong>The key <code>agent</code> wants to deploy billing/prod</strong><small>It reaches the node itself, so it needs your OK.</small></span></p>
      <p class="ask-buttons"><span class="yes">Approve</span><span>Refuse</span></p>
    </div>` },
];

const FEATURES = [
  { icon: "rocket", title: "Ship", sub: "From commit to HTTPS", items: [
    { icon: "zap", title: "Zero-downtime deploys", text: "The old container serves until the new one is healthy and routed.", link: "operations/how-deploys-work" },
    { icon: "branch", title: "Previews for any branch", text: "Each on its own hostname, cleaned up after a few days.", link: "manifest/preview-environments" },
    { icon: "package", title: "A registry built in", text: "At your server's address, behind its TLS. Or bring your own.", link: "server/built-in-registry" },
    { icon: "lock", title: "Encrypted secrets", text: "Write-only, encrypted at rest, never in your repository.", link: "manifest/secrets" },
  ]},
  { icon: "server", title: "Run", sub: "Your machines, looked after", items: [
    { icon: "server", title: "Nodes in one command", text: "Paste one line on a fresh machine. No node agent, no open Docker port.", link: "gateway/add-nodes" },
    { icon: "copy", title: "Replicas and failover", text: "An app on several nodes keeps serving when one goes away.", link: "manifest/replicas" },
    { icon: "archive", title: "Volume backups", text: "Before upgrades if you like, with one-click restore.", link: "operations/backups" },
    { icon: "refresh", title: "Update checks", text: "New commits and image tags, updated from the app's page.", link: "launching/updates" },
  ]},
  { icon: "shield", title: "Protect", sub: "Watching while you don't", items: [
    { icon: "bell", title: "Alerts and a heartbeat", text: "To a webhook, Discord, Slack, ntfy or email, even when the server is down.", link: "alerts" },
    { icon: "ban", title: "Rate limits and bans", text: "Per visitor, with a preset for sign-in pages.", link: "firewall/rate-limits" },
    { icon: "scan", title: "Image scanning", text: "Exploited CVEs in what you run, and holds on deploys that add one.", link: "firewall/vulnerable-images" },
    { icon: "activity", title: "A dashboard that warns early", text: "What needs attention, and when each disk will fill.", link: "dashboard" },
  ]},
  { icon: "book", title: "Share", sub: "Safe for a whole team", items: [
    { icon: "shield", title: "Scoped access", text: "Roles per server, app or environment, teams and invites.", link: "access" },
    { icon: "laptop", title: "docktrine connect", text: "A private database on 127.0.0.1, for those allowed to reach it.", link: "network/your-devices" },
    { icon: "terminal", title: "Shells in the browser", text: "Into any container or node, every session logged.", link: "operations/shells" },
    { icon: "import", title: "Leave Portainer in place", text: "Take over running stacks, volumes and all.", link: "import-portainer" },
  ]},
];

const CATALOG = [
  { name: "Uptime Kuma", what: "Status pages", c: "#3fa86b", logo: "uptimekuma" },
  { name: "n8n", what: "Workflows", c: "#ea4b71", logo: "n8n" },
  { name: "Gitea", what: "Git hosting", c: "#609926", logo: "gitea" },
  { name: "Umami", what: "Analytics", c: "#1d1d1f", logo: "umami" },
  { name: "Plausible", what: "Analytics", c: "#5850ec", logo: "plausibleanalytics" },
  { name: "Sentry", what: "Error tracking", c: "#362d59", logo: "sentry" },
];

const SHOTS = [
  { key: "apps", tab: "Apps", title: "Every environment at a glance", text: "Release, address and recent deploys of each one.", url: "docktrine.example.com/#/apps" },
  { key: "routes", tab: "Routes", title: "Routes, drawn", text: "Where each hostname's requests go, and what's healthy.", url: "docktrine.example.com/#/routes" },
  { key: "firewall-events", tab: "Firewall", title: "What the firewall stopped", text: "Every match with its rule, and a way to allow a false alarm.", url: "docktrine.example.com/#/firewall/events" },
  { key: "network-links-all", tab: "Links", title: "Who talks to whom", text: "Every app and the private services it's allowed to use.", url: "docktrine.example.com/#/network/links" },
  { key: "vulnerabilities", tab: "Vulnerabilities", title: "Known holes, before others find them", text: "Critical and exploited CVEs in the images you run.", url: "docktrine.example.com/#/apps/shop/production/vulnerabilities" },
  { key: "dashboard", tab: "Dashboard", title: "A dashboard that warns early", text: "What needs a look, traffic, and when disks fill.", url: "docktrine.example.com/#/dashboard" },
];

function renderHome() {
  setNav("home");
  document.title = "Docktrine · Deploy to your own Docker servers with one command";
  view.innerHTML = `
  <section class="hero">
    <div class="wrap hero-grid">
      <div>
        <span class="eyebrow"><span class="light light-live"></span> Self-hosted · open source · Apache-2.0</span>
        <h1>Your servers.<br>One file.<br><em>One command.</em></h1>
        <p class="lede">Docktrine turns <strong>the Docker machines you already have</strong> into a small platform. Run <code>docktrine deploy</code> and your app is built, shipped and live on its own HTTPS hostname, behind a load balancer, a firewall and a private network that are already there.</p>
        <div class="hero-ctas">
          <a class="btn btn-brass" href="#/docs/gateway">${icon("rocket")} Get started</a>
          <a class="btn btn-ghost-dark" href="#/docs/manifest">${icon("book")} Read the docs</a>
        </div>
        <div class="install">
          <span class="install-label">Install on your server</span>
          ${codeHTML("curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash")}
        </div>
      </div>
      <div class="term" aria-label="A terminal deploying an app with docktrine deploy prod">
        <div class="term-bar"><i></i><i></i><i></i><span id="term-dir">~/code/invoicer</span>
          <span class="term-tabs">${SCENES.map((sc, i) => `<button type="button" class="term-tab${i ? "" : " on"}" data-scene="${i}">${sc.tab}</button>`).join("")}</span></div>
        <div class="term-body" id="term"></div>
      </div>
    </div>
  </section>

  <div class="wrap gauges">
    <div class="riveted gauge-row">
      ${[["1", "File to write", "docktrine init writes it"], ["1", "Command to deploy", "build, push, start, route"], ["0", "Open ports on your nodes", "they dial out over WireGuard"], ["0", "Seconds of downtime", "old serves until new is ready"]]
        .map(([n, label, text]) => `<div><span class="nixie">${n}</span><div><span class="eyebrow">${label}</span><p>${text}</p></div></div>`).join("")}
    </div>
  </div>

  <section class="block wrap">
    <div class="section-head">
      <span class="eyebrow">More than deploys</span>
      <h2>The platform around your apps, built in.</h2>
      <p>No reverse proxy to configure, no VPN to set up, no security product to buy. Each part knows your apps, so there's little left to set.</p>
    </div>
    <div class="platform">
      ${PLATFORM.map((p) => `<article class="riveted plat">
        <div class="plat-text">
          <h3><span class="icon">${icon(p.icon)}</span>${esc(p.title)}</h3>
          <p>${esc(p.text)}</p>
          <ul>${p.points.map((x) => `<li>${icon("check")}${esc(x)}</li>`).join("")}</ul>
          <a href="#/docs/${p.link}">${esc(p.more)} ${icon("arrow")}</a>
        </div>
        ${p.demo}
      </article>`).join("")}
    </div>
  </section>

  <section class="block wrap">
    <div class="section-head">
      <span class="eyebrow">The web UI</span>
      <h2>Everything you run, on one panel.</h2>
      <p>The CLI is for shipping. The web UI is for everyone else on the team: what's live, what changed, who did it, and the logs when something breaks.</p>
    </div>
    <div class="shots">
      <div class="shot-notes" role="tablist" aria-label="Pages of the web UI">
        ${SHOTS.map((s, i) => `<button class="shot-note${i ? "" : " on"}" role="tab" id="tab-${s.key}" aria-controls="shot-frame" aria-selected="${!i}" tabindex="${i ? -1 : 0}" data-pick="${s.key}"><span class="tab">${esc(s.tab)}</span><span class="note"><strong>${esc(s.title)}</strong><small>${esc(s.text)}</small></span></button>`).join("")}
      </div>
      <div class="frame" id="shot-frame" role="tabpanel" aria-labelledby="tab-${SHOTS[0].key}">
        <div class="frame-bar"><i></i><i></i><i></i><span id="shot-url">${SHOTS[0].url}</span></div>
        ${SHOTS.map((s, i) => `<div class="shot${i ? "" : " on"}" data-shot="${s.key}">
          <img class="theme-img-light" src="docs/assets/screenshots/${s.key}-light.png" alt="${esc(s.title)}" width="2560" height="1719" loading="${i ? "lazy" : "eager"}">
          <img class="theme-img-dark" src="docs/assets/screenshots/${s.key}-dark.png" alt="${esc(s.title)}" width="2560" height="1719" loading="${i ? "lazy" : "eager"}">
        </div>`).join("")}
      </div>
    </div>
  </section>

  <section class="block wrap">
    <div class="section-head">
      <span class="eyebrow">How little you write</span>
      <h2>This is the whole setup.</h2>
      <p>Run <code>docktrine init</code> in your repository and it writes this for you: it finds your Dockerfile or compose file, the port, your node and your domain, and tells you what it assumed.</p>
    </div>
    <div class="manifest-split">
      <div id="manifest-code"></div>
      <ul class="happens">
        <li><span class="light light-live"></span><div><strong>Builds and pushes the image</strong><br><span>Tagged with the commit, sent to the built-in registry. Docker is logged in for you the first time.</span></div></li>
        <li><span class="light light-live"></span><div><strong>Starts it on the right node</strong><br><span>Over SSH, with your secrets, waiting for <code>/healthz</code> before anything changes.</span></div></li>
        <li><span class="light light-live"></span><div><strong>Gives it HTTPS on its hostname</strong><br><span>A route on Docktrine's own load balancer, with a Let's Encrypt certificate, to the node's ingress.</span></div></li>
        <li><span class="light light-live"></span><div><strong>Keeps a history you can roll back</strong><br><span><code>docktrine rollback prod</code> puts the previous release back, from the CLI or the UI.</span></div></li>
        <li><span class="light light-deploying"></span><div><strong>Compose stacks work too</strong><br><span>Point <code>compose:</code> at your file and the stack deploys the same way. <a href="#/docs/manifest/compose-apps">Compose apps</a></span></div></li>
      </ul>
    </div>
  </section>

  <section class="block wrap">
    <div class="section-head">
      <span class="eyebrow">What's in the box</span>
      <h2>The boring parts, already done.</h2>
      <p>Everything a small team needs to run its own apps on its own machines, without a platform team to run the platform.</p>
    </div>
    <div class="pillars">
      ${FEATURES.map((g) => `<article class="riveted pillar">
        <header><span class="icon">${icon(g.icon)}</span><div><h3>${esc(g.title)}</h3><p>${esc(g.sub)}</p></div></header>
        ${g.items.map((f) => `<a class="pillar-row" href="#/docs/${f.link}"><span class="row-icon">${icon(f.icon)}</span><span><strong>${esc(f.title)}</strong><small>${esc(f.text)}</small></span><span class="go">${icon("chevron")}</span></a>`).join("")}
      </article>`).join("")}
    </div>
  </section>

  <section class="block wrap">
    <div class="section-head center">
      <span class="eyebrow">Apps you didn't write</span>
      <h2>Launch known apps in a click.</h2>
      <p>Pinned, tested versions with their volumes, setup command and secrets filled in, and generated where they can be. Everything stays editable.</p>
    </div>
    <div class="catalog">
      ${CATALOG.map((a) => `<a class="riveted cat-app" href="#/docs/launching">
        <span class="mono" style="background:${a.c}"><img src="https://cdn.simpleicons.org/${a.logo}/white" alt="" width="28" height="28" loading="lazy"></span>
        <strong>${esc(a.name)}</strong><small>${esc(a.what)}</small>
      </a>`).join("")}
    </div>
    <p class="catalog-foot">Or any container image, a compose file, or a compose stack straight from a Git repository. Docktrine reads it, suggests the routes and lists every variable it needs.</p>
  </section>

  <section class="block wrap ai">
    <div>
      <div class="section-head" style="margin-bottom:0">
        <span class="eyebrow">Built for AI agents</span>
        <h2>Let your agent do the ops.</h2>
        <p>Docktrine is an MCP server. Point any agent that speaks MCP at it and it can deploy, read logs, roll back, back up and launch apps, with exactly the access its key has and nothing more.</p>
      </div>
      ${codeHTML(`{
  "mcpServers": {
    "docktrine": {
      "type": "http",
      "url": "https://docktrine.example.com/mcp",
      "headers": { "Authorization": "Bearer dkt_..." }
    }
  }
}`, "json")}
      <ul class="checks">
        <li>Scoped by the key's role, down to one environment</li>
        <li>Asks you before anything sensitive, and logs every action</li>
        <li>Secrets are write-only, even to the agent</li>
      </ul>
      <p style="margin-top:22px"><a href="#/docs/mcp">Connect an agent →</a></p>
    </div>
    <div class="riveted tools-panel">
      ${[["Look", ["list_apps", "get_environment", "get_logs", "route_traffic", "node_health", "list_alerts"]],
         ["Act", ["deploy", "rollback", "scale", "set_route", "restart_container", "set_secrets"]],
         ["Protect", ["firewall_events", "test_firewall_patch", "add_ban", "list_findings", "create_backup"]],
         ["Connect", ["list_links", "approve_link", "list_private_services", "add_device"]]]
        .map(([g, tools]) => `<div class="tool-group"><span class="eyebrow">${g}</span><div>${tools.map((t) => `<code>${t}</code>`).join("")}</div></div>`).join("")}
      <p class="tools-foot"><span class="light light-live"></span> An agent only sees the tools its key's role allows.</p>
    </div>
  </section>

  <section class="block wrap">
    <div class="section-head">
      <span class="eyebrow">From nothing to live</span>
      <h2>Three steps, about ten minutes.</h2>
    </div>
    <div class="steps">
      <div class="riveted step"><span class="nixie">1</span><h3>Install the server</h3><p>On your gateway. It installs Docker if needed, asks for your URL and shows what it will do before it does it.</p>
        ${codeHTML("curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash", "sh")}
        <a class="after" href="#/docs/gateway">Server guide →</a></div>
      <div class="riveted step"><span class="nixie">2</span><h3>Add a node</h3><p>Nodes → Add node gives you one line to paste on any machine. It installs Docker and joins itself over SSH.</p>
        ${codeHTML("curl -fsSL https://docktrine.example.com/join/… | sudo sh", "sh")}
        <a class="after" href="#/docs/gateway/add-nodes">Adding nodes →</a></div>
      <div class="riveted step"><span class="nixie">3</span><h3>Deploy</h3><p>Get the CLI from your own server (macOS, Linux or Windows), let <code>init</code> write the manifest, and ship.</p>
        ${codeHTML("curl -fsSL https://docktrine.example.com/cli.sh | sh\ndocktrine login https://docktrine.example.com\ndocktrine init\ndocktrine deploy prod", "sh")}
        <a class="after" href="#/docs/cli">CLI reference →</a></div>
    </div>
  </section>

  <section class="block wrap">
    <div class="section-head">
      <span class="eyebrow">How it works</span>
      <h2>No node agents. No exposed Docker ports.</h2>
      <p>Docktrine runs on a gateway and reaches each node over SSH, through its own WireGuard network. Its load balancer sends each hostname to the right node, so adding an app never needs a new tunnel or port. <a href="#/docs/operations/how-deploys-work">How deploys work</a></p>
    </div>
    <div class="arch">
      <img class="theme-img-light" src="docs/assets/architecture.svg" alt="Deploys and visitors both arrive at one gateway. Docktrine deploys to the nodes over SSH, and the firewall and load balancer send visitors to each app's replicas, both through an encrypted WireGuard tunnel the nodes open themselves.">
      <img class="theme-img-dark" src="docs/assets/architecture-dark.svg" alt="">
    </div>
  </section>

  <section class="block wrap">
    <div class="section-head">
      <span class="eyebrow">What's next</span>
      <h2>From deploys to a small platform.</h2>
      <p>Traffic, data, files, sites and background work, each managed the way apps already are, from the UI, the CLI and the API. The <a href="#/docs/load-balancer">load balancer</a>, the <a href="#/docs/waf">firewall</a>, the <a href="#/docs/network">private network</a>, <a href="#/docs/security">security</a> and <a href="#/docs/databases">managed databases</a> are built. Next up: <a href="#/docs/blob-storage">blob storage</a>, <a href="#/docs/static-hosting">static hosting</a> and a <a href="#/docs/compute-queue">compute queue</a>, each leaning on the ones before it.</p>
    </div>
    <div class="arch">
      <img class="theme-img-light" src="docs/assets/roadmap.svg" alt="Roadmap: today, apps and stacks, zero-downtime deploys, backups, MCP, the load balancer, firewall, private network and security. Then managed databases (shipped), blob storage (next), static hosting and a compute queue (planned)" loading="lazy">
      <img class="theme-img-dark" src="docs/assets/roadmap-dark.svg" alt="" loading="lazy">
    </div>
  </section>

  <section class="cta-band">
    <div class="wrap">
      <h2>Ship to your own servers today.</h2>
      <p>Free and open source. One command to install, one to deploy.</p>
      <div class="hero-ctas">
        <a class="btn btn-brass" href="#/docs/gateway">${icon("rocket")} Install Docktrine</a>
        <a class="btn btn-ghost-dark" href="${REPO}">Star on GitHub</a>
      </div>
    </div>
  </section>
  ${footer()}`;

  // The manifest gets real highlighting once the library arrives.
  const mc = $("#manifest-code");
  mc.innerHTML = codeHTML(MANIFEST, "yaml");
  loadLibs().then(({ hljs }) => {
    if (!mc.isConnected) return;
    mc.innerHTML = codeHTML(MANIFEST, "yaml", highlighter(hljs)(MANIFEST, "yaml"));
    $$(".step .code, .ai .code").forEach((el) => {
      $("code", el).innerHTML = highlighter(hljs)(el.dataset.copy, "bash");
    });
  });

  const picks = $$("[data-pick]");
  const pick = (b) => {
    const key = b.dataset.pick;
    picks.forEach((x) => { x.classList.toggle("on", x === b); x.setAttribute("aria-selected", x === b); x.tabIndex = x === b ? 0 : -1; });
    $$(".frame .shot").forEach((s) => s.classList.toggle("on", s.dataset.shot === key));
    $("#shot-frame").setAttribute("aria-labelledby", b.id);
    $("#shot-url").textContent = SHOTS.find((s) => s.key === key).url;
  };
  picks.forEach((b, i) => {
    b.addEventListener("click", () => pick(b));
    b.addEventListener("keydown", (e) => {
      const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
      if (!step) return;
      e.preventDefault();
      const to = picks[(i + step + picks.length) % picks.length];
      pick(to);
      to.focus();
    });
  });

  playTerminal($("#term"));
  $$(".term-tab").forEach((b) => b.addEventListener("click", () => playTerminal($("#term"), +b.dataset.scene)));
}

function footer() {
  return `<footer class="footer"><div class="wrap">
    <a class="brand" href="#/" style="font-size:18px"><img src="favicon.svg" alt="" width="22" height="22"> Docktrine</a>
    <a href="#/docs/gateway">Docs</a><a href="#/api">API</a><a href="${REPO}/releases">Releases</a><a href="${REPO}/issues">Issues</a>
    <span class="sp">Apache-2.0 licensed · <a href="${REPO}">github.com/Zeptile/docktrine</a></span>
  </div></footer>`;
}

// The terminal plays two scenes: a deploy, in the server's own wording, then
// an agent fixing a bad release through Docktrine's MCP server.
const SCENES = [
  { tab: "deploy", dir: "~/code/invoicer", lines: [
    ["cmd", "docktrine deploy prod"],
    ["out", "Building registry.example.com/invoicer:5660022", 500],
    ["dim", " => pushed in 14s", 900],
    ["out", "Deployment #18 of invoicer/prod started", 400],
    ["dim", "Pulling registry.example.com/invoicer:5660022", 600],
    ["dim", "Creating container invoicer-prod-18", 500],
    ["dim", "Waiting for health check to pass", 900],
    ["ok", "Container is healthy", 400],
    ["ok", "Ingress is routing to invoicer-prod-18", 600],
    ["dim", "Removing previous container invoicer-prod-17", 400],
    ["ok", "Deployment succeeded", 400],
    ["url", "https://invoicer.example.com", 200],
  ]},
  { tab: "agent", dir: "~/code/invoicer · agent", lines: [
    ["ask", "Checkout on prod broke after the last deploy. Can you fix it?"],
    ["tool", "docktrine · list_deployments  invoicer/prod", 700],
    ["res", "#18 live since 3m · #17 before it", 500],
    ["tool", "docktrine · get_logs  invoicer/prod", 800],
    ["res", "Error: STRIPE_KEY is not set", 500],
    ["say", "#18 reads a STRIPE_KEY secret that prod doesn't have. Rolling back to #17 while you add it.", 900],
    ["tool", "docktrine · rollback  invoicer/prod", 900],
    ["res ok", "Deployment #19 succeeded, running #17's image", 1200],
    ["say", "Done: invoicer.example.com is healthy again. Add the key with `docktrine secrets set prod STRIPE_KEY=…` and deploy.", 700],
  ]},
];
let termRun = 0;
async function playTerminal(el, start = 0) {
  const run = ++termRun;
  const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const wait = (ms) => new Promise((r) => setTimeout(r, reduce ? 0 : ms));
  const alive = () => run === termRun && el.isConnected;
  const add = (cls, html) => {
    const line = document.createElement("div");
    line.className = cls;
    line.innerHTML = html;
    el.append(line);
    return line;
  };
  const type = async (line, text) => {
    const t = $(".t", line);
    for (const ch of text) {
      if (!alive()) return;
      t.textContent += ch;
      await wait(28 + Math.random() * 40);
    }
    await wait(350);
    $(".caret", line)?.remove();
  };
  for (let i = start; ; i = (i + 1) % SCENES.length) {
    const scene = SCENES[i];
    $$(".term-tab").forEach((b) => b.classList.toggle("on", b.dataset.scene == i));
    $("#term-dir").textContent = scene.dir;
    el.innerHTML = "";
    for (const [kind, text, delay] of scene.lines) {
      if (!alive()) return;
      if (kind === "cmd" || kind === "ask") {
        const line = add(kind, `<span class="p">${kind === "cmd" ? "$" : "&gt;"} </span><span class="t"></span><span class="caret"></span>`);
        await wait(600);
        await type(line, text);
      } else {
        await wait(delay);
        if (kind === "url") add("url-line", `  <span class="url">${esc(text)}</span>`);
        else if (kind === "tool") add("tool-line", `<span class="dot">●</span> ${esc(text)}`);
        else if (kind.startsWith("res")) add(kind.replace("res", "res-line"), `  ⎿ ${esc(text)}`);
        else if (kind === "say") add("say", esc(text).replace(/`([^`]+)`/g, "<code>$1</code>"));
        else add(kind, (kind === "ok" ? "✓ " : "") + esc(text));
      }
    }
    if (!alive()) return;
    add("", `<span class="p">${scene.tab === "agent" ? "&gt;" : "$"} </span><span class="caret"></span>`);
    if (reduce) return;
    await wait(6000);
  }
}

/* ---------------- Docs ---------------- */
function sidebarHTML(activeSlug) {
  return DOCS.map((g) => `<h4>${esc(g.group)}</h4>` + g.items.map((d) =>
    `<a href="#/docs/${d.slug}"${d.slug === activeSlug ? ' class="active" aria-current="page"' : ""}>${esc(d.title)}</a>`
  ).join("") + (g.group === "Reference" ? `<a href="#/api"${activeSlug === "@api" ? ' class="active"' : ""}>API reference</a>` : "")).join("");
}

// A link as written in the Markdown, made to work here: other guides become
// routes, anything else in the repository goes to GitHub.
function resolveLink(href, fromPath, fromSlug) {
  if (/^[a-z]+:/i.test(href)) return { href, external: true };
  if (href.startsWith("#")) return { href: `#/docs/${fromSlug}/${href.slice(1)}` };
  const [file, frag] = href.split("#");
  const path = new URL(file, `https://x/${fromPath}`).pathname.slice(1);
  const doc = byPath.get(path);
  if (doc) return { href: `#/docs/${doc.slug}${frag ? "/" + frag : ""}` };
  if (path === "README.md" || path === "") return { href: "#/" };
  return { href: `${REPO}/blob/main/${path}${frag ? "#" + frag : ""}`, external: true };
}

async function renderMarkdown(doc) {
  const [{ marked, hljs }, md] = await Promise.all([loadLibs(), fetchText(doc.path)]);
  const div = document.createElement("div");
  div.innerHTML = marked.parse(md, { gfm: true });
  const slug = slugger();
  const hl = highlighter(hljs);
  $$("h1, h2, h3, h4", div).forEach((h) => {
    h.id = slug(h.textContent);
    if (h.tagName !== "H1") h.insertAdjacentHTML("afterbegin", `<a class="anchor" href="#/docs/${doc.slug}/${h.id}" aria-hidden="true" tabindex="-1">#</a>`);
  });
  $$("a[href]", div).forEach((a) => {
    if (a.classList.contains("anchor")) return;
    const r = resolveLink(a.getAttribute("href"), doc.path, doc.slug);
    a.setAttribute("href", r.href);
    if (r.external) { a.target = "_blank"; a.rel = "noopener"; }
  });
  // GitHub's light/dark <picture> pairs follow the site's theme toggle instead
  $$("picture", div).forEach((pic) => {
    const dark = $('source[media*="dark"]', pic), img = $("img", pic);
    if (!dark || !img) return;
    const d = img.cloneNode();
    d.setAttribute("src", dark.getAttribute("srcset"));
    d.alt = "";
    img.classList.add("theme-img-light");
    d.classList.add("theme-img-dark");
    pic.replaceWith(img, d);
  });
  $$("img[src]", div).forEach((img) => {
    const src = img.getAttribute("src");
    if (!/^[a-z]+:/i.test(src)) img.src = new URL(src, `https://x/${doc.path}`).pathname.slice(1);
    img.loading = "lazy";
  });
  $$("pre > code", div).forEach((code) => {
    const lang = (code.className.match(/language-(\S+)/) || [])[1] || "";
    code.parentElement.replaceWith(codeBlock(code.textContent, lang, hl));
  });
  $$("table", div).forEach((t) => {
    const w = document.createElement("div");
    w.className = "table-wrap";
    t.replaceWith(w);
    w.append(t);
  });
  return div;
}

let current = {};
let spy;
async function renderDoc(slug, anchor) {
  const doc = bySlug.get(slug);
  if (!doc) return renderNotFound();
  setNav("docs");
  if (current.view === "doc" && current.slug === slug) return scrollToAnchor(anchor);
  current = { view: "doc", slug };

  view.innerHTML = `<div class="doc-layout">
    <aside class="sidebar" id="sidebar">${sidebarHTML(slug)}</aside>
    <article class="article">
      <button class="btn sidebar-toggle" type="button">${icon("menu")} All guides</button>
      <div class="loading"><span class="light light-deploying"></span> Loading ${esc(doc.title)}…</div>
    </article>
    <nav class="toc" aria-label="On this page"></nav>
  </div>${footer()}`;
  wireSidebarToggle();

  let body;
  try {
    body = await renderMarkdown(doc);
  } catch (err) {
    if (current.slug !== slug) return;
    $(".loading").innerHTML = `Couldn't load this guide. <a href="${REPO}/blob/main/${doc.path}">Read it on GitHub</a>.`;
    return;
  }
  if (current.slug !== slug) return;

  const i = PAGES.indexOf(doc);
  const prev = PAGES[i - 1], next = PAGES[i + 1];
  const title = $("h1", body)?.textContent ?? doc.title;
  document.title = `${title} · Docktrine docs`;
  const article = $(".article");
  $(".loading", article).remove();
  article.insertAdjacentHTML("beforeend", `
    <div class="crumbs"><span class="eyebrow">${esc(doc.group)}</span></div>
    <div class="prose"></div>
    <a class="edit-link" href="${REPO}/edit/main/${doc.path}" target="_blank" rel="noopener">${icon("pencil")} Improve this page on GitHub</a>
    <nav class="pager">
      ${prev ? `<a class="riveted prev" href="#/docs/${prev.slug}"><small>Previous</small><strong>${esc(prev.title)}</strong></a>` : ""}
      ${next ? `<a class="riveted next" href="#/docs/${next.slug}"><small>Next</small><strong>${esc(next.title)}</strong></a>` : `<a class="riveted next" href="#/api"><small>Next</small><strong>API reference</strong></a>`}
    </nav>`);
  $(".prose", article).append(...body.childNodes);

  const heads = $$(".prose h2, .prose h3", article);
  const toc = $(".toc");
  if (heads.length > 1) {
    toc.innerHTML = `<h4>On this page</h4>` + heads.map((h) =>
      `<a class="depth-${h.tagName[1]}" href="#/docs/${slug}/${h.id}" data-id="${h.id}">${esc(h.textContent.replace(/^#/, ""))}</a>`).join("");
    watchHeadings(heads, toc);
  } else {
    toc.remove();
    $(".doc-layout").classList.add("no-toc");
  }
  scrollToAnchor(anchor, true);
}

function watchHeadings(heads, toc) {
  spy?.disconnect();
  const visible = new Set();
  spy = new IntersectionObserver((entries) => {
    entries.forEach((e) => (e.isIntersecting ? visible.add(e.target) : visible.delete(e.target)));
    let active = heads.find((h) => visible.has(h));
    if (!active) active = [...heads].reverse().find((h) => h.getBoundingClientRect().top < 120) ?? heads[0];
    $$("a", toc).forEach((a) => a.classList.toggle("active", a.dataset.id === active.id));
  }, { rootMargin: "-70px 0px -65% 0px" });
  heads.forEach((h) => spy.observe(h));
}

function scrollToAnchor(anchor, fresh) {
  if (!anchor) {
    if (fresh) window.scrollTo(0, 0);
    return;
  }
  const el = document.getElementById(decodeURIComponent(anchor));
  if (!el) return;
  el.scrollIntoView({ behavior: fresh ? "auto" : "smooth", block: "start" });
  el.classList.remove("flash");
  void el.offsetWidth;
  el.classList.add("flash");
}

function wireSidebarToggle() {
  $(".sidebar-toggle")?.addEventListener("click", () => $("#sidebar").classList.toggle("open"));
}

/* ---------------- API reference ---------------- */
const TAGS = [
  ["apps", "Apps", "Environments of your apps: status, logs, updates and destroying them."],
  ["deployments", "Deployments", "Start a deploy and follow it. Deploys run in the background; poll a deployment for its outcome."],
  ["secrets", "Secrets", "Write-only: values go in and are never returned. Changes apply on the next deploy."],
  ["backups", "Backups", "Volume backups of an environment, and restoring them."],
  ["launch", "Launch", "The known-app catalog, stack and image inspection, preflight and DNS checks."],
  ["containers", "Containers", "Every container on your nodes, and shells into them."],
  ["nodes", "Nodes", "Compute nodes: health, ingress, pruning and shells."],
  ["servers", "Servers", "Adding nodes with a join command, and the server's own settings."],
  ["registry", "Registry", "The built-in image registry: repositories, tags and cleanup."],
  ["dashboard", "Dashboard", "What needs attention, and usage history."],
  ["import", "Import", "Taking over stacks and containers from Portainer."],
  ["users", "Users", "People, their invites, grants and suspension."],
  ["teams", "Teams", "Groups of people who share grants."],
  ["roles", "Roles", "Built-in and custom sets of permissions."],
  ["keys", "API keys", "Keys for the CLI, CI and AI assistants. Each acts with its owner's access."],
  ["auth", "Auth", "Signing in to the web UI and your own account."],
  ["audit", "Audit log", "Every change, who made it, and proof the log wasn't edited."],
  ["system", "System", "Version and health."],
];
const METHODS = ["get", "post", "put", "patch", "delete"];

let spec;
function apiPath(p) { return p.startsWith("/v2/") ? p : "/api" + p; }
function opId(tag, method, path) {
  return `${tag}-${method}-${path}`.toLowerCase().replace(/[{}]/g, "").replace(/[^a-z0-9]+/g, "-").replace(/-$/, "");
}
function refName(ref) { return ref.split("/").pop(); }
function shortName(ref) { return refName(ref).split(".").pop(); }
function deref(s) { return s?.$ref ? spec.definitions[refName(s.$ref)] ?? {} : s ?? {}; }

function typeLabel(s) {
  if (!s) return "";
  if (s.$ref) return shortName(s.$ref);
  if (s.type === "array") return typeLabel(s.items) + "[]";
  if (s.type === "object" && s.additionalProperties) return `map[string]${typeLabel(s.additionalProperties) || "any"}`;
  return (s.type || "object") + (s.format ? ` (${s.format})` : "") + (s.enum ? ` · ${s.enum.join(" | ")}` : "");
}

function fieldsHTML(schema, depth = 0) {
  const s = deref(schema.type === "array" ? schema.items : schema);
  const props = s.properties;
  if (!props) return "";
  const req = new Set(s.required || []);
  return `<table><thead><tr><th>Field</th><th>Type</th><th>Description</th></tr></thead><tbody>${
    Object.entries(props).map(([name, p]) => {
      const inner = p.$ref || p.items?.$ref ? p : null;
      const nested = inner && depth < 2 && deref(p.items ?? p).properties
        ? `<details class="nested"><summary>Fields of ${esc(typeLabel(p))}</summary>${fieldsHTML(p.items ?? p, depth + 1)}</details>` : "";
      return `<tr><td>${esc(name)}${req.has(name) ? '<span class="req">required</span>' : ""}</td><td><span class="type">${esc(typeLabel(p))}</span></td><td>${esc(p.description || "")}${nested}</td></tr>`;
    }).join("")}</tbody></table>`;
}

function example(schema, depth = 0) {
  const s = deref(schema);
  if (depth > 3) return null;
  if (s.example !== undefined) return s.example;
  if (s.enum) return s.enum[0];
  if (s.type === "array") return [example(s.items || {}, depth + 1)];
  if (s.properties) return Object.fromEntries(Object.entries(s.properties).map(([k, p]) => [k, example(p, depth + 1)]));
  return { integer: 0, number: 0, boolean: false, string: "string" }[s.type] ?? {};
}

function curlFor(method, path, op) {
  const params = op.parameters || [];
  const q = params.filter((p) => p.in === "query" && p.required).map((p) => `${p.name}=…`).join("&");
  const body = params.find((p) => p.in === "body");
  const lines = [`curl${method === "get" ? "" : ` -X ${method.toUpperCase()}`} "https://docktrine.example.com${apiPath(path)}${q ? "?" + q : ""}"`,
    `  -H "X-API-Key: $DOCKTRINE_API_KEY"`];
  if (body) {
    lines.push(`  -H "Content-Type: application/json"`);
    lines.push(`  -d '${JSON.stringify(example(body.schema || {}), null, 2).replace(/\n/g, "\n  ")}'`);
  }
  return lines.join(" \\\n");
}

function opHTML(tag, method, path, op, hl) {
  const id = opId(tag, method, path);
  const params = (op.parameters || []).filter((p) => p.in !== "body");
  const body = (op.parameters || []).find((p) => p.in === "body");
  const resps = Object.entries(op.responses || {});
  const ok = resps.find(([c]) => c.startsWith("2"))?.[1];
  const curl = curlFor(method, path, op);
  const shownPath = esc(apiPath(path)).replace(/\{(\w+)\}/g, "<b>{$1}</b>");
  return `<details class="riveted op" id="${id}" data-search="${esc(`${method} ${apiPath(path)} ${op.summary || ""} ${op.description || ""}`.toLowerCase())}">
    <summary><span class="method m-${method}">${method.toUpperCase()}</span><span class="path">${shownPath}</span><span class="sum">${esc(op.summary || "")}</span><span class="chev">${icon("chevron")}</span></summary>
    <div class="op-body">
      <div>
        ${op.description && op.description !== op.summary ? `<p class="desc">${esc(op.description)}</p>` : op.summary ? `<p class="desc">${esc(op.summary)}</p>` : ""}
        ${params.length ? `<h5>Parameters</h5><table><tbody>${params.map((p) => `<tr><td>${esc(p.name)}${p.required ? '<span class="req">required</span>' : ""}<div class="where">${esc(p.in)}</div></td><td><span class="type">${esc(typeLabel(p))}</span></td><td>${esc(p.description || "")}</td></tr>`).join("")}</tbody></table>` : ""}
        ${body ? `<h5>Request body ${body.schema?.$ref ? `<span class="schema-name">${esc(typeLabel(body.schema))}</span>` : ""}</h5>${fieldsHTML(body.schema || {}) || `<p class="schema-name">${esc(body.description || typeLabel(body.schema))}</p>`}` : ""}
        ${ok?.schema && (ok.schema.$ref || ok.schema.items) ? `<h5>Returns <span class="schema-name">${esc(typeLabel(ok.schema))}</span></h5>${fieldsHTML(ok.schema)}` : ""}
      </div>
      <div>
        <h5>Example</h5>
        ${codeHTML(curl, "", hl ? hl(curl, "bash") : null)}
        <h5>Responses</h5>
        <div class="responses">${resps.map(([c, r]) => `<span class="status ${c.startsWith("2") ? "ok" : "err"}" title="${esc(r.description || "")}">${esc(c)} ${esc(r.description || "")}</span>`).join("")}</div>
      </div>
    </div>
  </details>`;
}

async function loadSpec() {
  spec ??= JSON.parse(await fetchText("docs/swagger.json"));
  return spec;
}

function groupOps() {
  const groups = new Map(TAGS.map(([t]) => [t, []]));
  for (const [path, item] of Object.entries(spec.paths)) {
    for (const m of METHODS) {
      const op = item[m];
      if (!op) continue;
      const tag = op.tags?.[0] || "system";
      if (!groups.has(tag)) groups.set(tag, []);
      groups.get(tag).push([m, path, op]);
    }
  }
  return groups;
}

async function renderApi(anchor) {
  setNav("api");
  document.title = "API reference · Docktrine docs";
  if (current.view === "api") return openOp(anchor);
  current = { view: "api" };
  view.innerHTML = `<div class="doc-layout no-toc">
    <aside class="sidebar" id="sidebar">${sidebarHTML("@api")}</aside>
    <article class="article"><button class="btn sidebar-toggle" type="button">${icon("menu")} All guides</button>
    <div class="loading"><span class="light light-deploying"></span> Loading the API reference…</div></article></div>${footer()}`;
  wireSidebarToggle();

  let hl;
  try {
    const [, l] = await Promise.all([loadSpec(), loadLibs()]);
    hl = highlighter(l.hljs);
  } catch {
    $(".loading").textContent = "Couldn't load the API reference.";
    return;
  }
  if (current.view !== "api") return;
  const groups = groupOps();
  const label = (t) => TAGS.find(([k]) => k === t)?.[1] ?? t;
  const blurb = (t) => TAGS.find(([k]) => k === t)?.[2] ?? "";
  const total = [...groups.values()].reduce((n, g) => n + g.length, 0);

  $("#sidebar").insertAdjacentHTML("beforeend", `<h4>Endpoints</h4><div class="sub">${
    [...groups].filter(([, ops]) => ops.length).map(([t, ops]) => `<a href="#/api/tag-${t}">${esc(label(t))} <small style="margin-left:auto;opacity:.6">${ops.length}</small></a>`).join("")}</div>`);

  const article = $(".article");
  $(".loading", article).remove();
  article.insertAdjacentHTML("beforeend", `
    <div class="crumbs"><span class="eyebrow">Reference</span></div>
    <div class="prose"><h1>API reference</h1>
      <p>Everything the web UI and the CLI do goes through this HTTP API: ${total} endpoints, all JSON. Anything you can click, you can script.</p></div>
    <div class="api-intro">
      <div class="riveted"><h3>Authenticate</h3><p>Send an API key from your Account page (or <code>docktrine keys create</code>) in <code>X-API-Key</code>, or as <code>Authorization: Bearer</code>. A key acts with its owner's <a href="#/docs/access">access</a>.</p>
        ${codeHTML('curl https://docktrine.example.com/api/apps \\\n  -H "X-API-Key: $DOCKTRINE_API_KEY"', "", hl('curl https://docktrine.example.com/api/apps \\\n  -H "X-API-Key: $DOCKTRINE_API_KEY"', "bash"))}</div>
      <div class="riveted"><h3>Long-running work</h3><p>Deploys, rollbacks, updates and backups return at once with an ID and carry on in the background. Poll <code>GET /api/deployments/{id}</code> until it succeeds or fails.</p>
        <p style="margin-top:10px">Prefer an assistant? The same actions are tools on the <a href="#/docs/mcp">MCP server</a>.</p></div>
    </div>
    <div class="api-tools">
      <input class="filter" id="api-filter" type="search" placeholder="Filter endpoints: deploy, secrets, POST /api/apps…" autocomplete="off">
      <button class="btn" type="button" id="api-expand">Expand all</button>
    </div>
    ${[...groups].filter(([, ops]) => ops.length).map(([t, ops]) => `<section class="api-tag" id="tag-${t}" data-tag>
      <h2>${esc(label(t))} <small>${ops.length} endpoint${ops.length > 1 ? "s" : ""}</small></h2>
      <p>${esc(blurb(t))}</p>
      ${ops.map(([m, p, op]) => opHTML(t, m, p, op, hl)).join("")}
    </section>`).join("")}
    <p class="api-empty" id="api-empty" hidden>No endpoint matches that.</p>
    <p class="edit-link">${icon("file")} Generated from <a href="${REPO}/blob/main/docs/swagger.json" target="_blank" rel="noopener">docs/swagger.json</a></p>`);

  $$(".op", article).forEach((d) => d.addEventListener("toggle", () => {
    if (d.open) history.replaceState(null, "", `#/api/${d.id}`);
  }));
  $("#api-filter").addEventListener("input", (e) => {
    const terms = e.target.value.toLowerCase().split(/\s+/).filter(Boolean);
    let any = false;
    $$("[data-tag]").forEach((sec) => {
      let shown = 0;
      $$(".op", sec).forEach((op) => {
        const hit = terms.every((t) => op.dataset.search.includes(t) || sec.id.includes(t));
        op.hidden = !hit;
        shown += hit;
      });
      sec.hidden = !shown;
      any ||= shown > 0;
    });
    $("#api-empty").hidden = any;
  });
  $("#api-expand").addEventListener("click", (e) => {
    const ops = $$(".op:not([hidden])");
    const open = !ops.every((o) => o.open);
    ops.forEach((o) => (o.open = open));
    e.target.textContent = open ? "Collapse all" : "Expand all";
  });
  if (anchor) openOp(anchor, true);
  else window.scrollTo(0, 0);
}

function openOp(anchor, fresh) {
  if (!anchor) return;
  const el = document.getElementById(anchor);
  if (!el) return;
  if (el.tagName === "DETAILS") el.open = true;
  el.scrollIntoView({ behavior: fresh ? "auto" : "smooth", block: "start" });
  el.classList.remove("flash");
  void el.offsetWidth;
  el.classList.add("flash");
}

/* ---------------- Search (Ctrl+K), like the app's Go to palette ---------------- */
let index;
async function buildIndex() {
  const entries = [];
  await Promise.all(PAGES.map(async (doc) => {
    let body;
    try { body = await renderMarkdown(doc); } catch { return; }
    let sec = { title: doc.title, page: doc.title, href: `#/docs/${doc.slug}`, text: "", kind: "page" };
    entries.push(sec);
    for (const el of body.children) {
      if (/^H[23]$/.test(el.tagName)) {
        sec = { title: el.textContent.replace(/^#/, ""), page: doc.title, href: `#/docs/${doc.slug}/${el.id}`, text: "", kind: "section" };
        entries.push(sec);
      } else if (el.tagName !== "H1") {
        sec.text += " " + (el.classList.contains("code") ? el.dataset.copy : el.textContent);
      }
    }
  }));
  try {
    await loadSpec();
    for (const [tag, ops] of groupOps()) for (const [m, p, op] of ops) {
      entries.push({ title: op.summary || apiPath(p), page: "API", href: `#/api/${opId(tag, m, p)}`, text: `${apiPath(p)} ${op.description || ""}`, method: m, kind: "api" });
    }
  } catch { /* the guides are still searchable */ }
  return entries;
}

function search(q) {
  const terms = q.toLowerCase().split(/\s+/).filter(Boolean);
  const out = [];
  for (const e of index) {
    const title = e.title.toLowerCase(), text = e.text.toLowerCase(), page = e.page.toLowerCase();
    let score = 0;
    for (const t of terms) {
      if (title.includes(t)) score += title.startsWith(t) || title.includes(" " + t) ? 14 : 9;
      else if (page.includes(t)) score += 4;
      else if (text.includes(t)) score += 2 + Math.min(3, text.split(t).length - 2);
      else { score = 0; break; }
    }
    if (score) out.push({ e, score: score + (e.kind === "page" ? 3 : 0) });
  }
  return out.sort((a, b) => b.score - a.score).slice(0, 40).map((r) => r.e);
}

function snippet(text, terms) {
  const lower = text.toLowerCase();
  const found = terms.map((t) => lower.indexOf(t)).filter((i) => i >= 0);
  const at = found.length ? Math.max(0, Math.min(...found) - 40) : 0;
  let s = text.slice(at, at + 160).replace(/\s+/g, " ").trim();
  s = esc((at ? "…" : "") + s);
  for (const t of terms) s = s.replace(new RegExp(`(${t.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")})`, "gi"), "<mark>$1</mark>");
  return s;
}

const palette = $("#palette"), pq = $("#palette-q"), pr = $("#palette-results");
let sel = 0;
function openPalette() {
  palette.hidden = false;
  pq.value = "";
  pq.focus();
  showResults();
  if (!index) {
    index = [];
    buildIndex().then((e) => { index = e; if (!palette.hidden) showResults(); });
  }
}
function closePalette() { palette.hidden = true; }
function showResults() {
  const q = pq.value.trim();
  sel = 0;
  if (!q) {
    pr.innerHTML = `<li class="group">Guides</li>` + PAGES.map((d) =>
      `<li><a href="#/docs/${d.slug}"><div class="r-title">${icon("book")} ${esc(d.title)}<span class="r-where">${esc(d.group)}</span></div><div class="r-snip">${esc(d.blurb)}</div></a></li>`).join("") +
      `<li><a href="#/api"><div class="r-title">${icon("hash")} API reference<span class="r-where">Reference</span></div><div class="r-snip">Every endpoint, with examples</div></a></li>`;
  } else {
    const terms = q.toLowerCase().split(/\s+/).filter(Boolean);
    const hits = search(q);
    pr.innerHTML = hits.length ? hits.map((e) => `<li><a href="${e.href}"><div class="r-title">${
      e.kind === "api" ? `<span class="method m-${e.method}">${e.method.toUpperCase()}</span>` : icon(e.kind === "page" ? "book" : "hash")
    } <span>${snippet(e.title, terms)}</span><span class="r-where">${esc(e.page)}</span></div>${e.text.trim() ? `<div class="r-snip">${snippet(e.text, terms)}</div>` : ""}</a></li>`).join("")
      : `<li class="empty">${index.length ? `Nothing found for “${esc(q)}”.` : "Reading the docs…"}</li>`;
  }
  mark();
}
function mark() {
  const items = $$("li:has(a)", pr);
  items.forEach((li, i) => li.classList.toggle("sel", i === sel));
  items[sel]?.scrollIntoView({ block: "nearest" });
}
pq.addEventListener("input", showResults);
pq.addEventListener("keydown", (e) => {
  const n = $$("li:has(a)", pr).length;
  if (e.key === "ArrowDown") { sel = (sel + 1) % n; mark(); e.preventDefault(); }
  else if (e.key === "ArrowUp") { sel = (sel - 1 + n) % n; mark(); e.preventDefault(); }
  else if (e.key === "Enter") { const a = $$("li:has(a) a", pr)[sel]; if (a) { location.hash = a.getAttribute("href"); closePalette(); } }
});
pr.addEventListener("click", (e) => { if (e.target.closest("a")) closePalette(); });
pr.addEventListener("mousemove", (e) => {
  const li = e.target.closest("li:has(a)");
  if (li) { sel = $$("li:has(a)", pr).indexOf(li); $$("li", pr).forEach((x) => x.classList.toggle("sel", x === li)); }
});
palette.addEventListener("click", (e) => { if (e.target === palette) closePalette(); });
$$("[data-open-search]").forEach((b) => b.addEventListener("click", openPalette));
document.addEventListener("keydown", (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") { e.preventDefault(); palette.hidden ? openPalette() : closePalette(); }
  else if (e.key === "/" && palette.hidden && !/INPUT|TEXTAREA/.test(document.activeElement?.tagName)) { e.preventDefault(); openPalette(); }
  else if (e.key === "Escape" && !palette.hidden) closePalette();
});
if (/Mac|iPhone|iPad/.test(navigator.platform)) $$(".search-btn kbd").forEach((k) => (k.textContent = "⌘K"));

/* ---------------- Router ---------------- */
function renderNotFound() {
  current = {};
  setNav("");
  view.innerHTML = `<div class="wrap" style="padding:100px 24px;text-align:center"><span class="nixie" style="font-size:48px">404</span>
    <h1 style="font:700 2rem var(--slab)">Nothing on this plate.</h1><p><a href="#/">Back to the start</a> or press <kbd>Ctrl K</kbd> to search.</p></div>`;
}

function route() {
  const h = location.hash;
  // Plain GitHub-style anchors (#compose-apps) stay on the current guide.
  if (h && !h.startsWith("#/")) {
    if (current.view === "doc") return scrollToAnchor(h.slice(1));
    return renderHome();
  }
  const [section, a, b] = h.slice(2).split("/");
  if (section !== "docs") spy?.disconnect();
  if (!section) { current = { view: "home" }; renderHome(); window.scrollTo(0, 0); }
  else if (section === "docs") renderDoc(a || PAGES[0].slug, b);
  else if (section === "api") renderApi(a);
  else renderNotFound();
}
window.addEventListener("hashchange", route);
route();
