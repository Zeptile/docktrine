// What an app is, from the images it runs, or else from its name: a database,
// a wiki, a mail server. Only picks an icon (ui/AppIcon.svelte), so a wrong
// guess is harmless. A stack is what its own app is, not its database.
import { writable } from "svelte/store";
import type { AppSummary } from "./api";

// In order: the first that matches wins, so "postgres-exporter" is monitoring
// and "shop-web" a shop
const WORDS = {
  backup: "backup backups restic borg borgmatic duplicati kopia velero pgbackrest",
  monitoring: "exporter prometheus grafana loki promtail tempo alertmanager kuma cadvisor netdata zabbix nagios jaeger otel opentelemetry telegraf glitchtip sentry signoz healthchecks gatus beszel dozzle status monitor monitoring uptime metrics",
  analytics: "umami plausible matomo posthog metabase superset redash ackee goatcounter analytics stats dashboard reports",
  database: "postgres postgresql postgis pgvector timescaledb timescale mysql mariadb percona mongo mongodb clickhouse cockroach cockroachdb cassandra scylla couchdb couchbase influxdb neo4j mssql sqlserver surrealdb rethinkdb questdb victoria-metrics qdrant weaviate milvus chroma supabase pocketbase pgbouncer pgadmin pgadmin4 adminer phpmyadmin cloudbeaver db database sqlite edgedb ferretdb arangodb dgraph",
  cache: "redis valkey keydb dragonfly dragonflydb memcached varnish cache",
  queue: "rabbitmq kafka redpanda nats mosquitto emqx activemq pulsar zookeeper nsq beanstalkd mqtt queue broker",
  search: "elasticsearch opensearch meilisearch typesense solr kibana searxng searx zinc sonic search",
  storage: "minio seaweedfs garage nextcloud owncloud seafile syncthing filebrowser rustfs s3 ftp sftp samba files drive storage uploads",
  proxy: "nginx traefik caddy haproxy envoy httpd apache openresty kong cloudflared proxy gateway ingress",
  auth: "keycloak authentik authelia zitadel dex vault vaultwarden bitwarden infisical openldap lldap casdoor logto kanidm auth sso login passwords secrets oauth2 identity",
  mail: "mailserver mailcow postal mailpit mailhog roundcube listmonk stalwart postfix dovecot maddy mailu smtp mail email newsletter",
  chat: "mattermost rocketchat rocket synapse matrix element zulip chatwoot discourse mumble teamspeak jitsi chat forum support messages",
  automation: "n8n airflow node-red nodered windmill temporal activepieces huginn kestra automatisch workflow workflows automation",
  git: "gitea forgejo gitlab gogs gitness onedev git",
  build: "jenkins drone woodpecker runner buildkit sonarqube nexus harbor registry verdaccio ci",
  docs: "wiki wikijs bookstack outline docmost hedgedoc joplin memos trilium trilium-notes silverbullet docs documentation notes notebook paperless paperless-ngx",
  blog: "ghost wordpress strapi directus drupal joomla writefreely freshrss miniflux wallabag blog cms news rss",
  media: "jellyfin plex emby navidrome sonarr radarr lidarr bazarr prowlarr jellyseerr overseerr tautulli audiobookshelf kavita komga peertube media video videos music movies",
  photos: "immich photoprism piwigo lychee photos images gallery imgproxy thumbor",
  downloads: "qbittorrent transmission deluge sabnzbd nzbget metube downloads",
  ai: "ollama open-webui litellm vllm localai langfuse flowise dify comfyui whisper librechat anythingllm ai llm bot",
  home: "home-assistant homeassistant homebridge zigbee2mqtt esphome frigate homarr homepage",
  games: "minecraft minecraft-server valheim factorio terraria palworld game games",
  money: "stripe invoiceninja firefly firefly-iii actual-server killbill billing invoices payments checkout accounting finance budget",
  shop: "medusa saleor prestashop magento vendure woocommerce shop store shopping",
  alerts: "ntfy gotify apprise notifications alerts",
  code: "api backend graphql code-server server",
  worker: "worker workers cron scheduler jobs",
  site: "web www website site landing frontend app-web portfolio hello-world whoami",
};
export type Kind = keyof typeof WORDS | "app";

// What comes with an app rather than being it
const PART = new Set<Kind>(["database", "cache", "queue", "search", "proxy", "backup"]);
// True of any app, so its name says more
const VAGUE = new Set<Kind>(["code", "worker", "site"]);

const kinds = Object.entries(WORDS).map(([kind, words]) => [kind as Kind, words.split(" ").map((w) => `-${w}-`)] as const);

function match(text: string): Kind | undefined {
  const parts = text.toLowerCase().split(/[^a-z0-9]+/).filter(Boolean);
  // "postgres16" is postgres too
  const tries = [parts, parts.map((p) => p.replace(/(?<=[a-z]{3})\d+$/, ""))].map((p) => `-${p.join("-")}-`);
  return kinds.find(([, words]) => words.some((w) => tries.some((t) => t.includes(w))))?.[0];
}

// An image's name, then its owner's; never its registry's or tag
export function imageKind(image: string): Kind | undefined {
  const path = image.trim().replace(/@.*$/, "").replace(/:[^/:]*$/, "").split("/");
  if (path.length > 1 && /[.:]|^localhost$/.test(path[0])) path.shift();
  const name = path.pop() ?? "";
  return match(name) ?? (path.length ? match(path[path.length - 1]) : undefined);
}

// One container
export const containerKind = (image: string, service = ""): Kind => imageKind(image) ?? match(service) ?? "app";

// A whole environment; images is a deployment's, separated by commas
export function appKind(app: string, images = ""): Kind {
  const each = images.split(",").filter((i) => i.trim()).map(imageKind);
  const own = each.find((k) => k && !PART.has(k) && !VAGUE.has(k));
  if (own) return own;
  if (each.length && each.every((k) => k && PART.has(k))) return each[0]!;
  const named = match(app);
  return (named && !VAGUE.has(named) ? named : undefined) ?? each.find((k) => k && VAGUE.has(k)) ?? named ?? "app";
}

// What each environment runs, "<app>/<environment>" to its images: api.apps.list
// fills it, and the sidebar asks for that on every page
export const appImages = writable<Record<string, string>>({});
export function learn(all: AppSummary[]): AppSummary[] {
  appImages.set(Object.fromEntries(all.map((a) => [`${a.environment.app}/${a.environment.name}`, (a.current_deployment ?? a.latest_deployment)?.image ?? ""])));
  return all;
}
// For an app without its environment, any of them will do
export const imagesOf = (all: Record<string, string>, app: string) =>
  all[app] ?? (app.includes("/") ? "" : (all[`${app}/production`] || Object.entries(all).find(([k, v]) => v && k.startsWith(`${app}/`))?.[1] || ""));
