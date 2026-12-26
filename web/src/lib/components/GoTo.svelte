<script lang="ts">
  import { api, type AppSummary, type ManagedDatabase, type Preset } from "$lib/api";
  import { can, canEverywhere } from "$lib/session";
  import StatusBadge from "./ui/StatusBadge.svelte";
  import { Search, CircleUser, BookOpen, Rocket, FileText, CornerDownLeft, Laptop, Database } from "lucide-svelte";
  import AppIcon from "./ui/AppIcon.svelte";
  import { GUIDES } from "$lib/docs";
  import { navFor, GROUPS, type Holds, type NavItem } from "$lib/nav";

  let { open = $bindable(false) }: { open?: boolean } = $props();

  let dialog: HTMLDialogElement;
  let query = $state("");
  let selected = $state(0);
  let envs = $state<AppSummary[]>([]);
  let catalog = $state<Preset[]>([]);
  let databases = $state<ManagedDatabase[]>([]);

  interface Item {
    href: string;
    label: string;
    hint: string;
    // The section it's listed under, like the sidebar's groups
    group: string;
    icon?: NavItem["icon"];
    env?: AppSummary;
  }

  const groupLabel = (id: string) => GROUPS.find((g) => g.id === id)?.label ?? "";

  // The main pages and the ones under them, from $lib/nav
  let pages = $derived.by<Item[]>(() => {
    const h: Holds = { can: (p) => $can(p), everywhere: (p) => $canEverywhere(p) };
    return [
      ...navFor(h).flatMap((i) => [
        { href: i.href, label: i.label, hint: "Page", group: groupLabel(i.group), icon: i.icon },
        ...(i.pages ?? [])
          .filter((p) => !p.visible || p.visible(h))
          .map((p) => ({ href: p.href, label: p.label, hint: i.label, group: groupLabel(i.group), icon: i.icon })),
      ]),
      { href: "#/account", label: "Account and API keys", hint: "Page", group: "You", icon: CircleUser },
      { href: "#/devices", label: "My devices", hint: "WireGuard", group: "You", icon: Laptop },
      { href: "#/docs", label: "Docs", hint: "Guides", group: "You", icon: BookOpen },
      { href: "#/docs/api", label: "API reference", hint: "Docs", group: "You", icon: BookOpen },
    ];
  });

  let items = $derived.by<Item[]>(() => {
    const q = query.trim().toLowerCase();
    const envItems = envs.flatMap((s) => {
      const name = `${s.environment.app}/${s.environment.name}`;
      const base = `#/apps/${encodeURIComponent(s.environment.app)}/${encodeURIComponent(s.environment.name)}`;
      const env = { href: base, label: name, hint: s.environment.server, group: "Apps", env: s };
      // Logs and secrets only when asked for, to keep the list short
      const extra = [
        { ...env, href: base + "/logs", label: name + " logs" },
        { ...env, href: base + "/secrets", label: name + " secrets" },
        { ...env, href: base + "/security", label: name + " security" },
        ...($can("apps.deploy")
          ? [
              { ...env, href: base + "/configure", label: "Configure " + name },
              { ...env, href: base + "/shell", label: name + " shell" },
            ]
          : []),
      ];
      return q ? [env, ...extra] : [env];
    });
    const databaseItems = databases.map((d) => ({ href: `#/databases/${encodeURIComponent(d.name)}`, label: d.name, hint: "Database", group: "Databases", icon: Database }));
    // Known apps only when asked for, like "launch" or "sentry"
    const known = q ? catalog.map((p) => ({ href: `#/launch/${p.id}`, label: `Launch ${p.name}`, hint: "Known app", group: "Launch", icon: Rocket })) : [];
    // Each guide, when asked for, like "manifest" or "backups"
    const guides = q ? GUIDES.map((g) => ({ href: `#/docs/${g.slug}`, label: g.title, hint: "Guide", group: "Guides", icon: FileText, words: g.blurb })) : [];
    const all: (Item & { words?: string })[] = [...envItems, ...databaseItems, ...pages, ...known, ...guides];
    if (!q) return all;
    const words = q.split(/\s+/);
    return all.filter((i) => words.every((w) => `${i.label} ${i.words ?? ""}`.toLowerCase().includes(w)));
  });

  $effect(() => {
    if (open && !dialog.open) {
      query = "";
      selected = 0;
      dialog.showModal();
      api.apps.list().then((list) => (envs = list), () => {});
      if ($can("databases.view")) api.databases.list().then((list) => (databases = list), () => {});
      if ($can("apps.deploy") && !catalog.length) api.launch.catalog().then((list) => (catalog = list), () => {});
    }
    if (!open && dialog.open) dialog.close();
  });

  $effect(() => {
    query;
    selected = 0;
  });

  // The list in runs of one section each, keeping each item's place in it
  let sections = $derived.by(() => {
    const out: { group: string; rows: { item: Item; i: number }[] }[] = [];
    items.forEach((item, i) => {
      if (out[out.length - 1]?.group !== item.group) out.push({ group: item.group, rows: [] });
      out[out.length - 1].rows.push({ item, i });
    });
    return out;
  });

  // Keep the chosen one in view as the arrows move it
  let list = $state<HTMLElement>();
  $effect(() => {
    list?.querySelector(`[data-i="${selected}"]`)?.scrollIntoView({ block: "nearest" });
  });

  // Any navigation, by link or the back button, closes it
  $effect(() => {
    const close = () => (open = false);
    window.addEventListener("hashchange", close);
    return () => window.removeEventListener("hashchange", close);
  });

  function go(item: Item | undefined) {
    if (!item) return;
    location.hash = item.href;
    open = false;
  }

  function onKey(e: KeyboardEvent) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      selected = Math.min(items.length - 1, selected + 1);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      selected = Math.max(0, selected - 1);
    } else if (e.key === "Enter") {
      e.preventDefault();
      go(items[selected]);
    }
  }
</script>

<dialog
  bind:this={dialog}
  onclose={() => (open = false)}
  onclick={(e) => e.target === dialog && (open = false)}
  class="goto mt-[12vh] w-[min(36rem,calc(100vw-2rem))] rounded-lg overflow-hidden bg-iron text-iron-foreground p-0 shadow-2xl backdrop:bg-[rgb(var(--terminal)/0.45)]"
  aria-label="Go to"
>
  <div class="brass-trim" aria-hidden="true"></div>
  <div class="p-3 pb-2">
    <div class="well flex items-center gap-3 px-3.5 rounded-lg">
      <Search class="w-4 h-4 text-iron-muted shrink-0" />
      <!-- svelte-ignore a11y_autofocus -->
      <input
        bind:value={query}
        onkeydown={onKey}
        autofocus
        placeholder="An app, environment or page"
        aria-label="Search"
        class="flex-1 h-11 bg-transparent outline-none focus-visible:ring-0 focus-visible:ring-offset-0 text-[15px] placeholder:text-iron-muted"
      />
    </div>
  </div>
  <ul bind:this={list} class="max-h-[50vh] overflow-y-auto px-3 pb-2" role="listbox">
    {#each sections as sec (sec.group + sec.rows[0].i)}
      <li role="presentation" class="cap mt-2 mb-1" aria-hidden="true">{sec.group}</li>
      {#each sec.rows as { item, i } (item.href)}
        {@const Icon = item.icon}
        <li role="option" aria-selected={i === selected} data-i={i}>
          <button
            class="row w-full flex items-center gap-3 px-3 h-10 rounded-md text-left {i === selected ? 'on' : ''}"
            onmouseenter={() => (selected = i)}
            onclick={() => go(item)}
          >
            {#if item.env}
              <span class="w-4 grid place-items-center shrink-0"><StatusBadge status={item.env.latest_deployment?.status ?? "none"} label={false} /></span>
              <AppIcon app="{item.env.environment.app}/{item.env.environment.name}" class="ic size-4" />
              <span class="text-[15px] font-medium truncate">{item.label}</span>
            {:else}
              {#if Icon}<Icon class="ic w-4 h-4 shrink-0" />{:else}<span class="w-4"></span>{/if}
              <span class="text-sm truncate">{item.label}</span>
            {/if}
            <span class="ml-auto text-xs text-iron-muted shrink-0">{item.hint}</span>
          </button>
        </li>
      {/each}
    {:else}
      <li class="px-3 py-6 text-sm text-iron-muted text-center">Nothing matches “{query}”.</li>
    {/each}
  </ul>
  <div class="flex items-center gap-4 px-4 h-9 border-t border-white/[0.07] text-[11px] text-iron-muted">
    <span class="flex items-center gap-1.5"><kbd>↑</kbd><kbd>↓</kbd> move</span>
    <span class="flex items-center gap-1.5"><kbd><CornerDownLeft class="w-3 h-3" /></kbd> open</span>
    <span class="flex items-center gap-1.5"><kbd>esc</kbd> close</span>
  </div>
</dialog>

<style>
  /* Sunk in, like the sidebar's Go to */
  .well {
    background: rgb(0 0 0 / 0.28);
    box-shadow:
      inset 0 1px 3px rgb(0 0 0 / 0.5),
      0 1px 0 rgb(255 255 255 / 0.06);
  }
  /* Engraved captions, ruled out to the edges */
  .cap {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 0 4px;
    font-size: 9.5px;
    font-weight: 600;
    line-height: 1;
    letter-spacing: 0.16em;
    text-transform: uppercase;
    color: rgb(var(--iron-muted) / 0.8);
  }
  .cap::before {
    content: "";
    width: 8px;
    height: 1px;
    background: rgb(255 255 255 / 0.12);
  }
  .cap::after {
    content: "";
    flex: 1;
    height: 1px;
    background: rgb(255 255 255 / 0.12);
    box-shadow: 0 1px 0 rgb(0 0 0 / 0.5);
  }
  .row {
    color: rgb(var(--iron-foreground) / 0.85);
  }
  .row :global(.ic) {
    color: rgb(var(--iron-muted));
  }
  /* The chosen one pressed in, its icon in brass */
  .row.on {
    color: rgb(var(--iron-foreground));
    background: rgb(0 0 0 / 0.16);
    box-shadow:
      inset 0 1px 3px rgb(0 0 0 / 0.45),
      inset 0 -1px 0 rgb(255 255 255 / 0.05),
      0 1px 0 rgb(255 255 255 / 0.06);
  }
  .row.on :global(.ic) {
    color: #d9ad5c;
  }
  kbd {
    display: inline-grid;
    place-items: center;
    min-width: 18px;
    height: 18px;
    padding: 0 4px;
    border-radius: 3px;
    border: 1px solid rgb(255 255 255 / 0.15);
    background: rgb(255 255 255 / 0.05);
    font-family: inherit;
    font-size: 10.5px;
  }
</style>
