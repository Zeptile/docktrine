import type { Snippet } from "svelte";

// A column of ui/Table.svelte
export interface Column {
  id: string;
  label: string;
  // It names the row, and is the title of its card: the first column, unless
  // another one says so
  title?: boolean;
  // The label is only for screen readers, as over buttons
  quiet?: boolean;
  align?: "right";
  // Left out where there's a table, but not room for all of it
  wide?: boolean;
  // On a card, instead of a line with the label: in the corner beside the
  // title, a line without the label, or not at all
  card?: "corner" | "plain" | "hide";
  // In place of the label, such as a checkbox for every row. It stays above
  // the cards
  head?: Snippet;
  // A width, as w-24
  class?: string;
}

export const TABLE = Symbol("table");
