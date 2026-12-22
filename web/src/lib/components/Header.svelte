<script lang="ts">
  // The top bar on phones, stuck to the top of every page: the logo, Go to
  // and a full-screen menu with everything. Wider screens have Sidebar
  // instead. Pages come from $lib/nav.
  import { onMount } from "svelte";
  import { me, can, canEverywhere, signOut, displayName } from "$lib/session";
  import { theme, type Theme } from "$lib/theme";
  import { navFor, grouped } from "$lib/nav";
  import Logo from "./ui/Logo.svelte";
  import { Sun, Moon, Monitor, LogOut, Search, BookOpen, Menu, X, Laptop } from "lucide-svelte";

  let { active, ongoto }: { active: string; ongoto: () => void } = $props();

  let items = $derived(navFor({ can: (p) => $can(p), everywhere: (p) => $canEverywhere(p) }));
  let current = $derived(items.find((i) => i.id === active));

  const themes: { id: Theme; label: string; icon: typeof Sun }[] = [
    { id: "system", label: "System", icon: Monitor },
    { id: "light", label: "Light", icon: Sun },
    { id: "dark", label: "Dark", icon: Moon },
  ];

  let role = $derived(($me?.role === "none" ? "no access" : ($me?.role ?? "")) + ($me?.via === "key" ? ", API key" : ""));

  function initials(name: string) {
    const words = name.trim().split(/[\s._-]+/).filter(Boolean);
    return ((words[0]?.[0] ?? "?") + (words[1]?.[0] ?? "")).toUpperCase();
  }

  // The menu
  let menuOpen = $state(false);
  let menu = $state<HTMLDialogElement>();
  $effect(() => {
    if (!menu) return;
    if (menuOpen && !menu.open) menu.showModal();
    if (!menuOpen && menu.open) menu.close();
  });

  onMount(() => {
    const close = () => (menuOpen = false);
    // Crossing into the wide layout with the menu open
    const wide = window.matchMedia("(min-width: 768px)");
    window.addEventListener("hashchange", close);
    wide.addEventListener("change", close);
    return () => {
      window.removeEventListener("hashchange", close);
      wide.removeEventListener("change", close);
    };
  });
</script>

<div class="md:hidden sticky top-0 z-30">
  <header class="bg-iron text-iron-foreground">
    <div class="px-4 sm:px-6 h-16 flex items-center gap-x-3">
      <a href="#/apps" class="flex items-center gap-2.5 shrink-0 rounded-md" aria-label="Docktrine home">
        <Logo class="w-8 h-8 sm:w-9 sm:h-9 -ml-[1.5px]" />
        <span class="font-slab text-xl sm:text-2xl font-bold tracking-[0.01em]">Docktrine</span>
      </a>
      <div class="ml-auto flex items-center gap-2">
        <button
          class="h-9 px-[9px] flex items-center rounded-md text-iron-muted hover:text-iron-foreground hover:bg-white/10"
          onclick={ongoto}
          aria-label="Go to an app or page"
        >
          <Search class="w-[18px] h-[18px]" />
        </button>
        <button
          class="h-9 pl-2.5 pr-3 flex items-center gap-2 rounded-md text-sm text-iron-foreground hover:bg-white/10"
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
</div>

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
            <Logo class="w-8 h-8 sm:w-9 sm:h-9 -ml-[1.5px]" />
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
        {@render groupedList()}
      </nav>

      <div class="shrink-0 border-t bg-card px-4 sm:px-6 py-3 space-y-3">
        <div class="flex items-center gap-2">
          <a
            href="#/account"
            aria-current={active === "account" ? "page" : undefined}
            onclick={() => (menuOpen = false)}
            class="flex items-center gap-2.5 min-w-0 flex-1 rounded-md -ml-1 p-1 hover:bg-muted"
          >
            {@render avatar()}
            <span class="min-w-0 text-sm leading-tight">
              <span class="block font-medium truncate">{displayName($me)}</span>
              <span class="block text-[12px] text-muted-foreground truncate">{role}<span class="sr-only">, your account</span></span>
            </span>
          </a>
          <a
            href="#/docs"
            aria-current={active === "docs" ? "page" : undefined}
            onclick={() => (menuOpen = false)}
            class="h-10 px-2.5 flex items-center gap-2 rounded-md text-sm text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <BookOpen class="w-4 h-4" /> Docs
          </a>
          <a
            href="#/devices"
            aria-current={active === "devices" ? "page" : undefined}
            onclick={() => (menuOpen = false)}
            aria-label="My devices"
            class="h-10 px-2.5 flex items-center gap-2 rounded-md text-sm text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <Laptop class="w-4 h-4" />
          </a>
          <button class="h-10 px-2.5 flex items-center gap-2 rounded-md text-sm whitespace-nowrap text-muted-foreground hover:bg-muted hover:text-foreground" onclick={signOut}>
            <LogOut class="w-4 h-4" /> Sign out
          </button>
        </div>
        {@render themePicker()}
      </div>
    </div>
  {/if}
</dialog>

{#snippet groupedList()}
  {#each grouped(items) as g (g.id)}
    <p class="px-3 pt-3 pb-1.5 first:pt-1 text-[11px] font-semibold uppercase tracking-[0.16em] text-muted-foreground">{g.label}</p>
    {#each g.items as item (item.id)}
      {@const Icon = item.icon}
      {@const here = active === item.id}
      <a
        href={item.href}
        aria-current={here ? "page" : undefined}
        onclick={() => (menuOpen = false)}
        class="mx-1 flex items-start gap-3 rounded-md px-2.5 py-2 {here ? 'brass-fill' : 'border border-transparent hover:bg-muted'}"
      >
        <Icon class="w-[18px] h-[18px] mt-0.5 shrink-0 {here ? '' : 'text-muted-foreground'}" />
        <span class="min-w-0">
          <span class="block text-[15px] {here ? 'font-semibold' : 'font-medium'}">{item.label}</span>
          <span class="block text-[13px] {here ? '' : 'text-muted-foreground'}">{item.blurb}</span>
        </span>
      </a>
    {/each}
  {/each}
{/snippet}

{#snippet themePicker()}
  <div role="group" aria-label="Theme" class="grid grid-cols-3 gap-0.5 rounded-md border p-0.5 bg-background">
    {#each themes as t (t.id)}
      {@const Icon = t.icon}
      {@const on = $theme === t.id}
      <button
        aria-pressed={on}
        class="h-9 flex items-center justify-center gap-1.5 rounded-sm text-[13px]
          {on ? 'bg-plate-deep text-foreground font-medium' : 'text-muted-foreground hover:text-foreground hover:bg-muted'}"
        onclick={() => theme.set(t.id)}
      >
        <Icon class="w-3.5 h-3.5 shrink-0" />{t.label}
      </button>
    {/each}
  </div>
{/snippet}

{#snippet avatar()}
  <span class="w-9 h-9 shrink-0 rounded-full brass-fill grid place-items-center text-xs font-bold">
    {initials(displayName($me))}
  </span>
{/snippet}
