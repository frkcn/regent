// Isometric drawing helpers for the home page's figures: a point in the
// machine's x/y/z space becomes a point on the page.
const C = Math.cos(Math.PI / 6);
const S = 0.5;

export function at(x: number, y: number, z: number): [number, number] {
  return [(x - y) * C, (x + y) * S - z];
}

function pts(list: [number, number, number][]): string {
  return list.map(([x, y, z]) => at(x, y, z).map((n) => n.toFixed(1)).join(",")).join(" ");
}

export interface Box {
  top: string;
  left: string;
  right: string;
}

// box returns the three faces you can see of a box at x, y, z, w wide, d deep and h high.
export function box(x: number, y: number, z: number, w: number, d: number, h: number): Box {
  const t = z + h;
  return {
    top: pts([[x, y, t], [x + w, y, t], [x + w, y + d, t], [x, y + d, t]]),
    right: pts([[x + w, y, z], [x + w, y + d, z], [x + w, y + d, t], [x + w, y, t]]),
    left: pts([[x, y + d, z], [x + w, y + d, z], [x + w, y + d, t], [x, y + d, t]]),
  };
}

// inset is a flat rectangle on a box's top face, for screens and labels.
export function inset(x: number, y: number, z: number, w: number, d: number): string {
  return pts([[x, y, z], [x + w, y, z], [x + w, y + d, z], [x, y + d, z]]);
}
