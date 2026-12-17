// How audit log entries read: "dan deployed shop/production"
import type { AuditEvent } from "./api";

const verbs: Record<string, string> = {
  "auth.login": "signed in",
  "auth.login_failed": "failed to sign in",
  "auth.login_blocked": "was blocked from signing in (too many attempts)",
  "auth.logout": "signed out",
  "auth.invite_accept": "accepted their invite",
  "auth.key_invalid": "used an invalid API key",
  "auth.suspended_refused": "was refused: suspended",
  "account.update": "changed their name",
  "account.password_change": "changed their password",
  "user.invite": "invited",
  "user.admin_invite": "made an admin invite for",
  "user.update": "renamed",
  "user.delete": "removed",
  "user.reset_password": "reset the password of",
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
  "key.revoke": "revoked",
  "env.deploy": "deployed",
  "env.rollback": "rolled back",
  "env.update": "updated",
  "env.update_check": "checked for updates to",
  "env.destroy": "destroyed",
  "secret.set": "set secrets of",
  "secret.delete": "deleted a secret of",
  "backup.create": "backed up",
  "backup.restore": "restored a backup of",
  "backup.delete": "deleted a backup of",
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
  "launch.inspect_stack": "inspected a compose stack",
  "launch.preflight": "ran launch checks",
  "audit.export": "exported the audit log",
  "audit.verify": "verified the audit log",
  read: "read",
};

export function verb(action: string): string {
  return verbs[action] ?? action.replace(/[._]/g, " ");
}

// Categories, for the filter
export const categories = [
  { id: "auth.", label: "Sign-ins" },
  { id: "user.", label: "Users" },
  { id: "grant.", label: "Grants" },
  { id: "team.", label: "Teams" },
  { id: "role.", label: "Roles" },
  { id: "key.", label: "API keys" },
  { id: "env.", label: "Deploys" },
  { id: "secret.", label: "Secrets" },
  { id: "backup.", label: "Backups" },
  { id: "container.", label: "Containers" },
  { id: "shell.", label: "Shells" },
  { id: "server.", label: "Nodes" },
  { id: "audit.", label: "Audit log" },
];

// "env:shop/prod" -> "shop/prod"; "user:alex" -> "alex"
export function targetLabel(target: string): string {
  const i = target.indexOf(":");
  return i > 0 ? target.slice(i + 1) : target;
}

export function targetKind(target: string): string {
  const i = target.indexOf(":");
  return i > 0 ? target.slice(0, i) : "";
}

// Security-relevant entries get a stronger mark in the log
export function isSensitive(e: AuditEvent): boolean {
  return (
    e.outcome !== "ok" ||
    e.action.startsWith("shell.node") ||
    e.action.startsWith("grant.") ||
    e.action.startsWith("role.") ||
    e.action === "user.suspend" ||
    e.action === "user.admin_invite"
  );
}

export function detailText(e: AuditEvent): string[] {
  const d = e.detail ?? {};
  const out: string[] = [];
  if (d.role && d.scope) out.push(`${d.role} on ${d.scope === "*" ? "everything" : d.scope}`);
  if (Array.isArray(d.keys) && d.keys.length) out.push(`keys: ${d.keys.join(", ")}`);
  if (d.user) out.push(`member: ${d.user}`);
  if (d.reason) out.push(`reason: ${d.reason}`);
  if (Array.isArray(d.added) && d.added.length) out.push(`+ ${d.added.join(", ")}`);
  if (Array.isArray(d.removed) && d.removed.length) out.push(`− ${d.removed.join(", ")}`);
  if (d.renamed_to) out.push(`renamed to ${d.renamed_to}`);
  if (d.image) out.push(`image ${d.image}`);
  if (typeof d.duration_seconds === "number") out.push(`for ${formatSeconds(d.duration_seconds)}`);
  if (d.missing_permission) out.push(`lacked ${d.missing_permission}`);
  if (d.error) out.push(String(d.error));
  return out;
}

function formatSeconds(s: number): string {
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m ${s % 60}s`;
  return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
}
