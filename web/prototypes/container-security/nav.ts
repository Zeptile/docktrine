// The product's navigation with Security in it, under Infrastructure after
// Network
import { LockKeyhole } from "lucide-svelte";
import { navFor as real, type Holds, type NavItem } from "../../src/lib/nav";

export * from "../../src/lib/nav";

const security: NavItem = {
  id: "security",
  group: "infrastructure",
  label: "Security",
  href: "#/security",
  blurb: "What a container could reach, on every node",
  icon: LockKeyhole,
  pages: [
    { href: "#/security/nodes", label: "Security checks of nodes" },
    { href: "#/security/apps", label: "Security profiles of apps" },
  ],
};

export function navFor(h: Holds): NavItem[] {
  const items = real(h);
  const at = items.findIndex((i) => i.id === "network") + 1;
  return [...items.slice(0, at), security, ...items.slice(at)];
}
