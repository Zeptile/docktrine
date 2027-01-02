<script lang="ts">
  // The links between apps, and to managed databases. #/network/links shows
  // all of them at once, as a constellation. #/network/links/<app>/<environment>
  // or /<database> puts one in the centre: those that open it on its left,
  // those it opens on its right, the rest further
  // out. The sign on each line
  // picks that link, to approve or revoke it in the bar below; a database's is
  // changed on its own page.
  import { onMount, untrack } from "svelte";
  import { fade } from "svelte/transition";
  import { api, type LinkRef, type LinksView } from "$lib/api";
  import { can } from "$lib/session";
  import LinkActions from "./LinkActions.svelte";
  import { serviceName } from "./util";
  import Constellation from "./Constellation.svelte";
  import { dust, FEW, layoutConstellation, sky, starLines } from "./constellation";
  import { ALL_HREF, appsOf, disc, gear, isDatabase, isOpen, layoutOrbit, linksHref, NARROW, start, ties, waits, type Level, type Tie } from "./orbit";
  import { ArrowRight, Ban, CircleCheck, CircleDashed, Database, Hourglass, Orbit, Waypoints } from "lucide-svelte";
  import AppIcon from "../ui/AppIcon.svelte";
  import Button from "../ui/Button.svelte";

  let { view, app, onchange }: { view: LinksView; app?: string; onchange: () => void } = $props();

  // Each environment's node, for grants on a node
  let servers = $state<Record<string, string>>({});
  onMount(() => {
    api.apps
      .list()
      .then((all) => (servers = Object.fromEntries(all.map((a) => [`${a.environment.app}/${a.environment.name}`, a.environment.server]))))
      .catch(() => {});
  });

  let width = $state(0);
  let picked = $state("");
  let all = $derived(ties(view));
  let apps = $derived(appsOf(all));
  // Kept while links change, so answering one doesn't move you elsewhere
  let first = $state(untrack(() => start(all)));
  // The app you were at before looking at the whole picture
  let last = $state("");
  let whole = $derived(!app || !apps.includes(app));
  let at = $derived(whole ? last : app);
  let me = $derived(at && apps.includes(at) ? at : apps.includes(first) ? first : start(all));
  let near = $derived(all.filter((t) => t.from === me || t.to === me));
  let sel = $derived(near.find((t) => t.key === picked) ?? near.find(waits) ?? (near.length === 1 ? near[0] : undefined));
  let waiting = $derived(all.filter(waits));
  let o = $derived(layoutOrbit(width, me, all));
  // Drawn again only when the apps or who is linked to whom change
  $effect(() => { if (!whole) last = me; });
  let shape = $derived(JSON.stringify(all.map((t) => [t.from, t.to])));
  // Laid out in steps of 40px, so resizing the window stays smooth
  let step = $derived(Math.max(Math.min(width, 280), Math.floor(width / 40) * 40));
  let map = $derived.by(() => {
    if (!whole || !step) return null;
    const links: [string, string][] = JSON.parse(shape);
    return layoutConstellation(step, [...new Set(links.flat())].sort((a, b) => a.localeCompare(b)), links);
  });
  let stars = $derived(dust(width, map?.height ?? o.height));
  let behind = $derived(map ? sky(map, step, me) : null);
  let lines = $derived(map ? starLines(map, all) : []);
  // With many apps, only the links that aren't open get a sign
  let few = $derived(apps.length <= FEW);
  let hot = $state("");
  $effect(() => { if (!whole) hot = ""; });
  let beside = $derived(new Set(all.filter((t) => t.from === hot || t.to === hot).flatMap((t) => [t.from, t.to])));

  // Apps and environments have no slash in their names
  const toRef = (a: string): LinkRef => ({ app: a.split("/")[0], environment: a.split("/")[1] });
  const provider = (t: Tie) => (t.link ?? t.decision)!.provider;
  const canDecide = (t: Tie) => !t.db && $can("apps.deploy", { app: provider(t).app, env: provider(t).environment, server: servers[t.to] });
  // A decision can cover environments that don't exist, such as shop/*, and
  // a database can be allowed to every preview
  let real = $derived(new Set(all.flatMap((t) => (t.db ? [t.to, ...(t.db.state === "approved" ? [] : [t.from])] : t.link ? [t.from, ...(t.link.reason === "no_provider" ? [] : [t.to])] : [t.to]))));
  const pageHref = (a: string) => (isDatabase(a) ? `#/databases/${encodeURIComponent(a)}` : `#/apps/${a.split("/").map(encodeURIComponent).join("/")}`);
  const outline = (a: string, r: number, teeth: number, depth: number) => (isDatabase(a) ? disc(r - 1) : gear(r, teeth, depth));

  // Every trip turns the gears
  let turns = $state(0);
  $effect(() => { me; untrack(() => turns++); });
  const icons: Record<Level, typeof Ban> = { ok: CircleCheck, warn: Hourglass, bad: Ban, none: CircleDashed };
  const color: Record<Level, string> = { ok: "text-success", warn: "text-warning", bad: "text-destructive", none: "text-muted-foreground" };

  // The lines come in once the apps have arrived
  const still = typeof matchMedia !== "undefined" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  const arrive = still ? { duration: 0 } : { delay: 380, duration: 200 };
</script>

{#if !all.length}
  <div class="riveted px-6 sm:px-8 py-5" data-testid="links-empty">
    <p class="font-medium">No links yet.</p>
    <p class="text-sm text-muted-foreground mt-1">
      An app offers a port with <code class="font-mono text-[13px]">private:</code> in its docktrine.yaml, and another connects to it by
      name once it lists it under <code class="font-mono text-[13px]">uses:</code>. <a href="#/docs/manifest/private-services" class="text-link hover:underline">How</a>
    </p>
  </div>
{:else}
  {#if waiting.length}
    <div class="mb-4 flex flex-wrap items-center gap-2 text-[13px]" data-testid="waiting">
      <span class="flex items-center gap-1.5 font-medium text-warning mr-1"><Hourglass class="size-4" aria-hidden="true" /> Waiting for approval</span>
      {#each waiting as t (t.key)}
        <a href={linksHref(t.to)} onclick={() => (picked = t.key)} class="inline-flex items-center gap-1.5 max-w-full rounded-full border bg-card px-3 py-1 hover:border-brass {!whole && t.key === sel?.key ? 'border-brass' : 'border-warning/50'}">
          <span class="truncate">{t.from}</span><ArrowRight class="size-3.5 shrink-0 text-muted-foreground" aria-label="to open" /><span class="truncate">{t.to}</span>
        </a>
      {/each}
    </div>
  {/if}

  <div class="riveted" data-testid="links" data-app={me} data-view={whole ? "all" : "one"}>
    <div class="px-3 sm:px-5 pt-4 pb-3">
      <div class="flex items-start justify-between gap-4 mb-1 text-[13px] text-muted-foreground">
        {#if whole}
          <span>Every link between apps and to databases</span>
        {:else if width >= NARROW}
          <span>Apps that open {me}</span>{#if !isDatabase(me)}<span class="ml-auto">What {me} opens</span>{/if}
        {:else}
          <span>{isDatabase(me) ? "The apps that open it." : "Above: what opens it. Below: what it opens."}</span>
        {/if}
        <a href={whole ? linksHref(me) : ALL_HREF} class="corner" data-testid="links-view" title={whole ? `Put ${me} in the centre` : "Show every link"} aria-label={whole ? `Put ${me} in the centre` : "Show every link"}>
          {#if whole}<Orbit class="size-3.5" aria-hidden="true" /><span>Focus</span>{:else}<Waypoints class="size-3.5" aria-hidden="true" /><span>Show all</span>{/if}
        </a>
      </div>
      <div bind:clientWidth={width} class="min-w-0">
        {#if width}
          <div class="stage relative overflow-hidden text-[13px] leading-tight" style="height:{map?.height ?? o.height}px">
            <svg class="absolute inset-0 w-full h-full pointer-events-none" aria-hidden="true" data-testid="stars">
              {#each stars as s}<circle cx={s.x} cy={s.y} r={s.r} class="dust" />{/each}
            </svg>
            {#if map && behind}
              <svg in:fade|global={{ duration: arrive.duration }} class="absolute inset-0 w-full pointer-events-none" height={map.height} fill="none" aria-hidden="true" data-testid="sky">
                <!-- The rings stop short of the gears -->
                <mask id="clear" maskUnits="userSpaceOnUse" x="0" y="0" width={step} height={map.height}>
                  <rect width={step} height={map.height} fill="white" />
                  {#each Object.values(map.stars) as s}<circle cx={s.x} cy={s.y} r={s.r + 9} fill="black" />{/each}
                </mask>
                <g transform="translate({(width - step) / 2} 0)" mask="url(#clear)">
                  {#each behind.rings as [rx, ry], i}<ellipse cx={behind.x} cy={behind.y} {rx} {ry} class="track" stroke-width="1" stroke-opacity={Math.max(0.12, 0.34 - i * 0.05)} />{/each}
                </g>
              </svg>
              <svg in:fade|global={arrive} class="absolute inset-0 w-full pointer-events-none" height={map.height} fill="none" aria-hidden="true"><g transform="translate({(width - step) / 2} 0)"><Constellation {lines} {hot} {color} /></g></svg>
            {:else}
              {#if o.ring}
                <svg class="absolute inset-0 w-full pointer-events-none" height={o.height} fill="none" aria-hidden="true"><ellipse cx={o.cx} cy={o.cy} rx={o.ring[0]} ry={o.ring[1]} class="track" stroke-width="1" stroke-opacity="0.18" /></svg>
              {/if}
              {#key me}
                <svg in:fade|global={arrive} class="absolute inset-0 w-full pointer-events-none" height={o.height} fill="none" aria-hidden="true">
                  {#each o.paths as p (p.tie.key)}
                    {@const open = isOpen(p.tie)}
                    {@const on = p.tie.key === sel?.key}
                    <g class={color[p.tie.level]}>
                      <path d={p.d} class="line" class:on stroke-width={on ? 2.5 : 1.5} stroke-linecap="round" stroke-dasharray={open ? undefined : "4 6"} />
                      {#if open}<path d={p.d} class="flow" stroke-width="4.5" stroke-linecap="round" />{/if}
                    </g>
                  {/each}
                </svg>
              {/key}
            {/if}
            {#each apps as a (a)}
              {@const star = map?.stars[a]}
              {@const p = o.places[a]}
              {#if star}
                {@const R = star.r + 2}
                <a href={linksHref(a)} class="planet star" class:dim={hot && !beside.has(a)} style="transform:translate({star.x + (width - step) / 2}px,{star.y}px)" aria-label="Bring {a} to the centre" data-node={a} data-ring="star" title={a}
                  onpointerenter={() => (hot = a)} onpointerleave={() => (hot = "")} onfocus={() => (hot = a)} onblur={() => (hot = "")}>
                  <svg class="wheel" width={R * 2} height={R * 2} viewBox="{-R} {-R} {R * 2} {R * 2}" aria-hidden="true">
                    <path d={outline(a, star.r, star.r > 20 ? 18 : 14, 2.5)} class="gear" class:main={a === me} stroke-dasharray={real.has(a) ? undefined : "3 2"} />
                    {#if a === me}<circle r={star.r - 5} class="face" />{/if}
                  </svg>
                  <span class="label">{@render icon(a, `${star.r > 16 ? "size-4" : "size-3.5"} ${a === me ? "text-brass" : "text-muted-foreground"}`)}</span>
                  <span class="absolute left-1/2 -translate-x-1/2 truncate text-center rounded bg-card/90 px-1 {few || a === me ? 'font-semibold' : ''} {few ? '' : 'text-[12px]'}" style="top:{star.r + 3}px;max-width:{map?.name}px">{a}</span>
                </a>
              {:else if p && !whole}
                {@const centre = p.ring === "centre"}
                {@const R = p.r}
                <a href={linksHref(a)} class="planet group" style="transform:translate({p.x}px,{p.y}px)" aria-current={centre ? "true" : undefined} aria-label={centre ? `${a}, in the centre` : `Bring ${a} to the centre`} data-node={a} data-ring={p.ring} title={a}>
                  {#if p.ring === "far"}
                    <svg class="wheel" width="20" height="20" viewBox="-10 -10 20 20" aria-hidden="true"><circle r="6.5" class="gear" /></svg>
                  {:else}
                    <svg class="wheel" width={R * 2 + 4} height={R * 2 + 4} viewBox="{-R - 2} {-R - 2} {R * 2 + 4} {R * 2 + 4}" aria-hidden="true">
                      <g class="cog" style="transform:rotate({turns * (centre ? 48 : -90)}deg)"><path d={outline(a, R, centre ? 28 : 16, centre ? 4 : 3)} class="gear {centre ? 'main' : ''}" stroke-dasharray={real.has(a) ? undefined : "3 2"} /></g>
                      {#if centre}<circle r={R - 9} class="face" />{/if}
                    </svg>
                    <span class="label grid place-items-center">
                      {#if centre}
                        <span class="flex flex-col items-center w-[84px]">{@render icon(a, "size-5 text-brass")}<span class="font-slab text-[15px] font-bold mt-0.5 truncate max-w-full">{toRef(a).app}</span><span class="text-[11px] text-muted-foreground truncate max-w-full">{toRef(a).environment ?? "database"}</span></span>
                      {:else}{@render icon(a, "size-5 text-muted-foreground")}{/if}
                    </span>
                  {/if}
                  {#if !centre}
                    <span
                      class="absolute left-1/2 -translate-x-1/2 truncate text-center rounded bg-card/90 px-1 {p.ring === 'far' ? 'text-[12px] text-muted-foreground' : width < NARROW ? 'text-[12px] font-semibold' : 'font-semibold'}"
                      style="{p.name === 'above' ? 'bottom' : 'top'}:{p.r + 4}px;max-width:{p.ring === 'far' ? 124 : width < NARROW ? Math.min(104, width / 3 - 4) : 190}px">{a}</span>
                  {/if}
                </a>
              {/if}
            {/each}
            {#each lines as l (l.tie.key)}
              {#if few || !l.open}
                {@const Sign = icons[l.tie.level]}
                <a in:fade|global={arrive} href={linksHref(l.tie.to)} onclick={() => (picked = l.tie.key)} class="valve absolute grid place-items-center size-7 rounded-full" class:dim={hot && l.tie.from !== hot && l.tie.to !== hot} style="left:{l.x + (width - step) / 2 - 14}px;top:{l.y - 14}px" aria-label="{l.tie.from} opens {l.tie.to}: {l.tie.word}" title="{l.tie.from} opens {l.tie.to}: {l.tie.word}" data-sign={l.tie.key} data-level={l.tie.level}>
                  <span class="jewel small {color[l.tie.level]}"><Sign class="size-3" aria-hidden="true" /></span>
                </a>
              {/if}
            {/each}
            {#if !whole}
              {#key me}
                {#each o.paths as { tie: t, x, y } (t.key)}
                  {@const Sign = icons[t.level]}
                  <button in:fade|global={arrive} class="valve absolute grid place-items-center size-10 rounded-full {t.key === sel?.key ? 'on' : ''}" style="left:{x - 20}px;top:{y - 20}px" aria-label="{t.from} opens {t.to}: {t.word}" aria-pressed={t.key === sel?.key} title={t.word} data-link={t.key} data-level={t.level} onclick={() => (picked = t.key)}>
                    <span class="jewel {color[t.level]}"><Sign class="size-3.5" aria-hidden="true" /></span>
                  </button>
                {/each}
              {/key}
            {/if}
          </div>
        {/if}
      </div>
    </div>

    {#if whole}
      <div class="border-t px-5 sm:px-6 py-3.5 flex flex-wrap items-center gap-x-5 gap-y-2 text-[13px]" data-testid="links-key">
        <p class="text-muted-foreground grow">Pick an app or a database to put it in the centre, or a sign to see that link. Arrows point to what an app opens.</p>
        {#each [["ok", "Allowed"], ["warn", "Pending"], ["bad", "Revoked"], ["none", "Allowed ahead of use"]] as const as [level, word]}
          {#if all.some((t) => t.level === level)}{@const Sign = icons[level]}<span class="flex items-center gap-1.5 {color[level]}"><Sign class="size-3.5" aria-hidden="true" />{word}</span>{/if}
        {/each}
      </div>
    {:else}
      <div class="border-t min-h-[76px] px-5 sm:px-6 py-3.5 flex flex-wrap items-center gap-x-6 gap-y-3 text-sm" data-testid="link-bar" aria-live="polite">
        {#if sel}
          <div class="min-w-0 grow">
            <p class="flex flex-wrap items-center gap-x-2 font-semibold break-words">{@render name(sel.from)}<ArrowRight class="size-4 shrink-0 text-muted-foreground" aria-label="opens" />{@render name(sel.to)}</p>
            <p class="text-[12px] text-muted-foreground mt-0.5 break-words">{#if sel.db}<span class="font-mono">{sel.db.database}.internal</span>, with the secret <span class="font-mono">{sel.db.secret}</span>{:else}<span class="font-mono">{serviceName(provider(sel))}</span>{sel.ports ? `, ${sel.ports}` : ""}{/if}</p>
          </div>
          <div class="min-w-0">
            <p class="font-medium {color[sel.level]}" data-testid="link-state">{sel.word}</p>
            {#if sel.note}<p class="text-[12px] text-muted-foreground mt-0.5">{sel.note}</p>{/if}
          </div>
          {#if sel.db}
            <Button size="sm" variant={waits(sel) ? "secondary" : "outline"} href="{pageHref(sel.to)}/overview/link/{sel.from}">{waits(sel) ? "Review" : "Open the link"}</Button>
          {:else if canDecide(sel)}
            {@const t = sel}
            <LinkActions link={t.link} decision={t.link ? undefined : t.decision} onchange={() => { picked = t.key; first = me; onchange(); }} />
          {:else}
            <p class="text-[12px] text-muted-foreground" data-testid="links-readonly">Changing it takes deploy access to {sel.to}.</p>
          {/if}
        {:else}
          <p class="text-muted-foreground">Pick the sign on a line to see that link or change it, or an app or database to bring it to the centre.</p>
        {/if}
      </div>
      {#if o.more.length}
        <div class="border-t px-5 sm:px-6 py-3 flex flex-wrap items-center gap-1.5 text-[12px]" data-testid="more">
          <span class="text-muted-foreground mr-1">Further out</span>
          {#each o.more as a (a)}<a href={linksHref(a)} class="rounded-full border border-dashed bg-background px-2.5 py-0.5 text-muted-foreground hover:text-foreground hover:border-brass max-w-full truncate" data-node={a}>{a}</a>{/each}
        </div>
      {/if}
    {/if}
  </div>
  <p class="mt-3 text-[13px] text-muted-foreground">
    Moving lines are open, dashed ones are closed; they don't measure traffic. A change here applies in seconds, with no deploy; a database's links change on its own page.
  </p>
{/if}

{#snippet icon(a: string, c: string)}
  {#if isDatabase(a)}<Database class="shrink-0 {c}" aria-hidden="true" data-kind="managed-database" />{:else}<AppIcon app={a} class={c} />{/if}
{/snippet}

{#snippet name(a: string)}
  {#if real.has(a)}<a href={pageHref(a)} class="hover:text-link hover:underline">{a}</a>{:else}<span>{a}</span>{/if}
{/snippet}

<style>
  .planet { position: absolute; left: 0; top: 0; width: 0; height: 0; transition: transform 600ms cubic-bezier(0.3, 0.9, 0.3, 1); }
  .wheel, .label { position: absolute; left: 0; top: 0; transform: translate(-50%, -50%); overflow: visible; }
  .label { width: max-content; }
  /* Matte: brass mixed into the plate, so it follows light and dark */
  .gear { fill: rgb(var(--card)); stroke: color-mix(in srgb, rgb(var(--muted-foreground)) 48%, rgb(var(--card))); stroke-width: 1.1; transition: stroke 150ms; }
  .gear.main { fill: color-mix(in srgb, rgb(var(--brass)) 14%, rgb(var(--card))); stroke: rgb(var(--brass)); stroke-width: 1.3; }
  .planet:hover .gear { stroke: rgb(var(--brass)); }
  .face { fill: rgb(var(--card)); stroke: color-mix(in srgb, rgb(var(--brass)) 45%, rgb(var(--card))); stroke-width: 1; }
  .dust { fill: rgb(var(--brass)); fill-opacity: 0.38; }
  .track { stroke: rgb(var(--brass)); }
  .cog { transition: transform 800ms cubic-bezier(0.3, 0.9, 0.3, 1); }
  .planet:focus-visible { outline: none; }
  .planet:focus-visible .gear { stroke: rgb(var(--brass)); stroke-width: 2.5; }
  /* A finger's worth of room around a small disc */
  .star::before { content: ""; position: absolute; left: -20px; top: -20px; width: 40px; height: 40px; }
  .star { transition: transform 600ms cubic-bezier(0.3, 0.9, 0.3, 1), opacity 150ms; }
  .star.dim, .valve.dim { opacity: 0.3; }
  .corner { display: inline-flex; align-items: center; gap: 5px; flex-shrink: 0; margin: -3px -4px 0 0; padding: 3px 8px; border-radius: 6px; border: 1px solid rgb(var(--border)); font-size: 12px; }
  .corner:hover { color: rgb(var(--foreground)); border-color: rgb(var(--brass)); }
  .stage { transition: height 320ms ease; }

  .line { stroke: currentColor; stroke-opacity: 0.55; }
  .line.on { stroke-opacity: 1; }
  .flow { stroke: currentColor; stroke-dasharray: 0.1 47.9; animation: flow 4s linear infinite; }
  @keyframes flow { from { stroke-dashoffset: 48; } to { stroke-dashoffset: 0; } }

  .jewel { position: relative; display: grid; place-items: center; width: 24px; height: 24px; border-radius: 99px; border: 1.5px solid currentColor; background: rgb(var(--card)); }
  .jewel.small { width: 20px; height: 20px; }
  .valve:hover .jewel { box-shadow: 0 0 0 3px rgb(var(--brass) / 0.25); }
  .valve.on .jewel { box-shadow: 0 0 0 2px rgb(var(--card)), 0 0 0 3.5px rgb(var(--brass)); }
  @media (prefers-reduced-motion: reduce) {
    .planet, .star, .stage, .cog { transition: none; }
    .flow { animation: none; }
  }
</style>
