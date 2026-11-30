# starling-mcp website

The site at [starling-mcp.mattoddie.dev](https://starling-mcp.mattoddie.dev): a hand-built landing page at `/` and the documentation at `/docs/`, built with [Astro](https://astro.build) and [Starlight](https://starlight.astro.build).

```sh
cd website
npm ci
npm run dev       # http://localhost:4321
npm run build     # static site in dist/
```

## How it fits together

| Path | What it is |
|---|---|
| `src/pages/index.astro` | The landing page (HTML, CSS and a little JS, no framework) |
| `src/lib/tools.ts` | Reads tool and toolset counts (read and write) and prompt names from `../docs/tools.md` at build time |
| `scripts/sync-docs.mjs` | Copies `../docs/*.md`, `CONTRIBUTING.md`, `CHANGELOG.md` and `SECURITY.md` into Starlight, runs before every `dev` and `build` |
| `astro.config.mjs` | Starlight config: sidebar, logo, social links |
| `src/styles/docs.css` | The docs theme: the landing page's vault (ink, ivory and gold, serif headings), with an ivory-paper light mode |
| `src/pages/llms.txt.ts`, `src/pages/llms-full.txt.ts` | [`/llms.txt`](https://llmstxt.org) and `/llms-full.txt` for AI assistants, built from the same docs (shared code in `src/lib/llms.ts`). Add new docs pages to `ORDER` there, matching the sidebar |
| `public/og.png` | Social preview image, rendered from `scripts/og.html` |

**Don't edit docs here.** The Markdown in the repository's `docs/` folder is the source, and `src/content/docs/` is generated and not committed. Edit `docs/*.md`, and the change appears on GitHub and on the site. The logo comes from `docs/assets/logo.svg` too. The favicon is the site's own, `src/favicon.svg` (a brass vault dial), which the build copies into `public/`.

If a page that the sidebar expects is missing, `sync-docs` prints a warning and the page drops out of the sidebar, so the build still succeeds.

To change the social preview, edit `scripts/og.html`, screenshot it at 1200×630 (it loads Google Fonts and draws its vault door with a script, so give it a moment), and save the result as `public/og.png`. For example, with headless Chromium:

```sh
chromium --headless --disable-gpu --hide-scrollbars --window-size=1200,630 --virtual-time-budget=5000 \
  --screenshot="$PWD/public/og.png" "file://$PWD/scripts/og.html"
```

## Deployment

Cloudflare Pages builds the site from this folder on every push. Pushes to `main` deploy to production, and pull requests get a preview URL. It only rebuilds when `website/`, `docs/`, `CHANGELOG.md`, `CONTRIBUTING.md` or `SECURITY.md` changes, because the site publishes those root files too.

| Setting | Value |
|---|---|
| Root directory | `website` |
| Build command | `npm run build` |
| Output directory | `dist` |
| Node version | `NODE_VERSION=24` |
| Build watch paths | Include `website/*`, `docs/*`, `CHANGELOG.md`, `CONTRIBUTING.md` and `SECURITY.md` |
| Custom domain | `starling-mcp.mattoddie.dev` |
