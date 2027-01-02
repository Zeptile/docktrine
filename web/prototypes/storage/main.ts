import "@fontsource/zilla-slab/500.css";
import "@fontsource/zilla-slab/600.css";
import "@fontsource/zilla-slab/700.css";
import "@fontsource/ibm-plex-sans/400.css";
import "@fontsource/ibm-plex-sans/500.css";
import "@fontsource/ibm-plex-sans/600.css";
import "@fontsource/ibm-plex-mono/400.css";
import "@fontsource/ibm-plex-mono/500.css";
import "../../src/app.css";
import { HardDrive } from "lucide-svelte";
import { NAV } from "$lib/nav";
import { me } from "$lib/session";
import type { Me } from "$lib/api";
import { mount } from "svelte";
import App from "./App.svelte";

// The entry that step 14 adds to $lib/nav
NAV.splice(NAV.findIndex((n) => n.id === "registry"), 0, {
  id: "storage", group: "data", label: "Storage", href: "#/storage", icon: HardDrive,
  blurb: "Backups, copies of databases, and buckets for files",
  pages: [
    { href: "#/storage/destinations", label: "Storage destinations" }, { href: "#/storage/backups", label: "Backups of apps" },
    { href: "#/storage/docktrine", label: "Docktrine's own copy" }, { href: "#/storage/sqlite", label: "SQLite apps" },
    { href: "#/storage/cluster", label: "Storage cluster" }, { href: "#/storage/buckets", label: "Buckets" },
  ],
});
const permissions = ["apps.view", "apps.deploy", "backups.manage", "databases.view", "databases.manage", "containers.view", "servers.view", "servers.manage", "dashboard.view", "routes.view", "routes.manage", "network.view", "network.manage", "registry.pull", "alerts.manage", "users.manage", "audit.view"];
me.set({ user: { id: 1, username: "sam", display_name: "Sam Porter", kind: "person" }, role: "admin", access: { all: false, grants: [{ scope: { kind: "global" }, role: "admin", permissions }] }, permissions, via: "session" } as unknown as Me);
if (!location.hash) history.replaceState(null, "", "#/storage");

mount(App, { target: document.getElementById("app")! });
