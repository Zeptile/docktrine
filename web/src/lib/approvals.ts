// Requests made with an API key that wait for its owner's approval

// What a key sends is shown to be judged, so nothing in it may hide or
// reorder the rest: invisible and direction-changing characters are spelled
// out. Line breaks and tabs stay.
export const visible = (text: string): string =>
  text.replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\u115f\u1160\u3164\uffa0]/gu, (c) =>
    c === "\n" || c === "\t" ? c : `\\u{${c.codePointAt(0)!.toString(16)}}`,
  );

const show = (value: unknown): string => visible(typeof value === "string" ? value : JSON.stringify(value, null, 2));

// Every field of a request's body, for a list
export function fields(body: unknown): { name: string; value: string }[] {
  if (body === null || body === undefined) return [];
  if (typeof body !== "object" || Array.isArray(body)) return [{ name: "body", value: show(body) }];
  return Object.entries(body).map(([name, value]) => ({ name: visible(name), value: show(value) }));
}
