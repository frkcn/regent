# Regent site

The marketing page and the docs, built with [Astro](https://astro.build) and
[Nimbus](https://github.com/cloudflare/nimbus), published at https://regent.c4n.dev.

```sh
cd site
pnpm install
pnpm dev        # http://localhost:4321
pnpm build      # static files in dist/
pnpm readme-art # after a build: the animated drawing for the GitHub README (.github/assets)
wrangler deploy # after a build: publish dist/ to https://regent.c4n.dev (Cloudflare Workers, see wrangler.jsonc)
```

- `src/pages/index.astro`: the marketing page.
- `src/content/docs/docs/`: the docs, served under `/docs`. The sidebar follows the folders.
- `src/styles/regent.css`: the look (fonts, colours, headings) on top of Nimbus's theme.
- `src/components/home/HeroArt.astro`: the hero drawing and its animation.

Agents editing the site: read [AGENT.md](./AGENT.md).
