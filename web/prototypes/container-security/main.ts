import "@fontsource/zilla-slab/500.css";
import "@fontsource/zilla-slab/600.css";
import "@fontsource/zilla-slab/700.css";
import "@fontsource/ibm-plex-sans/400.css";
import "@fontsource/ibm-plex-sans/500.css";
import "@fontsource/ibm-plex-sans/600.css";
import "@fontsource/ibm-plex-mono/400.css";
import "@fontsource/ibm-plex-mono/500.css";
import "../../src/app.css";
import { mount } from "svelte";
import { me } from "$lib/session";
import type { Me } from "$lib/api";
import App from "./App.svelte";

// Nothing here talks to a server
window.fetch = async () => new Response("[]", { headers: { "Content-Type": "application/json" } });

me.set({
  user: { id: 1, username: "sam", display_name: "Sam Porter", created_at: "2026-01-01T00:00:00Z", invited: false, second_factor: true },
  role: "admin",
  access: { all: true, grants: [] },
  permissions: [],
  via: "session",
} as Me);

export default mount(App, { target: document.getElementById("app")! });
