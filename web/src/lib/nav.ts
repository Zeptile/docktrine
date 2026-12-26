// Every page in the main navigation, in one place. The sidebar,
// the phone menu and Go to (⌘K) are all drawn from this list, so a new
// resource is one entry here: its group, icon, who may see it, and the pages
// under it that Go to should find.
//
// Where the roadmap's milestones land (docs/roadmap.md):
//   Load balancer      Traffic: Routes (phase 1); Infrastructure: Network
//                      (phase 2, the WireGuard network between nodes)
//   Firewall           Traffic: Firewall
//   Managed databases  Data: Databases
//   Blob storage       Data: Storage
//   Static hosting     Traffic: Sites
//   Compute queue      Compute: Jobs
// Add an entry when its page exists, not before.
import type { Component } from "svelte";
import type { Permission } from "./api";
import { LayoutDashboard, Boxes, Container, Server, Package, Waypoints, Users, Network, ShieldHalf, BellRing, Database, LockKeyhole } from "lucide-svelte";

// What the signed-in person holds: anywhere, or on every scope
export interface Holds {
  can: (p: Permission) => boolean;
  everywhere: (p: Permission) => boolean;
}

export interface NavPage {
  href: string;
  label: string;
  visible?: (h: Holds) => boolean;
}

export interface NavItem extends NavPage {
  // Matches App.svelte's active page
  id: string;
  group: GroupId;
  // One short line, for the menus
  blurb: string;
  // lucide-svelte's icons are Svelte 4 style components
  icon: Component<{ class?: string }> | typeof LayoutDashboard;
  // Pages under this one, listed only in Go to
  pages?: NavPage[];
}

export type GroupId = "overview" | "compute" | "traffic" | "data" | "infrastructure" | "admin";

// In the order they appear, in the sidebar and the phone menu
export const GROUPS: { id: GroupId; label: string }[] = [
  { id: "overview", label: "Overview" },
  { id: "compute", label: "Compute" },
  { id: "infrastructure", label: "Infrastructure" },
  { id: "traffic", label: "Traffic" },
  { id: "data", label: "Data" },
  { id: "admin", label: "Administration" },
];

export const NAV: NavItem[] = [
  {
    id: "dashboard",
    group: "overview",
    label: "Dashboard",
    href: "#/dashboard",
    blurb: "What needs attention, usage and trends",
    icon: LayoutDashboard,
    visible: (h) => h.everywhere("dashboard.view"),
  },
  {
    id: "apps",
    group: "compute",
    label: "Apps",
    href: "#/apps",
    blurb: "Environments, deploys, logs and backups",
    icon: Boxes,
    pages: [
      { href: "#/launch", label: "Launch an app", visible: (h) => h.can("apps.deploy") },
      { href: "#/import", label: "Import from Portainer", visible: (h) => h.everywhere("import.run") },
    ],
  },
  {
    id: "containers",
    group: "compute",
    label: "Containers",
    href: "#/containers",
    blurb: "Everything running on your nodes",
    icon: Container,
  },
  {
    id: "nodes",
    group: "infrastructure",
    label: "Nodes",
    href: "#/nodes",
    blurb: "The machines your apps run on",
    icon: Server,
  },
  {
    id: "network",
    group: "infrastructure",
    label: "Network",
    href: "#/network",
    blurb: "The private WireGuard network between nodes",
    icon: Network,
    visible: (h) => h.everywhere("network.view"),
    pages: [
      { href: "#/network/links", label: "Links between apps", visible: (h) => h.everywhere("network.view") },
      { href: "#/network/devices", label: "Everyone's devices", visible: (h) => h.everywhere("network.manage") },
    ],
  },
  {
    id: "security",
    group: "infrastructure",
    label: "Security",
    href: "#/security",
    blurb: "What a container could reach, on every node",
    icon: LockKeyhole,
    // Without a node to manage, the apps they can see
    visible: (h) => h.can("servers.manage") || h.can("apps.view"),
    pages: [
      { href: "#/security/nodes", label: "Security checks of nodes", visible: (h) => h.can("servers.manage") },
      { href: "#/security/apps", label: "Security profiles of apps", visible: (h) => h.can("servers.manage") },
    ],
  },
  {
    id: "routes",
    group: "traffic",
    label: "Routes",
    href: "#/routes",
    blurb: "Hostnames, certificates and the load balancer",
    icon: Waypoints,
    // Without routes.view, the routes of the apps they can see
    visible: (h) => h.everywhere("routes.view") || h.can("apps.view"),
    pages: [
      { href: "#/routes/certificates", label: "Certificates", visible: (h) => h.everywhere("routes.view") },
      { href: "#/routes/history", label: "Load balancer history", visible: (h) => h.everywhere("routes.view") },
      { href: "#/routes/settings", label: "Load balancer settings", visible: (h) => h.everywhere("routes.view") },
      { href: "#/routes/migrate", label: "Migrate from NPM", visible: (h) => h.everywhere("routes.manage") },
    ],
  },
  {
    id: "firewall",
    group: "traffic",
    label: "Firewall",
    href: "#/firewall",
    blurb: "Attacks the load balancer saw and stopped",
    icon: ShieldHalf,
    // Without routes.view, the events of the apps they can see
    visible: (h) => h.everywhere("routes.view") || h.can("apps.view"),
  },
  {
    id: "databases",
    group: "data",
    label: "Databases",
    href: "#/databases",
    blurb: "PostgreSQL on your nodes, linked to your apps",
    icon: Database,
    visible: (h) => h.can("databases.view"),
    pages: [{ href: "#/databases/new", label: "Create a database", visible: (h) => h.can("databases.manage") }],
  },
  {
    id: "registry",
    group: "data",
    label: "Registry",
    href: "#/registry",
    blurb: "Your images, tags and storage",
    icon: Package,
    visible: (h) => h.can("registry.pull"),
  },
  {
    id: "access",
    group: "admin",
    label: "Access",
    href: "#/access",
    blurb: "People, teams, roles and the audit log",
    icon: Users,
    visible: (h) => h.everywhere("users.manage") || h.everywhere("audit.view"),
    pages: [{ href: "#/access/audit", label: "Audit log", visible: (h) => h.everywhere("audit.view") }],
  },
  {
    id: "alerts",
    group: "admin",
    label: "Alert channels",
    href: "#/alerts",
    blurb: "Where alerts are sent: webhooks, Discord, Slack, ntfy, email, and the heartbeat",
    icon: BellRing,
    visible: (h) => h.everywhere("alerts.manage"),
  },
];

// The items this person may see, in group order
export function navFor(h: Holds): NavItem[] {
  const order = new Map(GROUPS.map((g, i) => [g.id, i]));
  return NAV.filter((i) => !i.visible || i.visible(h)).sort((a, b) => order.get(a.group)! - order.get(b.group)!);
}

// Items under their groups' labels, leaving out empty groups
export function grouped(items: NavItem[]): { id: GroupId; label: string; items: NavItem[] }[] {
  return GROUPS.map((g) => ({ ...g, items: items.filter((i) => i.group === g.id) })).filter((g) => g.items.length);
}
