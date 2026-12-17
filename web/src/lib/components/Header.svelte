<script lang="ts">
  // The top bar, stuck to the top of every page. On wide screens: the logo,
  // the pages as icons, search and the account menu. On phones: the logo,
  // search and a full-screen menu with everything. Pages come from $lib/nav.
  import { onMount, tick } from "svelte";
  import { me, can, canEverywhere, signOut, displayName } from "$lib/session";
  import { theme, type Theme } from "$lib/theme";
  import { navFor, grouped, type NavItem } from "$lib/nav";
  import Logo from "./ui/Logo.svelte";
  import { Sun, Moon, Monitor, LogOut, Search, BookOpen, Menu, X, CircleUser } from "lucide-svelte";

  let { active, ongoto }: { active: string; ongoto: () => void } = $props();

  let items = $derived(navFor({ can: (p) => $can(p), everywhere: (p) => $canEverywhere(p) }));
  let current = $derived(items.find((i) => i.id === active));
  // More pages than fit beside the name on a tablet: the logo stands alone
  // there, which leaves room for 12
  let crowded = $derived(items.length > 8);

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

  // The page whose name shows under its icon. Escape hides it.
  let tip = $state("");
  function showTip(id: string) {
    // Not while a dashboard card is dragged across the bar
    if (!document.body.classList.contains("select-none")) tip = id;
  }

  // The account menu
  const entry =
    "w-full h-9 px-2.5 flex items-center gap-2.5 rounded-md text-sm hover:bg-muted focus-visible:bg-muted focus-visible:ring-inset focus-visible:ring-offset-0 aria-[current=page]:font-semibold";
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
      accountOpen = false;
      menuOpen = false;
    };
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
      if (e.key !== "Escape") return;
      tip = "";
      if (accountOpen) closeAccount();
    };
    // Crossing into the other layout with a menu open
    const wide = window.matchMedia("(min-width: 768px)");
    window.addEventListener("hashchange", close);
    window.addEventListener("pointerdown", press);
    window.addEventListener("focusin", focus);
    window.addEventListener("keydown", key);
    wide.addEventListener("change", close);
    return () => {
      window.removeEventListener("hashchange", close);
      window.removeEventListener("pointerdown", press);
      window.removeEventListener("focusin", focus);
      window.removeEventListener("keydown", key);
      wide.removeEventListener("change", close);
    };
  });
</script>

<div class="sticky top-0 z-30">
  <header class="bg-iron text-iron-foreground">
    <div class="max-w-7xl mx-auto px-4 sm:px-6 h-16 flex items-center gap-x-3">
      <a href="#/apps" class="flex items-center gap-2.5 shrink-0 rounded-md" aria-label="Docktrine home">
        <Logo class="w-8 h-8 sm:w-9 sm:h-9 -ml-[1.5px]" />
        <span class="font-slab text-xl sm:text-2xl font-bold tracking-[0.01em] {crowded ? 'md:max-lg:hidden' : ''}">Docktrine</span>
      </a>

      <!-- Wide screens: every page, one gap between them all. The groups are
           for screen readers: most have one page, so marking them looks
           uneven. Nothing here changes size with the page, so the icons
           stay where they are. -->
      <nav class="hidden md:flex items-center gap-1 ml-3 shrink-0" aria-label="Main">
        {#each grouped(items) as g (g.id)}
          <div class="flex items-center gap-1" role="group" aria-label={g.label}>
            {#each g.items as item (item.id)}
              {@render page(item)}
            {/each}
          </div>
        {/each}
      </nav>
      {#if current}
        <!-- The links' aria-current already says it to screen readers -->
        <span data-current class="hidden md:block min-w-0 truncate text-sm font-semibold" aria-hidden="true">{current.label}</span>
      {/if}

      <div class="ml-auto flex items-center gap-1 shrink-0">
        <button
          class="h-9 px-[9px] flex items-center gap-2 rounded-md text-sm text-iron-muted hover:text-iron-foreground hover:bg-white/10"
          onclick={ongoto}
          aria-label="Go to an app or page"
        >
          <Search class="w-[18px] h-[18px]" />
          <kbd class="hidden lg:inline font-sans text-xs border border-white/20 rounded px-1">⌘K</kbd>
        </button>

        <div class="relative hidden md:block" bind:this={accountBox}>
          <button
            bind:this={avatarButton}
            class="block rounded-full transition-shadow
              {accountOpen || active === 'account' || active === 'docs' ? 'ring-2 ring-iron-foreground/70 ring-offset-2 ring-offset-iron' : 'hover:ring-2 hover:ring-white/25'}"
            aria-label="{displayName($me)}, account menu"
            aria-haspopup="menu"
            aria-expanded={accountOpen}
            aria-controls={accountOpen ? "account-menu" : undefined}
            onclick={() => (accountOpen ? closeAccount() : openAccount())}
            onkeydown={avatarKey}
          >
            {@render avatar()}
          </button>
          {#if accountOpen}
            <div class="absolute right-0 top-full mt-6 w-64 rounded-lg border bg-card text-foreground shadow-xl">
              <div class="px-4 py-3 border-b text-sm leading-snug">
                <p class="font-semibold truncate" title={displayName($me)}>{displayName($me)}</p>
                <p class="text-[13px] text-muted-foreground truncate">{role}</p>
              </div>
              <!-- svelte-ignore a11y_interactive_supports_focus -->
              <div id="account-menu" role="menu" aria-label="Account" class="p-1.5" onkeydown={accountKey}>
                <a href="#/account" role="menuitem" tabindex="-1" aria-current={active === "account" ? "page" : undefined} class={entry} onclick={closeAccount}>
                  <CircleUser class="w-4 h-4 text-muted-foreground" /> Account
                </a>
                <a href="#/docs" role="menuitem" tabindex="-1" aria-current={active === "docs" ? "page" : undefined} class={entry} onclick={closeAccount}>
                  <BookOpen class="w-4 h-4 text-muted-foreground" /> Docs
                </a>
                <div class="my-1.5 -mx-1.5 px-3 py-2.5 border-y">
                  {@render themePicker(true)}
                </div>
                <button role="menuitem" tabindex="-1" class={entry} onclick={signOut}>
                  <LogOut class="w-4 h-4 text-muted-foreground" /> Sign out
                </button>
              </div>
            </div>
          {/if}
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
          <button class="h-10 px-2.5 flex items-center gap-2 rounded-md text-sm whitespace-nowrap text-muted-foreground hover:bg-muted hover:text-foreground" onclick={signOut}>
            <LogOut class="w-4 h-4" /> Sign out
          </button>
        </div>
        {@render themePicker(false)}
      </div>
    </div>
  {/if}
</dialog>

{#snippet page(item: NavItem)}
  {@const Icon = item.icon}
  {@const here = active === item.id}
  <a
    href={item.href}
    aria-label={item.label}
    aria-current={here ? "page" : undefined}
    class="relative w-9 h-9 shrink-0 flex items-center justify-center rounded-md
      {here ? 'brass-fill' : 'text-iron-muted hover:text-iron-foreground hover:bg-white/10'}"
    onpointerenter={(e) => e.pointerType === "mouse" && showTip(item.id)}
    onpointerleave={() => (tip = "")}
    onfocus={(e) => e.currentTarget.matches(":focus-visible") && showTip(item.id)}
    onblur={() => (tip = "")}
    onclick={() => (tip = "")}
  >
    <Icon class="w-[18px] h-[18px] shrink-0" />
    {#if tip === item.id}
      <!-- The link's own label already says it to screen readers -->
      <span
        data-tip
        aria-hidden="true"
        class="absolute top-full mt-1.5 left-1/2 -translate-x-1/2 px-2 py-1 rounded-md border bg-card text-foreground text-[13px] font-medium leading-tight whitespace-nowrap shadow-lg"
      >{item.label}</span>
    {/if}
  </a>
{/snippet}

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

<!-- In the account menu its buttons are menu items; on phones, plain toggles -->
{#snippet themePicker(inMenu: boolean)}
  <div role="group" aria-label="Theme" class="grid grid-cols-3 gap-0.5 rounded-md border p-0.5 bg-background">
    {#each themes as t (t.id)}
      {@const Icon = t.icon}
      {@const on = $theme === t.id}
      <button
        role={inMenu ? "menuitemradio" : undefined}
        tabindex={inMenu ? -1 : undefined}
        aria-checked={inMenu ? on : undefined}
        aria-pressed={inMenu ? undefined : on}
        class="{inMenu ? 'h-7' : 'h-9'} flex items-center justify-center gap-1.5 rounded-sm text-[13px]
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
