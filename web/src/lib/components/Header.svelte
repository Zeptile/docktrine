<script lang="ts">
  // The top bar. On wide screens: the logo, as many pages as fit, the rest
  // under More, and the actions. On phones: the logo, Go to and a menu with
  // everything. Pages come from $lib/nav.
  import { onMount, tick } from "svelte";
  import { me, can, canEverywhere, signOut, displayName } from "$lib/session";
  import { theme, type Theme } from "$lib/theme";
  import { navFor, grouped, type NavItem } from "$lib/nav";
  import Logo from "./ui/Logo.svelte";
  import { Sun, Moon, Monitor, LogOut, Search, BookOpen, Menu, X, ChevronDown } from "lucide-svelte";

  let { active, ongoto }: { active: string; ongoto: () => void } = $props();

  let items = $derived(navFor({ can: (p) => $can(p), everywhere: (p) => $canEverywhere(p) }));

  const themes: { id: Theme; label: string }[] = [
    { id: "system", label: "Match system theme" },
    { id: "light", label: "Light theme" },
    { id: "dark", label: "Dark theme" },
  ];
  let themeLabel = $derived(themes.find((t) => t.id === $theme)?.label ?? "");

  function cycleTheme() {
    const i = themes.findIndex((t) => t.id === $theme);
    theme.set(themes[(i + 1) % themes.length].id);
  }

  function initials(name: string) {
    const words = name.trim().split(/[\s._-]+/).filter(Boolean);
    return ((words[0]?.[0] ?? "?") + (words[1]?.[0] ?? "")).toUpperCase();
  }

  // Which pages fit in the bar: every link is measured once, bold (the
  // active one is), in a hidden copy of the bar
  let avail = $state(0);
  let measure = $state<HTMLElement>();
  let widths = $state<Map<string, number>>(new Map());
  let moreWidth = $state(0);
  const GAP = 4;

  async function remeasure() {
    await tick();
    if (!measure) return;
    const m = new Map<string, number>();
    measure.querySelectorAll<HTMLElement>("[data-id]").forEach((e) => m.set(e.dataset.id!, e.getBoundingClientRect().width));
    widths = m;
    moreWidth = measure.querySelector<HTMLElement>("[data-more]")?.getBoundingClientRect().width ?? 0;
  }

  $effect(() => {
    void items;
    remeasure();
  });

  onMount(() => {
    // The slab face changes the widths once it loads
    document.fonts?.ready.then(remeasure);
  });

  let shown = $derived.by<NavItem[]>(() => {
    if (!avail || widths.size < items.length) return items;
    const w = (i: NavItem) => (widths.get(i.id) ?? 0) + GAP;
    if (items.reduce((s, i) => s + w(i), 0) <= avail) return items;
    const room = avail - moreWidth - GAP;
    const fit: NavItem[] = [];
    let used = 0;
    for (const i of items) {
      if (used + w(i) > room) break;
      fit.push(i);
      used += w(i);
    }
    // The page you're on always shows, in place of the last ones that fit
    const here = items.find((i) => i.id === active);
    if (here && !fit.includes(here)) {
      while (fit.length && used + w(here) > room) used -= w(fit.pop()!);
      fit.push(here);
    }
    return fit;
  });
  let overflow = $derived(items.filter((i) => !shown.includes(i)));
  let current = $derived(items.find((i) => i.id === active));

  // More, on wide screens
  let moreOpen = $state(false);
  let moreBox = $state<HTMLElement>();

  // The menu, on phones
  let menuOpen = $state(false);
  let menu = $state<HTMLDialogElement>();
  $effect(() => {
    if (!menu) return;
    if (menuOpen && !menu.open) menu.showModal();
    if (!menuOpen && menu.open) menu.close();
  });

  onMount(() => {
    const close = () => {
      moreOpen = false;
      menuOpen = false;
    };
    const outside = (e: PointerEvent) => {
      if (moreOpen && moreBox && !moreBox.contains(e.target as Node)) moreOpen = false;
    };
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape" && moreOpen) {
        moreOpen = false;
        moreBox?.querySelector("button")?.focus();
      }
    };
    // Leaving the phone layout with the menu open
    const wide = window.matchMedia("(min-width: 768px)");
    const onWide = () => wide.matches && (menuOpen = false);
    window.addEventListener("hashchange", close);
    window.addEventListener("pointerdown", outside);
    window.addEventListener("keydown", key);
    wide.addEventListener("change", onWide);
    return () => {
      window.removeEventListener("hashchange", close);
      window.removeEventListener("pointerdown", outside);
      window.removeEventListener("keydown", key);
      wide.removeEventListener("change", onWide);
    };
  });
</script>

<header class="bg-iron text-iron-foreground">
  <div class="max-w-7xl mx-auto px-4 sm:px-6 h-16 flex items-center gap-x-3 lg:gap-x-6">
    <a href="#/apps" class="flex items-center gap-2.5 shrink-0" aria-label="Docktrine home">
      <Logo class="w-8 h-8 sm:w-9 sm:h-9" />
      <span class="font-slab text-xl sm:text-2xl font-bold tracking-[0.01em]">Docktrine</span>
    </a>

    <!-- Wide screens: the pages that fit, then More -->
    <nav class="hidden md:flex flex-1 min-w-0 items-center gap-1" aria-label="Main" bind:clientWidth={avail}>
      {#each shown as item (item.id)}
        {@render link(item)}
      {/each}
      {#if overflow.length}
        <div class="relative shrink-0" bind:this={moreBox}>
          <button
            class="h-9 px-3 flex items-center gap-1.5 rounded-md text-sm whitespace-nowrap
              {moreOpen ? 'text-iron-foreground bg-white/10' : 'text-iron-muted hover:text-iron-foreground hover:bg-white/10'}"
            aria-expanded={moreOpen}
            aria-haspopup="true"
            aria-controls="nav-more"
            onclick={() => (moreOpen = !moreOpen)}
          >
            More
            <ChevronDown class="w-3.5 h-3.5 transition-transform {moreOpen ? 'rotate-180' : ''}" />
          </button>
          {#if moreOpen}
            <div
              id="nav-more"
              class="absolute left-0 top-full mt-2 z-40 w-72 rounded-lg border bg-card text-foreground shadow-xl py-2"
            >
              {@render groupedList(overflow)}
            </div>
          {/if}
        </div>
      {/if}
    </nav>

    <!-- The hidden copy the bar is measured from -->
    <div class="invisible absolute -left-[9999px] top-0 flex gap-1 text-sm font-semibold" aria-hidden="true" bind:this={measure}>
      {#each items as item (item.id)}
        <span data-id={item.id} class="h-9 px-3 flex items-center whitespace-nowrap">{item.label}</span>
      {/each}
      <span data-more class="h-9 px-3 flex items-center gap-1.5 whitespace-nowrap">More <ChevronDown class="w-3.5 h-3.5" /></span>
    </div>

    <div class="ml-auto flex items-center sm:gap-1 shrink-0">
      <button
        class="h-9 px-2 sm:px-2.5 flex items-center gap-2 rounded-md text-sm text-iron-muted hover:text-iron-foreground hover:bg-white/10"
        onclick={ongoto}
        aria-label="Go to an app or page"
      >
        <Search class="w-4 h-4" />
        <kbd class="hidden lg:inline font-sans text-xs border border-white/20 rounded px-1">⌘K</kbd>
      </button>

      <div class="hidden md:flex items-center gap-1">
        <a
          href="#/docs"
          class="h-9 w-9 grid place-items-center rounded-md hover:text-iron-foreground hover:bg-white/10
            {active === 'docs' ? 'text-iron-foreground bg-white/10' : 'text-iron-muted'}"
          title="Docs and API reference"
          aria-label="Docs and API reference"
        >
          <BookOpen class="w-4 h-4" />
        </a>
        <button
          class="h-9 w-9 grid place-items-center rounded-md text-iron-muted hover:text-iron-foreground hover:bg-white/10"
          onclick={cycleTheme}
          title={themeLabel}
          aria-label="{themeLabel}, click to change"
        >
          {@render themeIcon()}
        </button>
        {#if $me}
          <a
            href="#/account"
            class="flex items-center gap-2 h-10 pl-1 pr-1 xl:pr-2.5 rounded-full hover:bg-white/10 {active === 'account' ? 'bg-white/10' : ''}"
            title="Your account"
          >
            {@render avatar()}
            <span class="hidden xl:block text-sm leading-tight max-w-[10rem]">
              <span class="block truncate">{displayName($me)}</span>
              <span class="block text-[11px] text-iron-muted truncate">{$me.role === "none" ? "no access" : $me.role}{$me.via === "key" ? ", API key" : ""}</span>
            </span>
          </a>
        {/if}
        <button
          class="h-9 w-9 grid place-items-center rounded-md text-iron-muted hover:text-iron-foreground hover:bg-white/10"
          onclick={signOut}
          title="Sign out"
          aria-label="Sign out"
        >
          <LogOut class="w-4 h-4" />
        </button>
      </div>

      <!-- Phones: everything else is in the menu -->
      <button
        class="md:hidden h-9 pl-2.5 pr-3 flex items-center gap-2 rounded-md text-sm text-iron-foreground hover:bg-white/10"
        aria-haspopup="dialog"
        aria-expanded={menuOpen}
        onclick={() => (menuOpen = true)}
      >
        <Menu class="w-5 h-5" />
        <!-- Where you are, since the pages are in the menu -->
        <span class="max-w-[7.5rem] truncate {current ? 'font-semibold' : ''}">{current?.label ?? "Menu"}</span>
        {#if current}<span class="sr-only">, menu</span>{/if}
      </button>
    </div>
  </div>
</header>
<div class="brass-trim" aria-hidden="true"></div>

<dialog
  bind:this={menu}
  onclose={() => (menuOpen = false)}
  onclick={(e) => e.target === menu && (menuOpen = false)}
  aria-label="Menu"
  class="md:hidden m-0 w-full max-w-none h-dvh max-h-dvh p-0 bg-background text-foreground backdrop:bg-[rgb(var(--terminal)/0.45)]"
>
  {#if menuOpen}
    <div class="flex flex-col h-full">
      <div class="bg-iron text-iron-foreground shrink-0">
        <div class="px-4 sm:px-6 h-16 flex items-center gap-3">
          <a href="#/apps" class="flex items-center gap-2.5" aria-label="Docktrine home">
            <Logo class="w-8 h-8 sm:w-9 sm:h-9" />
            <span class="font-slab text-xl sm:text-2xl font-bold tracking-[0.01em]">Docktrine</span>
          </a>
          <button
            class="ml-auto h-9 w-9 grid place-items-center rounded-md text-iron-foreground hover:bg-white/10"
            aria-label="Close the menu"
            onclick={() => (menuOpen = false)}
          >
            <X class="w-5 h-5" />
          </button>
        </div>
      </div>
      <div class="brass-trim shrink-0" aria-hidden="true"></div>

      <nav class="flex-1 overflow-y-auto px-2 sm:px-4 py-3" aria-label="Main">
        {@render groupedList(items)}
      </nav>

      <div class="shrink-0 border-t bg-card px-4 sm:px-6 py-3 flex items-center gap-2">
        {#if $me}
          <a href="#/account" class="flex items-center gap-2.5 min-w-0 flex-1 rounded-md -ml-1 p-1 hover:bg-muted">
            {@render avatar()}
            <span class="min-w-0 text-sm leading-tight">
              <span class="block font-medium truncate">{displayName($me)}</span>
              <span class="block text-[12px] text-muted-foreground truncate">Account and API keys</span>
            </span>
          </a>
        {/if}
        <a href="#/docs" class="h-10 w-10 grid place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground" title="Docs" aria-label="Docs and API reference">
          <BookOpen class="w-[18px] h-[18px]" />
        </a>
        <button class="h-10 w-10 grid place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground" onclick={cycleTheme} title={themeLabel} aria-label="{themeLabel}, click to change">
          {@render themeIcon()}
        </button>
        <button class="h-10 w-10 grid place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground" onclick={signOut} title="Sign out" aria-label="Sign out">
          <LogOut class="w-[18px] h-[18px]" />
        </button>
      </div>
    </div>
  {/if}
</dialog>

{#snippet link(item: NavItem)}
  <a
    href={item.href}
    aria-current={active === item.id ? "page" : undefined}
    class="h-9 px-3 shrink-0 flex items-center rounded-md text-sm whitespace-nowrap
      {active === item.id ? 'brass-fill font-semibold' : 'text-iron-muted hover:text-iron-foreground hover:bg-white/10'}"
  >
    {item.label}
  </a>
{/snippet}

{#snippet groupedList(list: NavItem[])}
  {#each grouped(list) as g (g.id)}
    <p class="px-3 pt-3 pb-1.5 first:pt-1 text-[11px] font-semibold uppercase tracking-[0.16em] text-muted-foreground">{g.label}</p>
    {#each g.items as item (item.id)}
      {@const Icon = item.icon}
      <a
        href={item.href}
        aria-current={active === item.id ? "page" : undefined}
        class="mx-1 flex items-start gap-3 rounded-md px-2 py-2 border-l-2
          {active === item.id ? 'bg-brass/15 border-brass' : 'border-transparent hover:bg-muted'}"
      >
        <Icon class="w-[18px] h-[18px] mt-0.5 shrink-0 {active === item.id ? 'text-brass' : 'text-muted-foreground'}" />
        <span class="min-w-0">
          <span class="block text-[15px] {active === item.id ? 'font-semibold' : 'font-medium'}">{item.label}</span>
          <span class="block text-[13px] text-muted-foreground">{item.blurb}</span>
        </span>
      </a>
    {/each}
  {/each}
{/snippet}

{#snippet themeIcon()}
  {#if $theme === "light"}
    <Sun class="w-4 h-4" />
  {:else if $theme === "dark"}
    <Moon class="w-4 h-4" />
  {:else}
    <Monitor class="w-4 h-4" />
  {/if}
{/snippet}

{#snippet avatar()}
  <span class="w-8 h-8 shrink-0 rounded-full brass-fill grid place-items-center text-xs font-bold">
    {initials(displayName($me))}
  </span>
{/snippet}
