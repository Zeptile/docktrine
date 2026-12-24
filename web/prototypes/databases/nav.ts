// The product's navigation with Databases in it, under Data before Registry
import { Database } from "lucide-svelte";
import { NAV, navFor as real, type Holds, type NavItem } from "../../src/lib/nav";

export * from "../../src/lib/nav";

const databases: NavItem = {
  id: "databases",
  group: "data",
  label: "Databases",
  href: "#/databases",
  blurb: "PostgreSQL on your nodes, with snapshots and replicas",
  icon: Database,
  pages: [{ href: "#/databases/new", label: "Create a database" }],
};

export function navFor(h: Holds): NavItem[] {
  const items = real(h);
  const at = items.findIndex((i) => i.id === "registry");
  return NAV.length ? [...items.slice(0, at), databases, ...items.slice(at)] : items;
}
