import type { AlertChannel, AlertChannelInput, AlertDelivery, AlertSeverity, ChannelFormat } from "$lib/api";

export const FORMATS: { id: ChannelFormat; label: string; url: string; hint: string }[] = [
  { id: "json", label: "Webhook", url: "https://alerts.example.com/hook", hint: "Docktrine's own JSON, signed, for your own receiver." },
  { id: "discord", label: "Discord", url: "https://discord.com/api/webhooks/…", hint: "In Discord: the channel's settings, Integrations, Webhooks, Copy Webhook URL." },
  { id: "slack", label: "Slack", url: "https://hooks.slack.com/services/…", hint: "An incoming webhook's URL. Mattermost and Rocket.Chat take the same messages." },
  { id: "ntfy", label: "ntfy", url: "https://ntfy.sh/your-topic", hint: "A topic's address. On a public server, anyone who guesses the topic can read it." },
];

export const formatLabel = (f: ChannelFormat): string => FORMATS.find((x) => x.id === f)?.label ?? f;

export const SEVERITIES: { id: AlertSeverity; label: string; hint: string }[] = [
  { id: "info", label: "Everything", hint: "Also things that happened once" },
  { id: "warning", label: "Warnings", hint: "Warnings and critical alerts" },
  { id: "critical", label: "Critical", hint: "Critical alerts only" },
];

// What a channel is told about, in a few words
export function filterText(c: Pick<AlertChannel, "kinds" | "min_severity">): string {
  const what = { info: "Everything", warning: "Warnings and critical", critical: "Critical only" }[c.min_severity];
  if (!c.kinds.length) return what;
  const kinds = c.kinds.length > 2 ? `${c.kinds.length} kinds` : c.kinds.join(", ");
  return c.min_severity === "info" ? kinds : `${what}: ${kinds}`;
}

export type ChannelState = "off" | "failing" | "retrying" | "working" | "new";

export function channelState(c: Pick<AlertChannel, "enabled" | "failing" | "last_delivery">): ChannelState {
  if (!c.enabled) return "off";
  if (c.failing) return "failing";
  const d = c.last_delivery;
  if (!d) return "new";
  if (d.status === "sent") return "working";
  if (d.status === "failed") return "failing";
  return d.status === "pending" && d.failures ? "retrying" : "new";
}

export const deliveryLabel = (d: AlertDelivery): string =>
  ({ sent: "Sent", failed: d.kind === "test" ? "Failed" : "Given up on", cancelled: "Cancelled", pending: d.failures ? "Retrying" : "Sending" })[d.status];

// How a message is doing: "Retrying · 2 attempts · next in 4m"
export function deliveryText(d: AlertDelivery, now = Date.now()): string {
  const parts = [deliveryLabel(d)];
  if (d.attempts > 1) parts.push(`${d.attempts} attempts`);
  if (d.status === "pending" && d.failures) {
    const minutes = Math.round((new Date(d.next_attempt).getTime() - now) / 60_000);
    parts.push(minutes < 1 ? "next in under a minute" : `next in ${minutes}m`);
  }
  return parts.join(" · ");
}

export interface ChannelForm {
  name: string;
  format: ChannelFormat;
  url: string;
  token: string;
  removeToken: boolean;
  severity: AlertSeverity;
  // All kinds, or the ones picked
  all: boolean;
  kinds: string[];
}

export const emptyForm = (c?: AlertChannel): ChannelForm => ({
  name: c?.name ?? "",
  format: c?.settings.format ?? "discord",
  url: "",
  token: "",
  removeToken: false,
  severity: c?.min_severity ?? "info",
  all: !c?.kinds.length,
  kinds: [...(c?.kinds ?? [])],
});

// Why a form can't be saved yet; editing keeps the url when it's left empty
export function formError(f: ChannelForm, editing: boolean): string | null {
  if (!f.name.trim()) return "Give the channel a name.";
  if (!editing && !f.url.trim()) return "The URL is where messages are posted.";
  if (f.url.trim() && !/^https?:\/\/[^\s/]+/i.test(f.url.trim())) return "The URL starts with https:// or http://.";
  if (!f.all && !f.kinds.length) return "Pick at least one kind of alert, or send them all.";
  return null;
}

// What to send: for a new channel all of it, for an edit the secrets only
// when they were typed
export function toInput(f: ChannelForm, editing: boolean): AlertChannelInput {
  const secrets: Record<string, string> = {};
  if (f.url.trim()) secrets.url = f.url.trim();
  if (f.format === "ntfy") {
    if (f.token.trim()) secrets.token = f.token.trim();
    else if (f.removeToken) secrets.token = "";
  }
  const input: AlertChannelInput = { name: f.name.trim(), kinds: f.all ? [] : f.kinds, min_severity: f.severity };
  if (Object.keys(secrets).length) input.secrets = secrets;
  return editing ? input : { ...input, type: "webhook", settings: { format: f.format } };
}
