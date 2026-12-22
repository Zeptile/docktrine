<script lang="ts">
  import { tick } from "svelte";
  import { GUIDE_GROUPS, GUIDES, REPO, fetchGuide, guideBySlug } from "$lib/docs";
  import ApiReference from "./docs/ApiReference.svelte";
  import BuildInfo from "./ui/BuildInfo.svelte";
  import { ChevronDown, Menu, Pencil } from "lucide-svelte";
  import "./docs/docs.css";

  // #/docs/<guide>[/<heading>], or #/docs/api[/<endpoint or tag>]
  let { page, anchor }: { page: string; anchor?: string } = $props();

  let guide = $derived(page === "api" ? undefined : guideBySlug.get(page));
  let index = $derived(guide ? GUIDES.indexOf(guide) : -1);
  let prev = $derived(index > 0 ? GUIDES[index - 1] : undefined);
  let next = $derived(index >= 0 ? GUIDES[index + 1] : undefined);

  let prose = $state<HTMLElement>();
  let status = $state<"loading" | "ready" | "failed">("loading");
  let toc = $state<{ id: string; text: string; depth: number }[]>([]);
  let activeId = $state("");
  let menuOpen = $state(false);
  let apiTags = $state<{ tag: string; label: string; count: number }[]>([]);

  $effect(() => {
    document.title = guide ? `${guide.title} · Docktrine docs` : page === "api" ? "API reference · Docktrine docs" : "Docs · Docktrine";
  });

  // Load and render the guide whenever it changes
  $effect(() => {
    const doc = guide;
    if (!doc) return;
    status = "loading";
    toc = [];
    let stale = false;
    Promise.all([fetchGuide(doc.path), import("$lib/markdown")])
      .then(async ([md, { renderGuide }]) => {
        if (stale) return;
        const body = renderGuide(md, doc);
        status = "ready";
        await tick();
        if (stale || !prose) return;
        prose.replaceChildren(...body.childNodes);
        toc = [...prose.querySelectorAll<HTMLElement>("h2, h3")].map((h) => ({
          id: h.id,
          text: (h.textContent ?? "").replace(/^#/, ""),
          depth: Number(h.tagName[1]),
        }));
        scrollTo(anchor, true);
      })
      .catch(() => !stale && (status = "failed"));
    return () => (stale = true);
  });

  // On a phone the guide list opens over the page; following any link closes it
  $effect(() => {
    void page;
    void anchor;
    menuOpen = false;
  });

  // A new heading in the same guide scrolls to it
  let shown = "";
  $effect(() => {
    const key = `${page}/${anchor ?? ""}`;
    if (status === "ready" && shown && shown !== key && shown.split("/")[0] === page) scrollTo(anchor);
    if (status === "ready") shown = key;
  });

  // "On this page" follows the reader
  $effect(() => {
    if (!toc.length || !prose) return;
    const heads = toc.map((t) => document.getElementById(t.id)).filter((h): h is HTMLElement => !!h);
    const visible = new Set<Element>();
    const spy = new IntersectionObserver(
      (entries) => {
        entries.forEach((e) => (e.isIntersecting ? visible.add(e.target) : visible.delete(e.target)));
        const active =
          heads.find((h) => visible.has(h)) ?? [...heads].reverse().find((h) => h.getBoundingClientRect().top < 190) ?? heads[0];
        activeId = active?.id ?? "";
      },
      // Below the phones' top bar, in the upper third
      { rootMargin: `-${parseInt(getComputedStyle(document.documentElement).getPropertyValue("--header")) || 0}px 0px -65% 0px` },
    );
    heads.forEach((h) => spy.observe(h));
    return () => spy.disconnect();
  });

  function scrollTo(id: string | undefined, fresh = false) {
    if (!id) {
      if (fresh) window.scrollTo(0, 0);
      return;
    }
    const el = document.getElementById(id);
    if (!el) return;
    el.scrollIntoView({ behavior: fresh ? "auto" : "smooth", block: "start" });
    el.classList.remove("flash");
    void el.offsetWidth;
    el.classList.add("flash");
  }

  const CHECK = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg>';

  // Copy buttons on every code block, in guides and the API reference
  async function onClick(e: MouseEvent) {
    const btn = (e.target as Element).closest<HTMLButtonElement>(".doc-code .copy");
    if (!btn) return;
    const text = btn.closest<HTMLElement>("[data-copy]")?.dataset.copy ?? "";
    try {
      await navigator.clipboard.writeText(text.replace(/\n$/, ""));
    } catch {
      return;
    }
    const icon = btn.innerHTML;
    btn.classList.add("done");
    btn.innerHTML = CHECK;
    setTimeout(() => {
      btn.classList.remove("done");
      btn.innerHTML = icon;
    }, 1600);
  }
</script>

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
<div
  class="docs grid grid-cols-1 gap-x-10 lg:grid-cols-[13rem_minmax(0,1fr)] {guide && toc.length > 1 ? 'xl:grid-cols-[13rem_minmax(0,1fr)_12rem]' : ''}"
  onclick={onClick}
>
  <button
    class="docs-menu-toggle lg:hidden mb-4 h-10 px-3 w-full flex items-center gap-2 rounded-md border border-input bg-card text-sm"
    aria-expanded={menuOpen}
    aria-controls="docs-guides"
    onclick={() => (menuOpen = !menuOpen)}
  >
    <Menu class="w-4 h-4 shrink-0" />
    <span class="truncate"><span class="text-muted-foreground">Guides /</span> {guide?.title ?? (page === "api" ? "API reference" : "Docs")}</span>
    <ChevronDown class="w-4 h-4 ml-auto shrink-0 transition-transform {menuOpen ? 'rotate-180' : ''}" />
  </button>

  <aside id="docs-guides" class="docs-side {menuOpen ? '' : 'hidden'} lg:block" aria-label="Guides">
    {#each GUIDE_GROUPS as g}
      <h4>{g.group}</h4>
      {#each g.items as d}
        <a href="#/docs/{d.slug}" class:active={d.slug === page} aria-current={d.slug === page ? "page" : undefined}>{d.title}</a>
      {/each}
      {#if g.group === "Reference"}
        <a href="#/docs/api" class:active={page === "api"} aria-current={page === "api" ? "page" : undefined}>API reference</a>
        {#if page === "api"}
          {#each apiTags as t}
            <a class="sub" href="#/docs/api/tag-{t.tag}">{t.label} <small>{t.count}</small></a>
          {/each}
        {/if}
      {/if}
    {/each}
    <BuildInfo class="mt-8 pt-4 border-t pl-3" />
  </aside>

  <article class="min-w-0">
    {#if page === "api"}
      <ApiReference {anchor} bind:tags={apiTags} />
    {:else if !guide}
      <p class="text-muted-foreground py-10">There's no guide here. <a class="text-link hover:underline" href="#/docs">Start from the beginning</a>.</p>
    {:else}
      <p class="eyebrow mb-3">{guide.group}</p>
      {#if status === "loading"}
        <p class="flex items-center gap-3 py-16 text-muted-foreground"><span class="light light-deploying"></span> Loading {guide.title}…</p>
      {:else if status === "failed"}
        <p class="py-16 text-muted-foreground">
          Couldn't load this guide. <a class="text-link hover:underline" href="{REPO}/blob/main/{guide.path}" target="_blank" rel="noopener">Read it on GitHub</a>.
        </p>
      {/if}
      <div class="doc-prose" class:hidden={status !== "ready"} bind:this={prose}></div>
      {#if status === "ready"}
        <a class="mt-10 inline-flex items-center gap-1.5 text-[13px] text-muted-foreground hover:text-foreground" href="{REPO}/edit/main/{guide.path}" target="_blank" rel="noopener">
          <Pencil class="w-3.5 h-3.5" /> Improve this page on GitHub
        </a>
        <nav class="mt-10 max-w-[48rem] grid sm:grid-cols-2 gap-3.5" aria-label="Previous and next">
          {#if prev}
            <a class="riveted doc-pager" href="#/docs/{prev.slug}"><small>Previous</small><strong>{prev.title}</strong></a>
          {/if}
          <a class="riveted doc-pager text-right sm:col-start-2" href={next ? `#/docs/${next.slug}` : "#/docs/api"}>
            <small>Next</small><strong>{next ? next.title : "API reference"}</strong>
          </a>
        </nav>
      {/if}
    {/if}
  </article>

  {#if guide && toc.length > 1}
    <nav class="docs-toc hidden xl:block" aria-label="On this page">
      <h4>On this page</h4>
      {#each toc as t}
        <a href="#/docs/{page}/{t.id}" class:active={t.id === activeId} class:depth-3={t.depth === 3}>{t.text}</a>
      {/each}
    </nav>
  {/if}
</div>
