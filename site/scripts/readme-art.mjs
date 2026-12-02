// Builds the animated drawing at the top of the GitHub README from the built
// home page: the hero's SVG, its styles and timeline, and the step bar under
// it, as one standalone SVG per theme in .github/assets. The font is embedded,
// since GitHub shows the file as an image. Run after a build: pnpm readme-art
import { readFileSync, writeFileSync, readdirSync, mkdirSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const site = join(dirname(fileURLToPath(import.meta.url)), "..");
const dist = join(site, "dist");
const assets = join(dist, "_astro");
const out = join(site, "..", ".github", "assets");

const html = readFileSync(join(dist, "index.html"), "utf8");
const figure = html.match(/<figure class="ha"[\s\S]*?<\/figure>/)?.[0];
if (!figure) throw new Error("no hero in dist/index.html: run pnpm build first");
const cid = figure.match(/data-astro-cid-([a-z0-9]+)/)[1];
const timeline = figure.match(/<style[^>]*>([\s\S]*?)<\/style>/)[1];
let svg = figure.match(/<svg[\s\S]*?<\/svg>/)[0];

// The component's own rules (scoped to it by Astro) and its keyframes, from every stylesheet.
const sheets = [
  ...readdirSync(assets).filter((f) => f.endsWith(".css")).map((f) => readFileSync(join(assets, f), "utf8")),
  ...[...html.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)].map((m) => m[1]),
];
function blocks(css) {
  const found = [];
  let i = 0;
  while (i < css.length) {
    const open = css.indexOf("{", i);
    if (open < 0) break;
    let prelude = css.slice(i, open);
    prelude = prelude.slice(prelude.lastIndexOf(";") + 1).trim();
    let depth = 1;
    let j = open + 1;
    while (depth && j < css.length) {
      if (css[j] === "{") depth++;
      else if (css[j] === "}") depth--;
      j++;
    }
    found.push({ prelude, body: css.slice(open + 1, j - 1) });
    i = j;
  }
  return found;
}
function pick(css) {
  let kept = "";
  for (const { prelude, body } of blocks(css)) {
    if (prelude.startsWith("@layer")) kept += pick(body);
    else if (prelude.startsWith("@media") || prelude.startsWith("@supports")) {
      const inner = pick(body);
      if (inner) kept += prelude + "{" + inner + "}";
    } else if (prelude.startsWith("@keyframes ha-")) kept += prelude + "{" + body + "}";
    else if (prelude.includes("data-astro-cid-" + cid)) kept += prelude + "{" + body + "}";
  }
  return kept;
}
// Standalone, the drawing needs no scoping: drop it from the rules and the elements.
const scope = "[data-astro-cid-" + cid + "]";
const own = sheets.map(pick).join("").replaceAll(".ha" + scope, "svg").replaceAll(scope, "");

// The step bar, drawn in SVG instead of HTML. The timeline already animates these classes.
const steps = ["Create", "Work", "Fork", "Delete"];
const y = 338;
let bar = '<line x1="-245" y1="' + y + '" x2="307" y2="' + y + '" class="rd-rule"/>';
steps.forEach((s, i) => {
  const x = -245 + i * 138;
  bar += '<g class="ha-phase-' + i + '"><rect x="' + x + '" y="' + (y - 1) + '" width="130" height="2" class="ha-bar rd-bar"/>' +
    '<text x="' + x + '" y="' + (y + 17) + '" class="rd-step"><tspan class="rd-n">0' + (i + 1) + '</tspan> ' + s.toUpperCase() + "</text></g>";
});

const font = readdirSync(assets).find((f) => /^jetbrains-mono-latin-wght-normal.*\.woff2$/.test(f));
const fontFace = font
  ? '@font-face{font-family:"JetBrains Mono";font-weight:100 800;src:url(data:font/woff2;base64,' + readFileSync(join(assets, font)).toString("base64") + ') format("woff2")}'
  : "";

// regent's site colours (src/styles/regent.css), light and dark.
const themes = {
  light: { fg: "#1c1c1c", bg: "#ffffff", card: "#ffffff", muted: "#6b6b6b", border: "#e4e4e4", strong: "#d0d0d0", accent: "#7a5cf0" },
  dark: { fg: "#e6e6e6", bg: "#0d1117", card: "#171717", muted: "#9a9a9a", border: "#262626", strong: "#333333", accent: "#b49cff" },
};

svg = svg
  .replaceAll(" data-astro-cid-" + cid, "")
  .replace(/<svg[^>]*>/, (tag) => tag.replace("<svg", '<svg xmlns="http://www.w3.org/2000/svg" width="552" height="540"').replace(/viewBox="[^"]*"/, 'viewBox="-245 -180 552 540"'))
  .replace("</svg>", bar + "</svg>");

mkdirSync(out, { recursive: true });
for (const [name, c] of Object.entries(themes)) {
  const vars = "svg{" +
    "--nb-foreground:" + c.fg + ";--nb-background:" + c.bg + ";--nb-card:" + c.card + ";--nb-muted-foreground:" + c.muted + ";" +
    "--nb-border:" + c.border + ";--nb-border-strong:" + c.strong + ";--rg-accent:" + c.accent + ";--rg-success:#5ee08a;--rg-warning:#f5c451;" +
    '--nb-font-mono:"JetBrains Mono",ui-monospace,Menlo,Consolas,monospace}';
  const extra = ".rd-rule{stroke:var(--nb-border)}" +
    ".rd-bar{fill:var(--rg-accent);transform-box:fill-box;transform-origin:0 50%;transform:scaleX(0)}" +
    ".rd-step{font-family:var(--nb-font-mono);font-size:8px;letter-spacing:.08em;fill:currentColor}" +
    ".rd-n{fill:var(--rg-accent)}[class^=ha-phase-]{color:var(--nb-muted-foreground)}.ha-phase-1{color:var(--nb-foreground)}";
  const style = "<style>" + fontFace + vars + own + extra + timeline + "</style>";
  const file = svg.replace(/(<svg[^>]*>)/, "$1" + style);
  writeFileSync(join(out, "hero-" + name + ".svg"), file);
  console.log("wrote .github/assets/hero-" + name + ".svg (" + Math.round(file.length / 1024) + " KB)");
}
