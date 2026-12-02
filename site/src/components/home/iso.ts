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

// Transforms for drawing flat things (text, screens, slots) on a face, with u
// running to the right and v down as you look at that face.
function m(a: number, b: number, c: number, d: number, x: number, y: number, z: number): string {
  const [px, py] = at(x, y, z);
  return `matrix(${a} ${b} ${c} ${d} ${px.toFixed(2)} ${py.toFixed(2)})`;
}
// onLeft: the face toward the bottom left (y fixed); origin at its top left corner.
export const onLeft = (x: number, y: number, z: number) => m(C, S, 0, 1, x, y, z);
// onFloor: a top face, text running down and to the right.
export const onFloor = (x: number, y: number, z: number) => m(C, S, -C, S, x, y, z);
