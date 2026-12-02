import { readFile } from "node:fs/promises";
import { root } from "astro:config/server";
import { config } from "virtual:nimbus/config";
import { renderSiteCard } from "./og/_card";

export const prerender = true;

// The site's card: the tagline and the FIG 0.2 boxes, drawn by scripts/og-art.mjs (pnpm og-art) and
// kept in the repository, since it needs Chrome to render. Until it exists,
// the plain card with the site's description. Pages under /docs get their own
// cards from og/[...slug].ts.
export async function GET() {
  const png = await readFile(new URL("src/pages/og/_site.png", root)).catch(
    async () => renderSiteCard({ title: config.description || config.title }),
  );
  return new Response(png, { headers: { "Content-Type": "image/png" } });
}
