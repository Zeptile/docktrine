import { toast } from "./toast";

// To the clipboard; what: "the address"
export async function copy(text: string, what: string) {
  try {
    await navigator.clipboard.writeText(text);
    toast(`Copied ${what}`);
  } catch {
    toast("Couldn't copy: the browser didn't allow it", "error");
  }
}
