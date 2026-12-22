import { encode } from "uqr";

// A QR code as one SVG path of its dark modules, for the WireGuard apps to
// scan. Draw it dark on white in every theme: scanners want that.
export function qrPath(text: string): { size: number; path: string } {
  const { data, size } = encode(text, { ecc: "M", border: 4 });
  let path = "";
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) if (data[y][x]) path += `M${x} ${y}h1v1h-1z`;
  }
  return { size, path };
}
