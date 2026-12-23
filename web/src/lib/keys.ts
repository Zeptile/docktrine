// How API keys' limits read, and are typed

// Lengths offered for a key, in days
export const lifetimes = [7, 30, 90, 365];

export function lifetimeLabel(days: number): string {
  if (!days) return "Doesn't expire";
  return days === 365 ? "1 year" : `${days} ${days === 1 ? "day" : "days"}`;
}

export function expiryLabel(k: { expires_at?: string | null }, now = Date.now()): string {
  if (!k.expires_at) return "doesn't expire";
  const at = new Date(k.expires_at);
  const left = at.getTime() - now;
  if (left <= 0) return `expired on ${at.toLocaleDateString()}`;
  if (left < 86_400_000) return "expires in less than a day";
  // Rounded, so a key just made for 90 days says 90
  const days = Math.round(left / 86_400_000);
  return `expires in ${days} ${days === 1 ? "day" : "days"}`;
}

// Addresses separated by commas, spaces or new lines; the API checks them
export const parseAddresses = (text: string): string[] => text.split(/[\s,]+/).filter(Boolean);
