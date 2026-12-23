import type { AlertChannel, AlertChannelInput, AlertDelivery, AlertSeverity, ChannelFormat, Heartbeat, MailSecurity } from "$lib/api";

// What a channel sends: a webhook's format, or email
export type SendTo = ChannelFormat | "email";

export const FORMATS: { id: ChannelFormat; label: string; url: string; hint: string }[] = [
  { id: "json", label: "Webhook", url: "https://alerts.example.com/hook", hint: "Docktrine's own JSON, signed, for your own receiver." },
  { id: "discord", label: "Discord", url: "https://discord.com/api/webhooks/…", hint: "In Discord: the channel's settings, Integrations, Webhooks, Copy Webhook URL." },
  { id: "slack", label: "Slack", url: "https://hooks.slack.com/services/…", hint: "An incoming webhook's URL. Mattermost and Rocket.Chat take the same messages." },
  { id: "ntfy", label: "ntfy", url: "https://ntfy.sh/your-topic", hint: "A topic's address. On a public server, anyone who guesses the topic can read it." },
];

export const SEND_TO: { id: SendTo; label: string }[] = [...FORMATS.map(({ id, label }) => ({ id, label })), { id: "email", label: "Email" }];

const sendTo = (c: Pick<AlertChannel, "type" | "settings">): SendTo => (c.type === "email" ? "email" : (c.settings.format ?? "json"));

export const channelLabel = (c: Pick<AlertChannel, "type" | "settings">): string => SEND_TO.find((x) => x.id === sendTo(c))?.label ?? sendTo(c);

// Where it sends: the addresses, or the url's server
export const channelTarget = (c: Pick<AlertChannel, "type" | "settings">): string => (c.type === "email" ? c.settings.to : c.settings.host) ?? "";

export const SECURITIES: { id: MailSecurity; label: string; port: string; hint: string }[] = [
  { id: "starttls", label: "STARTTLS", port: "587", hint: "Encrypted, and never sent without. What most mail services take on port 587." },
  { id: "tls", label: "TLS", port: "465", hint: "Encrypted from the start, usually on port 465." },
  { id: "none", label: "None", port: "25", hint: "Not encrypted: only for a relay on your own network. No username or password." },
];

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
  format: SendTo;
  url: string;
  token: string;
  removeToken: boolean;
  to: string;
  from: string;
  host: string;
  // Empty: the usual one for the security
  port: string;
  security: MailSecurity;
  username: string;
  password: string;
  severity: AlertSeverity;
  // All kinds, or the ones picked
  all: boolean;
  kinds: string[];
}

export const emptyForm = (c?: AlertChannel): ChannelForm => ({
  name: c?.name ?? "",
  format: c ? sendTo(c) : "discord",
  url: "",
  token: "",
  removeToken: false,
  to: c?.settings.to ?? "",
  from: c?.settings.from ?? "",
  host: (c?.type === "email" && c.settings.host) || "",
  port: c?.settings.port ?? "",
  security: c?.settings.security ?? "starttls",
  username: c?.settings.username ?? "",
  password: "",
  severity: c?.min_severity ?? "info",
  all: !c?.kinds.length,
  kinds: [...(c?.kinds ?? [])],
});

const usualPort = (s: MailSecurity) => SECURITIES.find((x) => x.id === s)!.port;

// Whether the saved password can stay: it isn't sent to another server
export function keepsPassword(f: ChannelForm, c?: AlertChannel): boolean {
  return !!c?.secrets_set.includes("password") && f.host.trim().toLowerCase() === c.settings.host?.toLowerCase()
    && (f.port.trim() || usualPort(f.security)) === c.settings.port;
}

function emailError(f: ChannelForm, channel?: AlertChannel): string | null {
  if (!f.to.trim()) return "Who should it write to?";
  if (!f.from.trim()) return "Give the address messages come from.";
  if (!f.host.trim()) return "Give the mail server, like smtp.example.com.";
  if (f.port.trim() && !/^\d+$/.test(f.port.trim())) return "The port is a number.";
  if (f.security === "none") return null;
  if (f.password && !f.username.trim()) return "The password needs a username.";
  if (f.username.trim() && !f.password && !keepsPassword(f, channel))
    return channel?.secrets_set.includes("password") ? "That's another mail server or port: give the password again." : "The username needs a password.";
  return null;
}

// Why a form can't be saved yet; editing keeps the url and password when
// they're left empty
export function formError(f: ChannelForm, channel?: AlertChannel): string | null {
  const editing = !!channel;
  if (!f.name.trim()) return "Give the channel a name.";
  if (f.format === "email") {
    const problem = emailError(f, channel);
    if (problem) return problem;
  } else if (!editing && !f.url.trim()) return "The URL is where messages are posted.";
  if (f.format !== "email" && f.url.trim() && !/^https?:\/\/[^\s/]+/i.test(f.url.trim())) return "The URL starts with https:// or http://.";
  if (!f.all && !f.kinds.length) return "Pick at least one kind of alert, or send them all.";
  return null;
}

// What to send: for a new channel all of it, for an edit the secrets only
// when they were typed
export function toInput(f: ChannelForm, editing: boolean): AlertChannelInput {
  const secrets: Record<string, string> = {};
  const common: AlertChannelInput = { name: f.name.trim(), kinds: f.all ? [] : f.kinds, min_severity: f.severity };
  if (f.format === "email") {
    const signIn = f.security !== "none" && !!f.username.trim();
    const settings = { to: f.to.trim(), from: f.from.trim(), host: f.host.trim(), port: f.port.trim() || usualPort(f.security), security: f.security, username: signIn ? f.username.trim() : "" };
    const input: AlertChannelInput = { ...common, settings };
    if (signIn && f.password) input.secrets = { password: f.password };
    return editing ? input : { ...input, type: "email" };
  }
  if (f.url.trim()) secrets.url = f.url.trim();
  if (f.format === "ntfy") {
    if (f.token.trim()) secrets.token = f.token.trim();
    else if (f.removeToken) secrets.token = "";
  }
  const input = common;
  if (Object.keys(secrets).length) input.secrets = secrets;
  return editing ? input : { ...input, type: "webhook", settings: { format: f.format } };
}

export type HeartbeatState = "off" | "failing" | "retrying" | "working" | "new";

export function heartbeatState(h: Heartbeat): HeartbeatState {
  if (!h.on) return "off";
  if (h.failing) return "failing";
  if (h.failures) return "retrying";
  return h.last_success ? "working" : "new";
}

export const everyText = (minutes: number): string =>
  minutes === 1 ? "every minute" : minutes % 60 ? `every ${minutes} minutes` : minutes === 60 ? "every hour" : `every ${minutes / 60} hours`;

// Why the heartbeat's form can't be saved yet
export function heartbeatError(url: string, every: number | null | undefined, on: boolean): string | null {
  if (!on && !url.trim()) return "Give the URL to ping.";
  if (url.trim() && !/^https?:\/\/[^\s/]+/i.test(url.trim())) return "The URL starts with https:// or http://.";
  if (!every || !Number.isInteger(every) || every < 1 || every > 1440) return "Ping every 1 to 1440 minutes.";
  return null;
}
