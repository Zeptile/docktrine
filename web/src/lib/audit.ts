// How audit log entries read: "dan deployed shop/production"
import type { AuditEvent } from "./api";

const verbs: Record<string, string> = {
  "auth.login": "signed in",
  "auth.login_failed": "failed to sign in",
  "auth.login_blocked": "was blocked from signing in (too many attempts)",
  "auth.code_asked": "was asked for a code",
  "auth.confirm": "confirmed it's them",
  "auth.confirm_asked": "was asked to confirm it's them",
  "auth.approval_asked": "asked for approval with an API key",
  "auth.confirm_failed": "failed to confirm it's them",
  "auth.enrol_asked": "was asked to set up a second factor",
  "auth.enrol": "failed to set up a second factor to sign in",
  "auth.logout": "signed out",
  "auth.view_as": "viewed Docktrine as",
  "auth.invite_accept": "accepted their invite",
  "auth.key_invalid": "used an invalid API key",
  "auth.key_expired": "was refused: expired API key",
  "auth.key_address": "was refused: API key used from another address",
  "auth.suspended_refused": "was refused: suspended",
  "account.update": "changed their name",
  "account.password_change": "changed their password",
  "account.totp_start": "started setting up authenticator codes",
  "account.totp_on": "turned on authenticator codes",
  "account.totp_off": "turned off authenticator codes",
  "account.passkey_start": "started adding a passkey",
  "account.passkey_add": "added a passkey",
  "account.passkey_remove": "removed a passkey",
  "account.recovery_codes": "made new recovery codes",
  "user.invite": "invited",
  "user.admin_invite": "made an admin invite for",
  "user.update": "renamed",
  "user.settings": "changed how everyone signs in",
  "user.delete": "removed",
  "user.reset_password": "reset the password of",
  "user.reset_factors": "removed the second factor of",
  "user.suspend": "suspended",
  "user.reinstate": "reinstated",
  "grant.add": "granted access to",
  "grant.remove": "took access from",
  "team.create": "created",
  "team.update": "changed",
  "team.delete": "deleted",
  "team.member_add": "added a member to",
  "team.member_remove": "removed a member from",
  "role.create": "created",
  "role.update": "changed",
  "role.delete": "deleted",
  "key.create": "created an API key",
  "key.rename": "renamed",
  "key.update": "changed the API key",
  "key.settings": "changed how long new API keys last",
  "key.revoke": "revoked",
  "approval.approve": "approved a request of",
  "approval.deny": "denied a request of",
  "env.deploy": "deployed",
  "env.rollback": "rolled back",
  "env.update": "updated",
  "env.update_check": "checked for updates to",
  "env.hold": "changed the deploy hold of",
  "env.risk_accept": "accepted a vulnerability's risk in",
  "env.risk_revoke": "withdrew an accepted risk in",
  "env.destroy": "destroyed",
  "env.quarantine": "put in quarantine",
  "env.quarantine_lift": "lifted the quarantine of",
  "env.quarantine_node": "carried out the quarantine on a node of",
  "env.quarantine_end": "ended the quarantine of",
  "env.security_try": "tried a security profile on",
  "env.security_kept": "kept the security profile tried on",
  "env.security_put_back": "put back the security profile of",
  "env.security_failed": "couldn't put back the security profile of",
  "env.security_unsure": "left a security profile's try unfinished on",
  "env.below_minimum": "deployed, below its node's security minimum,",
  "env.scale": "changed the replicas of",
  "link.approve": "allowed a consumer to connect to",
  "link.revoke": "revoked a consumer's access to",
  "link.lift": "lifted a grant or revocation on",
  "secret.set": "set secrets of",
  "secret.delete": "deleted a secret of",
  "backup.create": "backed up",
  "backup.places": "changed where or when backups are taken of",
  "backup.restore": "restored a backup of",
  "backup.delete": "deleted a backup of",
  "database.create": "created",
  "database.start": "started",
  "database.stop": "stopped",
  "database.destroy": "destroyed",
  "database.snapshot": "took a snapshot of",
  "database.snapshot_settings": "changed the snapshots of",
  "database.s3_set": "set up S3 for the snapshots of",
  "database.s3_confirm": "confirmed the S3 encryption key of",
  "database.s3_test": "tested the S3 storage of",
  "database.s3_remove": "stopped sending to S3 the snapshots of",
  "database.link": "linked an app to",
  "database.unlink": "unlinked an app from",
  "database.rotate": "rotated an app's password in",
  "database.console_open": "opened a console in",
  "database.console_close": "closed a console in",
  "database.restart": "restarted",
  "database.upgrade": "upgraded",
  "database.upgrade_preflight": "checked an upgrade of",
  "database.replica_add": "added a replica of",
  "database.replica_preflight": "checked a node for a replica of",
  "database.replica_rebuild": "built again a replica of",
  "database.promote": "promoted a replica of",
  "database.promote_preflight": "checked a promotion of",
  "database.replica_remove": "removed a replica of",
  "database.alerts": "changed the alerts of",
  "database.settings": "changed the settings of",
  "database.settings_preflight": "checked new settings of",
  "database.inner_add": "added a PostgreSQL database to",
  "database.inner_drop": "deleted a PostgreSQL database in",
  "database.extensions": "changed the extensions in",
  "database.user_add": "added a user to",
  "database.user_password": "gave a user a new password in",
  "database.user_limit": "limited a user's connections to",
  "database.user_remove": "removed a user from",
  "database.restore": "restored",
  "database.restore_preflight": "checked a restore of",
  "database.restore_confirm": "kept the restored data of",
  "database.restore_undo": "went back from a restore of",
  "database.import": "copied a database into",
  "database.import_preflight": "checked an import into",
  "database.preflight": "checked whether a node can take a database",
  "container.start": "started",
  "container.stop": "stopped",
  "container.restart": "restarted",
  "container.create": "created a container",
  "shell.container_open": "opened a shell in",
  "shell.container_close": "closed a shell in",
  // Older releases could open a root shell on a node
  "shell.node_open": "opened a root shell on",
  "shell.node_close": "closed a root shell on",
  "server.create": "added a node",
  "server.update": "changed",
  "server.delete": "removed",
  "server.ingress_install": "installed the ingress on",
  "server.prune": "pruned images on",
  "server.labels": "changed the labels of",
  "server.isolation": "turned isolation on or off on",
  "server.host_ports": "closed or opened the node's own ports on",
  "server.container_accept": "accepted a container that reaches",
  "server.container_unaccept": "withdrew a container's acceptance on",
  "server.minimum": "changed the least security profile of",
  "server.join_create": "made an install command for a new node,",
  "server.join_revoke": "revoked an install command,",
  "server.join": "added a node,",
  "route.create": "created the route",
  "route.update": "changed the route",
  "route.delete": "deleted the route",
  "route.balancing": "changed the load balancing of",
  "route.firewall": "changed the firewall of",
  "route.firewall.exclude": "turned a firewall rule off on",
  "route.firewall.put_away": "put a firewall suggestion away on",
  "route.firewall.put_away_undo": "showed a firewall suggestion again on",
  "route.firewall.include": "turned a firewall rule back on for",
  "route.rate_limits": "changed the rate limits of",
  "route.move": "moved the hostname",
  "firewall.ban.add": "banned",
  "firewall.ban.lift": "lifted the ban of",
  "firewall.check": "checked requests against the firewall of",
  "firewall.candidate.skip": "skipped the patch candidate",
  "firewall.candidate.unskip": "put back the patch candidate",
  "firewall.patch.test": "tested the virtual patch",
  "firewall.patch.add": "added the local patch",
  "firewall.patch.set": "switched on or off the local patch",
  "firewall.patch.remove": "removed the local patch",
  "firewall.patch.promote": "took out of detect the virtual patch",
  "firewall.patch.hold": "held in detect the virtual patch",
  "firewall.patch.release": "released from detect the virtual patch",
  "firewall.scan": "asked for a scan of the registry's images",
  "lb.settings": "changed the load balancer's settings",
  "lb.patches.check": "looked for a newer virtual patch set",
  "lb.patches.apply": "applied the virtual patch set",
  "lb.revert": "reverted the load balancer to config",
  "lb.resume": "put the load balancer back on its current routes",
  "lb.import": "imported routes from NPM",
  "lb.certificate.upload": "uploaded the certificate",
  "lb.certificate.delete": "deleted a certificate,",
  "network.enable": "turned on the private network",
  "network.disable": "turned off the private network",
  "network.join": "moved onto the private network:",
  "network.leave": "moved off the private network:",
  "network.set": "changed the network settings of",
  "network.rotate": "rotated the network key of",
  "network.settings": "changed the private network's settings",
  "network.device.add": "added the device",
  "network.device.renew": "renewed the device",
  "network.device.remove": "removed the device",
  "registry.tag_delete": "deleted the image",
  "registry.gc": "freed unused space in the registry",
  "import.analyze": "looked at what to import from",
  "import.apply": "started an import,",
  "storage.destination_add": "added the destination",
  "storage.destination_update": "changed the destination",
  "storage.destination_check": "tried the destination",
  "storage.destination_remove": "removed the destination",
  "storage.backup_places": "changed where every app's backups go",
  "alert.channel_add": "added the alert channel",
  "alert.channel_update": "changed the alert channel",
  "alert.channel_remove": "removed the alert channel",
  "alert.channel_test": "sent a test message to the alert channel",
  "alert.heartbeat_set": "set the heartbeat",
  "alert.heartbeat_off": "turned the heartbeat off",
  "alert.heartbeat_ping": "pinged the heartbeat",
  "system.update_request": "asked for a Docktrine update",
  "launch.inspect_stack": "inspected a compose stack",
  "launch.preflight": "ran launch checks",
  "audit.export": "exported the audit log",
  "audit.verify": "verified the audit log",
  read: "read",
};

export const hasWording = (action: string) => action in verbs;

export function verb(action: string): string {
  return verbs[action] ?? action.replace(/[._]/g, " ");
}

// Categories, for the filter: each is the start of its actions' names
export const categoryGroups = [
  {
    label: "People and access",
    items: [
      { id: "auth.", label: "Sign-ins" },
      { id: "account.", label: "Own account" },
      { id: "approval.", label: "Approvals" },
      { id: "user.", label: "Users" },
      { id: "grant.", label: "Grants" },
      { id: "team.", label: "Teams" },
      { id: "role.", label: "Roles" },
      { id: "key.", label: "API keys" },
    ],
  },
  {
    label: "Apps",
    items: [
      { id: "env.", label: "Deploys" },
      { id: "launch.", label: "Launch checks" },
      { id: "link.", label: "Links" },
      { id: "secret.", label: "Secrets" },
      { id: "backup.", label: "Backups" },
      { id: "database.", label: "Databases" },
      { id: "container.", label: "Containers" },
      { id: "shell.", label: "Shells" },
      { id: "registry.", label: "Registry" },
    ],
  },
  {
    label: "Infrastructure",
    items: [
      { id: "server.", label: "Nodes" },
      { id: "route.", label: "Routes" },
      { id: "lb.", label: "Load balancer" },
      { id: "firewall.", label: "Firewall" },
      { id: "network.", label: "Private network" },
      { id: "storage.", label: "Storage" },
    ],
  },
  {
    label: "Docktrine",
    items: [
      { id: "alert.", label: "Alert channels" },
      { id: "import.", label: "Imports" },
      { id: "system.", label: "Updates" },
      { id: "audit.", label: "Audit log" },
      { id: "read", label: "Refused reads" },
    ],
  },
];

export const categories = categoryGroups.flatMap((g) => g.items);

// "env:shop/prod" -> "shop/prod"; "user:alex" -> "alex"
export function targetLabel(target: string): string {
  const i = target.indexOf(":");
  return i > 0 ? target.slice(i + 1) : target;
}

export function targetKind(target: string): string {
  const i = target.indexOf(":");
  return i > 0 ? target.slice(0, i) : "";
}

// A dry run: checked, and nothing changed
export const isDryRun = (e: AuditEvent) => e.detail?.dry_run === true;

// Changes to who may do what, where visitors and alerts are sent, and the
// network between the nodes. Kinds listed whole, so a new action in one counts
const sensitive = ["shell.node", "grant.", "role.", "route.", "lb.", "network.", "env.hold", "env.risk_", "env.quarantine", "link.", "server.isolation", "server.host_ports", "server.minimum", "server.container_accept", "env.below_minimum", "env.security_failed", "storage.destination_add", "storage.destination_update", "storage.destination_remove", "storage.backup_places", "alert.channel_add", "alert.channel_update", "alert.channel_remove", "alert.heartbeat_set", "alert.heartbeat_off", "account.totp_off", "account.passkey_remove", "user.reset_factors", "user.settings"];

// Security-relevant entries get a stronger mark in the log
export function isSensitive(e: AuditEvent): boolean {
  if (e.outcome !== "ok") return true;
  if (isDryRun(e)) return false;
  return sensitive.some((s) => e.action.startsWith(s)) || e.action === "user.suspend" || e.action === "user.admin_invite";
}

type Fields = Record<string, unknown>;
const isFields = (v: unknown): v is Fields => typeof v === "object" && v !== null && !Array.isArray(v);
const words = (key: string) => key.replace(/_/g, " ");

function short(v: unknown): string | undefined {
  if (v === undefined || v === null || v === "") return "none";
  if (typeof v === "boolean") return v ? "on" : "off";
  if (typeof v === "number") return String(v);
  if (typeof v === "string") return v.length > 40 ? undefined : v;
  // Lists of names, and a route's backends
  if (Array.isArray(v)) {
    if (!v.length) return "none";
    const parts = v.map((x) => (isFields(x) ? (typeof x.address === "string" ? x.address + (x.backup ? " (backup)" : "") : undefined) : String(x)));
    const text = parts.join(", ");
    return parts.includes(undefined) || text.length > 80 ? undefined : text;
  }
}

// What differs between two versions: "router: npm → lb", or just the
// field's name when its value is long
export function changes(before: Fields, after: Fields): string[] {
  const out: string[] = [];
  for (const key of new Set([...Object.keys(before), ...Object.keys(after)])) {
    if (["id", "created_at", "updated_at"].includes(key)) continue;
    const [a, b] = [before[key], after[key]];
    if (JSON.stringify(a) === JSON.stringify(b)) continue;
    const [from, to] = [short(a), short(b)];
    out.push(from !== undefined && to !== undefined && from !== to ? `${words(key)}: ${from} → ${to}` : `${words(key)} changed`);
  }
  return out;
}

export function detailText(e: AuditEvent): string[] {
  const d = e.detail ?? {};
  const out: string[] = [];
  if (isDryRun(e)) out.push("only checked, nothing changed");
  if (d.role && d.scope) out.push(`${d.role} ${d.scope === "*" ? "everywhere" : `on ${String(d.scope).replace(/^server:/, "node:")}`}`);
  if (Array.isArray(d.keys) && d.keys.length) out.push(`${e.action === "route.balancing" ? "settings" : "keys"}: ${d.keys.join(", ")}`);
  if (e.action.startsWith("auth.login") && d.second_step) out.push(d.recovery_code ? "with a recovery code" : "with a code from the authenticator app");
  if (typeof d.passkey === "string") out.push(e.action.startsWith("auth.") ? `with the passkey ${d.passkey}` : d.passkey);
  if (typeof d.enrolled === "string") out.push(`set up ${d.enrolled === "passkey" ? "a passkey" : d.enrolled}`);
  if (typeof d.second_factor_required === "boolean") out.push(d.second_factor_required ? "everyone needs a second factor" : "a second factor is optional");
  if (typeof d.for === "string") out.push(`${e.action === "auth.confirm_asked" ? "first, for" : "for"}: ${verb(d.for)}`);
  if (typeof d.approved_by === "string") out.push(`approved by ${d.approved_by}`);
  if (d.user) out.push(`member: ${d.user}`);
  // A live grant: its consumer, and what it had before and has now
  if (typeof d.consumer === "string") out.push(`consumer: ${d.consumer}`);
  if (typeof d.before === "string" && typeof d.after === "string") out.push(`${d.before} → ${d.after}`);
  if (e.action === "env.below_minimum") out.push(`on ${d.node}, whose minimum is ${d.minimum}: ${d.what}`);
  if (e.action.startsWith("env.security_") && typeof d.result === "string") out.push(d.result);
  if (e.action.startsWith("server.container_") && typeof d.container === "string") out.push(d.reaches ? `${d.container}, which ${d.reaches}` : d.container);
  if (d.reason) out.push(`reason: ${d.reason}`);
  if (Array.isArray(d.added) && d.added.length) out.push(`+ ${d.added.join(", ")}`);
  if (Array.isArray(d.removed) && d.removed.length) out.push(`− ${d.removed.join(", ")}`);
  if (d.renamed_to) out.push(`renamed to ${d.renamed_to}`);
  if (d.image) out.push(`image ${d.image}`);
  if (d.replicas) out.push(`${d.replicas} ${String(d.replicas) === "1" ? "replica" : "replicas"}`);
  if (isFields(d.before) && isFields(d.after)) {
    // route.balancing has its own list of settings above
    if (e.action !== "route.balancing") out.push(...changes(d.before, d.after));
  } else if (isFields(d.after) && short(d.after.backends)) {
    out.push(`to ${short(d.after.backends)}`);
  }
  if (e.action.startsWith("route.firewall.") && d.rule) out.push(`rule ${d.rule} ${d.path ? `under ${d.path}` : "on the whole route"}`);
  if (e.action === "route.move" && d.to) out.push(`to ${d.to === "lb" ? "the load balancer" : "NPM"}`);
  if (e.action === "lb.import" && typeof d.created === "number") out.push(`${d.created} ${d.created === 1 ? "route" : "routes"}`);
  if (Array.isArray(d.refused) && d.refused.length) out.push(`left out: ${d.refused.join(", ")}`);
  if (Array.isArray(d.domains) && d.domains.length) out.push(d.domains.join(", "));
  if (e.action.startsWith("network.") && d.address) out.push(`address ${d.address}`);
  if (typeof d.intermittent === "boolean") out.push(d.intermittent ? "may be offline at times" : "expected to stay online");
  if (e.action === "network.rotate" && d.result && d.result !== "rotated") out.push(`result: ${d.result}`);
  if (e.action.startsWith("key.")) {
    if (typeof d.expires === "string") out.push(`expires: ${d.expires}`);
    if (typeof d.allowed_addresses === "string") out.push(`works from: ${d.allowed_addresses}`);
    if (typeof d.unattended === "boolean") out.push(d.unattended ? "unattended" : "asks for approval");
    if (typeof d.expiry_days === "string") out.push(`days (0: no end) ${d.expiry_days}`);
  }
  if (e.action === "network.settings" && typeof d.device_expiry_days === "string") out.push(`device expiry (days) ${d.device_expiry_days}`);
  if (e.action === "server.join_create" && d.name) out.push(`for ${d.name}`);
  if (typeof d.freed_bytes === "number") out.push(`freed ${formatMB(d.freed_bytes)}`);
  if (typeof d.duration_seconds === "number") out.push(`for ${formatSeconds(d.duration_seconds)}`);
  if (e.action.startsWith("alert.channel_")) {
    if (isFields(d.settings) && d.settings.host) out.push(d.settings.format ? `${d.settings.format} to ${d.settings.host}` : `email to ${d.settings.to} through ${d.settings.host}`);
    if (d.enabled === false) out.push("turned off");
    if (Array.isArray(d.secrets_changed)) out.push(`new ${d.secrets_changed.join(", ")}`);
    if (d.result) out.push(`${d.result}`);
  }
  if (e.action.startsWith("alert.heartbeat_") && d.host) {
    out.push(`${d.host} every ${d.every_minutes} min`);
    if (Array.isArray(d.secrets_changed)) out.push("new url");
  }
  if (d.missing_permission) out.push(`lacked ${d.missing_permission}`);
  if (d.error) out.push(String(d.error));
  return out;
}

const formatMB = (n: number) => (n >= 1e9 ? `${(n / 1e9).toFixed(1)} GB` : `${(n / 1e6).toFixed(n < 1e7 ? 1 : 0)} MB`);

function formatSeconds(s: number): string {
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m ${s % 60}s`;
  return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
}
