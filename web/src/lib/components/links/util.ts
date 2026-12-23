// Wording and actions for links between apps and private services, shared
// by an environment's page and the Network page.
import type { AppLink, LinkDecision, LinkRef } from "../../api";

export const ref = (r: LinkRef) => `${r.app}/${r.environment}`;

// What a consumer connects to
export const serviceName = (r: LinkRef) => `${r.environment}.${r.app}.internal`;

export const sameRef = (a: LinkRef, b: LinkRef) => a.app === b.app && a.environment === b.environment;

// A link's state in a few words, and why
export function stateText(l: AppLink): string {
  switch (l.state) {
    case "allowed":
      return l.decision && !l.decision.revoked && !l.in_file ? "allowed, granted live" : "allowed";
    case "revoked":
      return "revoked";
  }
  return `pending: ${pendingReason(l)}`;
}

// Why a pending link doesn't work yet
export function pendingReason(l: AppLink): string {
  switch (l.reason) {
    case "no_provider":
      return `${ref(l.provider)} doesn't exist`;
    case "no_service":
      return `${ref(l.provider)} has no private services`;
    default:
      return `${ref(l.provider)} doesn't allow it yet`;
  }
}

// Who decided, and how broadly: "by ana, for shop/*"
export function decisionText(d: LinkDecision, consumer?: LinkRef): string {
  const what = d.revoked ? "Revoked" : "Granted";
  const broad = consumer && !sameRef(d.consumer, consumer) ? ` for ${ref(d.consumer)}` : "";
  return `${what}${d.by ? ` by ${d.by}` : ""}${broad}`;
}

export type LinkAction = "approve" | "revoke" | "lift";

// What someone who may deploy the provider can do on a link. Lifting acts
// on the decision as it was given, which may cover several environments.
export function linkActions(l: AppLink): LinkAction[] {
  // Nothing to decide on an environment that doesn't exist
  if (l.reason === "no_provider") return [];
  const out: LinkAction[] = [];
  if (l.state === "pending" && l.reason === "not_allowed") out.push("approve");
  if (l.state !== "revoked") out.push("revoke");
  if (l.decision) out.push("lift");
  return out;
}

export function liftLabel(d: LinkDecision): string {
  return d.revoked ? "Lift revocation" : "Take back grant";
}

// Decisions no declared link uses yet: a grant waiting for its consumer,
// or a revocation kept for one that's gone
export function unusedDecisions(decisions: LinkDecision[], links: AppLink[]): LinkDecision[] {
  return decisions.filter(
    (d) => !links.some((l) => l.decision && sameRef(l.decision.consumer, d.consumer) && sameRef(l.decision.provider, d.provider))
  );
}

// Ports as "5432/tcp", the refused ones marked
export function portsText(l: AppLink): string {
  return l.ports.map((p) => `${p.port}/${p.protocol}${l.state === "allowed" && !p.allowed ? " (not allowed)" : ""}`).join(", ");
}

// Waiting for someone to approve it
export const awaitsApproval = (l: AppLink) => l.state === "pending" && l.reason === "not_allowed";
