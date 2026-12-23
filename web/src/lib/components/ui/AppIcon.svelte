<script lang="ts">
  // An app's icon, for what it runs (see $lib/appKind): give the app, as
  // "shop/production" or "shop", or an image and maybe its service's name.
  import { appImages, appKind, containerKind, imagesOf, type Kind } from "$lib/appKind";
  import {
    Activity, Bell, Bot, Box, Braces, Cable, ChartColumn, Clapperboard, Cog, CreditCard, Database, DatabaseBackup, DatabaseZap, Download, FolderOpen,
    Gamepad2, GitFork, Globe, Hammer, House, Image, KeyRound, Mail, MessagesSquare, Newspaper, NotebookText, Route, Search, Store, Workflow,
  } from "lucide-svelte";

  let { app = "", image, service, class: c = "size-4" }: { app?: string; image?: string; service?: string; class?: string } = $props();

  const icons: Record<Kind, typeof Box> = {
    app: Box, backup: DatabaseBackup, monitoring: Activity, analytics: ChartColumn, database: Database, cache: DatabaseZap, queue: Cable, search: Search, storage: FolderOpen,
    proxy: Route, auth: KeyRound, mail: Mail, chat: MessagesSquare, automation: Workflow, git: GitFork, build: Hammer, docs: NotebookText, blog: Newspaper, media: Clapperboard,
    photos: Image, downloads: Download, ai: Bot, home: House, games: Gamepad2, money: CreditCard, shop: Store, alerts: Bell, code: Braces, worker: Cog, site: Globe,
  };
  let kind = $derived(image !== undefined && !app ? containerKind(image, service) : appKind(app.split("/")[0], image ?? imagesOf($appImages, app)));
  let Icon = $derived(icons[kind]);
</script>

<Icon class="shrink-0 {c}" aria-hidden="true" data-kind={kind} />
