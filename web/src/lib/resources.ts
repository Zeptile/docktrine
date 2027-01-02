// The most memory and CPU an app may use (docktrine.yaml's resources:), as
// the launch form edits it and the app page shows it.
import type { ContainerUse, Resources } from "./api";

// A line of the form. service is empty for an app of one container.
export interface LimitRow {
  service: string;
  memory: string;
  cpus: string;
}

const size = /^(\d+(?:\.\d+)?)\s*([kmgt]?)(i?b?)$/i;

// As the API takes it: 512 is 512MB, 2 g is 2GB. Null when it isn't a size.
export function tidyMemory(s: string): string | null {
  const m = s.trim().match(size);
  if (!m) return null;
  // 6291457B: the API writes bytes when it's no whole number of KB
  if (!m[2]) return !m[3] ? `${m[1]}MB` : /^b$/i.test(m[3]) ? `${m[1]}B` : null;
  return `${m[1]}${m[2].toUpperCase()}B`;
}

function memoryBytes(s: string): number {
  const m = tidyMemory(s)?.match(size);
  return m ? Number(m[1]) * 1024 ** (m[2] ? "kmgt".indexOf(m[2].toLowerCase()) + 1 : 0) : NaN;
}

// As the API: internal/manifest/resources.go
const cpusFit = (n: number) => n >= 0.01 && n <= 4096;

const blank = (r: LimitRow) => !r.memory.trim() && !r.cpus.trim();

// What's wrong with the lines, for the list over the launch button
export function limitProblems(rows: LimitRow[], stack: boolean): string[] {
  const p: string[] = [];
  const of = (r: LimitRow) => (stack && r.service ? ` of ${r.service}` : "");
  for (const r of rows) {
    if (r.memory.trim() && !(memoryBytes(r.memory) >= 6 * 1024 ** 2)) p.push(`Give the memory limit${of(r)} as 512MB or 2GB, at least 6MB.`);
    if (r.cpus.trim() && !cpusFit(Number(r.cpus))) p.push(`Give the CPU limit${of(r)} as a number like 0.5 or 2.`);
    if (stack && r.service && blank(r)) p.push(`Give ${r.service} a memory or CPU limit, or remove its line.`);
    if (stack && !r.service && !blank(r)) p.push("Pick the service each limit is for.");
  }
  const names = rows.map((r) => r.service).filter(Boolean);
  if (new Set(names).size !== names.length) p.push("A service has two lines of limits.");
  return p;
}

// The spec's resources, undefined without any limit
export function toResources(rows: LimitRow[], stack: boolean): Resources | undefined {
  const limits = (r: LimitRow): Resources => ({
    ...(r.memory.trim() ? { memory: tidyMemory(r.memory) ?? r.memory.trim() } : {}),
    ...(r.cpus.trim() ? { cpus: Number(r.cpus) } : {}),
  });
  const set = rows.filter((r) => !blank(r));
  if (!stack) return set.length ? limits(set[0]) : undefined;
  const services = Object.fromEntries(set.filter((r) => r.service).map((r) => [r.service, limits(r)]));
  return Object.keys(services).length ? { services } : undefined;
}

export function fromResources(r: Resources | undefined, stack: boolean): LimitRow[] {
  const row = (service: string, r: Resources): LimitRow => ({ service, memory: r.memory ?? "", cpus: r.cpus ? String(r.cpus) : "" });
  if (stack) return Object.entries(r?.services ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([name, own]) => row(name, own));
  return [row("", r ?? {})];
}

// "512MB, 1.5 CPUs"
export function describeLimits(r: Resources): string {
  return [r.memory, r.cpus && `${r.cpus} ${r.cpus === 1 ? "CPU" : "CPUs"}`].filter(Boolean).join(", ");
}

// 210 MB, 1.5 GB
export function memorySize(n: number): string {
  const mb = n / 1024 ** 2;
  if (mb < 1023.5) return `${mb < 9.95 ? Number(mb.toFixed(1)) : Math.round(mb)} MB`;
  const gb = mb / 1024;
  return `${gb < 99.95 ? Number(gb.toFixed(1)) : Math.round(gb)} GB`;
}

// Hundredths are as fine as it gets: 0.03, 1.5, 12
export const cpuCount = (n: number) => String(Number(n.toFixed(2)));

// How full it is of its limit, 0 to 1; undefined without one, or a reading
export const memoryShare = (u: ContainerUse) => (u.memory_limit_bytes && u.memory_bytes !== undefined ? Math.min(1, u.memory_bytes / u.memory_limit_bytes) : undefined);
export const cpuShare = (u: ContainerUse) => (u.cpu_limit && u.cpus !== undefined ? Math.min(1, u.cpus / u.cpu_limit) : undefined);
