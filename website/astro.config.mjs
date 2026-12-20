// @ts-check
import starlight from "@astrojs/starlight";
import { existsSync, readFileSync } from "node:fs";
import { defineConfig } from "astro/config";
import { BASE, SITE } from "./site.config.mjs";

const GITHUB = "https://github.com/mattoddie/starling-mcp";
const toolCount = (readFileSync(new URL("../docs/tools.md", import.meta.url), "utf8").match(/^### starling_/gm) ?? []).length;

/**
 * Sidebar entries for pages that scripts/sync-docs.mjs actually wrote, so a
 * doc that doesn't exist yet drops out of the sidebar instead of breaking the build.
 */
const docs = (/** @type {string[]} */ ...slugs) =>
  slugs.filter((slug) => existsSync(new URL(`./src/content/docs/${slug}.md`, import.meta.url)));

export default defineConfig({
  site: SITE,
  base: BASE,
  trailingSlash: "always",
  integrations: [
    starlight({
      title: "starling-mcp",
      description:
        "An unofficial, open-source, read-only MCP server for Starling Bank. Ask Claude and other AI assistants about your balances, spending, subscriptions, bills and Spaces.",
      logo: { src: "./src/assets/logo.svg" },
      favicon: "/favicon.svg",
      social: [{ icon: "github", label: "GitHub", href: GITHUB }],
      customCss: ["./src/styles/docs.css"],
      lastUpdated: false,
      credits: false,
      head: [
        { tag: "link", attrs: { rel: "preconnect", href: "https://fonts.googleapis.com" } },
        { tag: "link", attrs: { rel: "preconnect", href: "https://fonts.gstatic.com", crossorigin: true } },
        {
          tag: "link",
          attrs: { rel: "stylesheet", href: "https://fonts.googleapis.com/css2?family=Cinzel:wght@600&family=Cormorant+Garamond:wght@600&family=JetBrains+Mono:wght@400;500;700&family=Libre+Franklin:wght@400;500;600;700&display=swap" },
        },
        { tag: "meta", attrs: { property: "og:image", content: `${SITE}${BASE}/og.png` } },
        { tag: "meta", attrs: { property: "og:image:width", content: "1200" } },
        { tag: "meta", attrs: { property: "og:image:height", content: "630" } },
        { tag: "meta", attrs: { property: "og:image:alt", content: "starling-mcp documentation" } },
        { tag: "meta", attrs: { name: "twitter:card", content: "summary_large_image" } },
      ],
      sidebar: [
        { label: "Overview", link: "/docs/" },
        {
          label: "Start here",
          items: docs("docs/getting-started", "docs/clients", "docs/configuration"),
        },
        {
          label: "Using starling-mcp",
          items: [...docs("docs/usage"), { label: "Tool reference", link: "/docs/tools/", badge: { text: String(toolCount), variant: "note" } }],
        },
        {
          label: "Running it well",
          items: docs("docs/deployment", "docs/security", "docs/compatibility", "docs/troubleshooting"),
        },
        {
          label: "Project",
          items: [...docs("docs/contributing", "docs/development", "docs/releasing", "docs/security-policy", "docs/changelog"), { label: "All MCP servers", link: "https://mcp.mattoddie.dev/" }],
        },
      ].filter((group) => !("items" in group) || group.items.length > 0),
    }),
  ],
});
