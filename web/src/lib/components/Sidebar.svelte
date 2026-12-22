<script lang="ts">
  // The navigation on tablets and wider, in place of a top bar: one bar down
  // the left with the logo, Go to, every page by group, then the docs and
  // your account at its foot. Below 1280px it shows icons only; wider, it
  // shows names unless folded, which this browser remembers. Phones have
  // Header instead. Pages come from $lib/nav.
  import { onMount, tick } from "svelte";
  import { me, can, canEverywhere, signOut, displayName } from "$lib/session";
  import { theme, type Theme } from "$lib/theme";
  import { folded } from "$lib/layout";
  import { navFor, grouped } from "$lib/nav";
  import { api } from "$lib/api";
  import Logo from "./ui/Logo.svelte";
  import { Search, BookOpen, CircleUser, Laptop, LogOut, Sun, Moon, Monitor, PanelLeftClose, PanelLeftOpen, ChevronsUpDown } from "lucide-svelte";

  let { active, ongoto }: { active: string; ongoto: () => void } = $props();

  let items = $derived(navFor({ can: (p) => $can(p), everywhere: (p) => $canEverywhere(p) }));
  const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘K" : "Ctrl K";
  let role = $derived(($me?.role === "none" ? "no access" : ($me?.role ?? "")) + ($me?.via === "key" ? ", API key" : ""));

  function initials(name: string) {
    const words = name.trim().split(/[\s._-]+/).filter(Boolean);
    return ((words[0]?.[0] ?? "?") + (words[1]?.[0] ?? "")).toUpperCase();
  }

  const themes: { id: Theme; label: string; icon: typeof Sun }[] = [
    { id: "system", label: "System", icon: Monitor },
    { id: "light", label: "Light", icon: Sun },
    { id: "dark", label: "Dark", icon: Moon },
  ];

  // Environments whose last deploy failed: a red lamp on Apps, from any page
  let failed = $state(0);
  function countFailed() {
    if (!$can("apps.view")) return;
    api.apps.list().then((l) => (failed = l.filter((s) => s.latest_deployment?.status === "failed").length), () => {});
  }

  // Which ends of the page list are scrolled out of sight, to fade them
  let pages = $state<HTMLElement>();
  let above = $state(false);
  let below = $state(false);
  function edges() {
    if (!pages) return;
    above = pages.scrollTop > 1;
    below = pages.scrollTop + pages.clientHeight < pages.scrollHeight - 1;
  }
  $effect(() => {
    if (!pages) return;
    const seen = new ResizeObserver(edges);
    seen.observe(pages);
    for (const c of pages.children) seen.observe(c);
    return () => seen.disconnect();
  });

  // The account menu, opening beside the bar
  let accountOpen = $state(false);
  let accountBox = $state<HTMLElement>();
  let avatarButton = $state<HTMLButtonElement>();
  const entries = () => [...(accountBox?.querySelectorAll<HTMLElement>("[role^=menuitem]") ?? [])];

  async function openAccount(last = false) {
    accountOpen = true;
    await tick();
    const list = entries();
    list[last ? list.length - 1 : 0]?.focus();
  }
  function closeAccount() {
    accountOpen = false;
    avatarButton?.focus({ preventScroll: true });
  }
  function avatarKey(e: KeyboardEvent) {
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    e.preventDefault();
    openAccount(e.key === "ArrowUp");
  }
  function accountKey(e: KeyboardEvent) {
    const list = entries();
    const i = list.indexOf(document.activeElement as HTMLElement);
    let to: number;
    if (e.key === "ArrowDown" || e.key === "ArrowRight") to = (i + 1) % list.length;
    else if (e.key === "ArrowUp" || e.key === "ArrowLeft") to = i <= 0 ? list.length - 1 : i - 1;
    else if (e.key === "Home") to = 0;
    else if (e.key === "End") to = list.length - 1;
    else if (e.key === " " && list[i] instanceof HTMLAnchorElement) {
      // Space works on every item of a menu, links included
      e.preventDefault();
      list[i].click();
      return;
    } else return;
    e.preventDefault();
    list[to]?.focus();
  }

  onMount(() => {
    countFailed();
    const every = setInterval(countFailed, 30_000);
    const outside = (e: Event) => accountOpen && !accountBox?.contains(e.target as Node);
    const press = (e: PointerEvent) => {
      if (!outside(e)) return;
      accountOpen = false;
      // Back to the avatar, unless the click focused something itself
      setTimeout(() => {
        if (!document.activeElement || document.activeElement === document.body) avatarButton?.focus({ preventScroll: true });
      });
    };
    // Tab, or Go to opening
    const focus = (e: FocusEvent) => {
      if (outside(e)) accountOpen = false;
    };
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape" && accountOpen) closeAccount();
    };
    const close = () => (accountOpen = false);
    window.addEventListener("pointerdown", press);
    window.addEventListener("focusin", focus);
    window.addEventListener("keydown", key);
    window.addEventListener("hashchange", close);
    return () => {
      clearInterval(every);
      window.removeEventListener("pointerdown", press);
      window.removeEventListener("focusin", focus);
      window.removeEventListener("keydown", key);
      window.removeEventListener("hashchange", close);
    };
  });
</script>

<aside class="side hidden md:flex flex-col fixed inset-y-0 left-0 z-30 bg-iron text-iron-foreground" class:open={!$folded}>
  <a href="#/apps" class="brand flex items-center gap-2.5 h-16 shrink-0 rounded-md" aria-label="Docktrine home">
    <Logo class="w-8 h-8 shrink-0" />
    <span class="wide font-slab text-[22px] font-bold tracking-[0.01em]">Docktrine</span>
  </a>

  <div class="px-3 pb-2">
    <button
      class="search w-full h-9 flex items-center gap-2.5 rounded-md text-iron-muted hover:text-iron-foreground text-[13.5px] transition-colors"
      onclick={ongoto}
      aria-label="Go to an app or page"
      title="Go to an app or page ({shortcut})"
    >
      <Search class="w-4 h-4 shrink-0" />
      <span class="wide flex-1 text-left">Go to…</span>
      <kbd class="wide font-sans text-[11px] px-1.5 py-0.5 rounded bg-white/5 border border-white/10">{shortcut}</kbd>
    </button>
  </div>

  <nav bind:this={pages} onscroll={edges} class="pages flex-1 overflow-y-auto overflow-x-hidden px-3 pb-4" class:above class:below aria-label="Main">
    {#each grouped(items) as g, i (g.id)}
      <div class={i ? "mt-5" : "mt-2"} role="group" aria-label={g.label}>
        <!-- The group's name; with icons only, a thin line -->
        <p class="caption" aria-hidden="true">{g.label}</p>
        {#each g.items as item (item.id)}
          {@const Icon = item.icon}
          <a href={item.href} title={item.label} aria-current={active === item.id ? "page" : undefined} class="page">
            <Icon class="w-[18px] h-[18px] shrink-0" />
            <span class="wide flex-1 truncate">{item.label}</span>
            {#if item.id === "apps" && failed}
              <span class="lamp" title={failed === 1 ? "A deploy failed" : `${failed} deploys failed`}></span>
              <span class="sr-only">, {failed === 1 ? "a deploy failed" : `${failed} deploys failed`}</span>
            {/if}
          </a>
        {/each}
      </div>
    {/each}
  </nav>

  <div class="foot shrink-0 px-3 pt-2 pb-3">
    <a href="#/docs" title="Docs" aria-current={active === "docs" ? "page" : undefined} class="page">
      <BookOpen class="w-[18px] h-[18px] shrink-0" /><span class="wide">Docs</span>
    </a>
    <button
      class="page fold w-full"
      onclick={() => folded.update((f) => !f)}
      title={$folded ? "Show the names" : "Icons only"}
      aria-label={$folded ? "Show the names" : "Icons only"}
    >
      {#if $folded}
        <PanelLeftOpen class="w-[18px] h-[18px] shrink-0" />
      {:else}
        <PanelLeftClose class="w-[18px] h-[18px] shrink-0" /><span class="wide">Icons only</span>
      {/if}
    </button>

    <div class="relative mt-2" bind:this={accountBox}>
      <button
        bind:this={avatarButton}
        class="me w-full flex items-center justify-center gap-2.5 rounded-md p-1.5 hover:bg-white/[0.06]
          {accountOpen || active === 'account' ? 'bg-white/[0.06]' : ''}"
        aria-label="{displayName($me)}, account menu"
        aria-haspopup="menu"
        aria-expanded={accountOpen}
        aria-controls={accountOpen ? "account-menu" : undefined}
        onclick={() => (accountOpen ? closeAccount() : openAccount())}
        onkeydown={avatarKey}
      >
        <span class="w-8 h-8 shrink-0 rounded-full brass-fill grid place-items-center text-[11px] font-bold">{initials(displayName($me))}</span>
        <span class="wide min-w-0 flex-1 text-left leading-tight">
          <span class="block text-[13.5px] font-medium truncate">{displayName($me)}</span>
          <span class="block text-[12px] text-iron-muted truncate">{role}</span>
        </span>
        <span class="wide shrink-0"><ChevronsUpDown class="w-4 h-4 text-iron-muted" /></span>
      </button>
      {#if accountOpen}
        <div class="absolute bottom-0 left-full ml-[18px] w-64 z-40 rounded-lg border bg-card text-foreground shadow-xl">
          <div class="px-4 py-3 border-b text-sm leading-snug">
            <p class="font-semibold truncate" title={displayName($me)}>{displayName($me)}</p>
            <p class="text-[13px] text-muted-foreground truncate">{role}</p>
          </div>
          <!-- svelte-ignore a11y_interactive_supports_focus -->
          <div id="account-menu" role="menu" aria-label="Account" class="p-1.5" onkeydown={accountKey}>
            <a href="#/account" role="menuitem" tabindex="-1" aria-current={active === "account" ? "page" : undefined} class="entry" onclick={closeAccount}>
              <CircleUser class="w-4 h-4 text-muted-foreground" /> Account
            </a>
            <a href="#/devices" role="menuitem" tabindex="-1" aria-current={active === "devices" ? "page" : undefined} class="entry" onclick={closeAccount}>
              <Laptop class="w-4 h-4 text-muted-foreground" /> My devices
            </a>
            <div class="my-1.5 -mx-1.5 px-3 py-2.5 border-y">
              <div role="group" aria-label="Theme" class="grid grid-cols-3 gap-0.5 rounded-md border p-0.5 bg-background">
                {#each themes as t (t.id)}
                  {@const Icon = t.icon}
                  {@const on = $theme === t.id}
                  <button
                    role="menuitemradio"
                    tabindex="-1"
                    aria-checked={on}
                    class="h-7 flex items-center justify-center gap-1.5 rounded-sm text-[13px]
                      {on ? 'bg-plate-deep text-foreground font-medium' : 'text-muted-foreground hover:text-foreground hover:bg-muted'}"
                    onclick={() => theme.set(t.id)}
                  >
                    <Icon class="w-3.5 h-3.5 shrink-0" />{t.label}
                  </button>
                {/each}
              </div>
            </div>
            <button role="menuitem" tabindex="-1" class="entry" onclick={signOut}>
              <LogOut class="w-4 h-4 text-muted-foreground" /> Sign out
            </button>
          </div>
        </div>
      {/if}
    </div>
  </div>
</aside>

<style>
  /* The brass edge, a fine line down the bar's side; dimmer on a dark page,
     where full brass glares */
  .side {
    width: 4.5rem;
    border-right: 1px solid #c99b47;
  }
  :global(.dark) .side {
    border-right-color: rgb(201 155 71 / 0.5);
  }
  .wide {
    display: none;
  }
  .brand {
    justify-content: center;
  }
  .caption {
    height: 1px;
    margin: 0 10px 8px;
    overflow: hidden;
    color: transparent;
    background: rgb(255 255 255 / 0.08);
  }
  .page {
    position: relative;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 11px;
    height: 36px;
    padding: 0 11px;
    border-radius: 6px;
    font-size: 14px;
    font-weight: 500;
    color: rgb(var(--iron-muted));
    transition:
      color 120ms,
      background-color 120ms;
  }
  .page:hover {
    color: rgb(var(--iron-foreground));
    background: rgb(255 255 255 / 0.06);
  }
  .page[aria-current="page"] {
    background: #c99b47;
    color: #231a0e;
    box-shadow: inset 0 0 0 1px #a57b2f;
  }
  .page:focus-visible,
  .me:focus-visible,
  .search:focus-visible,
  .brand:focus-visible {
    --tw-ring-offset-color: rgb(var(--iron));
  }
  /* Sunk into the bar */
  .search {
    padding: 0 11px;
    justify-content: center;
    background: rgb(0 0 0 / 0.28);
    box-shadow:
      inset 0 1px 3px rgb(0 0 0 / 0.5),
      0 1px 0 rgb(255 255 255 / 0.06);
  }
  /* When the pages overflow: a thin thumb on no track, while the pointer is
     over the bar, and the hidden end fading out */
  .pages {
    scrollbar-color: transparent transparent;
  }
  .side:hover .pages,
  .pages:focus-within {
    scrollbar-color: rgb(255 255 255 / 0.22) transparent;
  }
  .pages:hover {
    scrollbar-color: rgb(255 255 255 / 0.38) transparent;
  }
  .pages.above {
    mask-image: linear-gradient(to bottom, transparent, #000 28px);
  }
  .pages.below {
    mask-image: linear-gradient(to top, transparent, #000 28px);
  }
  .pages.above.below {
    mask-image: linear-gradient(to bottom, transparent, #000 28px, #000 calc(100% - 28px), transparent);
  }
  .foot {
    border-top: 1px solid rgb(255 255 255 / 0.07);
  }
  /* On the icon's corner, or at the end of the name */
  .lamp {
    position: absolute;
    top: 7px;
    right: 14px;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
    background: rgb(232 108 92);
    box-shadow: 0 0 6px 1px rgb(232 108 92 / 0.6);
  }
  .page[aria-current="page"] .lamp {
    box-shadow: 0 0 0 2px #c99b47;
  }
  /* In the menu: highlighted like a hovered item, not ringed */
  .entry {
    width: 100%;
    height: 36px;
    padding: 0 10px;
    display: flex;
    align-items: center;
    gap: 10px;
    border-radius: 6px;
    font-size: 14px;
  }
  .entry:hover,
  .entry:focus-visible {
    background: rgb(var(--muted));
    box-shadow: none;
  }
  .entry[aria-current="page"] {
    font-weight: 600;
  }

  @media (min-width: 1280px) {
    .side.open {
      width: 15rem;
    }
    .open .wide {
      display: block;
    }
    .open kbd.wide {
      display: inline;
    }
    .open .brand {
      justify-content: flex-start;
      padding: 0 16px;
    }
    .open .search,
    .open .page,
    .open .me {
      justify-content: flex-start;
    }
    .open .me {
      padding-left: 4px;
    }
    .open .caption {
      height: auto;
      margin: 0 0 4px;
      padding: 0 10px;
      overflow: visible;
      background: none;
      color: rgb(var(--iron-muted) / 0.85);
      font-size: 12px;
      font-weight: 500;
    }
    .open .lamp {
      position: static;
    }
  }
</style>
