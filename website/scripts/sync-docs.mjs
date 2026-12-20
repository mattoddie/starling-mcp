/**
 * Copies the repository's Markdown docs into Starlight's content folder,
 * so the website and GitHub always show the same text. The repo's docs/
 * stay the source of truth, and nothing under src/content/docs/ is
 * committed.
 *
 * For each file it:
 *   - turns the first "# Heading" into Starlight frontmatter (title,
 *     description, editUrl)
 *   - drops hand-written "Contents" link lists (Starlight has its own ToC)
 *   - rewrites links between .md files to site URLs, and links to other
 *     repo files to GitHub
 *   - converts GitHub alerts (> [!NOTE]) to Starlight asides (:::note)
 *
 * A page that doesn't exist (yet) is skipped with a warning instead of
 * failing the build: links to it point at GitHub, and astro.config.mjs
 * leaves it out of the sidebar.
 */
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, normalize, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { BASE, NOINDEX } from "../site.config.mjs";

const site = dirname(dirname(fileURLToPath(import.meta.url)));
const repo = dirname(site);
const out = join(site, "src/content/docs/docs");
const GITHUB = "https://github.com/mattoddie/starling-mcp";

/** Repo file → URL slug under /docs/. Anything not listed links to GitHub. */
const wanted = new Map([
  ["docs/README.md", ""],
  ...readdirSync(join(repo, "docs"))
    .filter((f) => f.endsWith(".md") && f !== "README.md")
    .map((f) => [`docs/${f}`, f.replace(/\.md$/, "")]),
  ["CONTRIBUTING.md", "contributing"],
  ["CHANGELOG.md", "changelog"],
  ["SECURITY.md", "security-policy"],
]);
const pages = new Map();
for (const [file, slug] of wanted) {
  if (existsSync(join(repo, file))) pages.set(file, slug);
  else console.warn(`sync-docs: warning: ${file} not found, skipping /docs/${slug ? `${slug}/` : ""}`);
}

/**
 * Search-result text for the main pages, by slug. Without an entry, a page's
 * description is its first paragraph, which often reads badly out of context.
 * Keep descriptions under 160 characters and say what someone searching would
 * want to find.
 */
const SEO = {
  "": {
    title: "starling-mcp documentation: the Starling Bank MCP server",
    description:
      "Documentation for starling-mcp, the unofficial read-only MCP server for Starling Bank: setup, clients, configuration, tools, security and troubleshooting.",
  },
  "getting-started": {
    title: "Getting started with the Starling Bank MCP server | starling-mcp",
    description:
      "Set up starling-mcp in about ten minutes: create a read-only Starling token, install it with Homebrew or Docker, connect Claude and ask your first question.",
  },
  clients: {
    title: "Connect Claude and MCP clients to Starling Bank | starling-mcp",
    description:
      "Connect starling-mcp to Claude Code, Claude Desktop, VS Code, Cursor or Codex, over Streamable HTTP or stdio, with Docker, the extension or a binary.",
  },
  configuration: {
    description:
      "Every starling-mcp setting: access tokens and account holders, your own and company accounts, toolsets, audit log, MCP transport and Docker secrets.",
  },
  usage: {
    description:
      "Example questions about your Starling spending, subscriptions and bills, the built-in prompts, how owner pay is treated, and what each insight assumes.",
  },
  tools: {
    title: "Starling Bank MCP tool reference | starling-mcp",
    description:
      "Every starling-mcp tool and prompt with its arguments: accounts, transactions, spending insights, recurring payments, bills and Spaces.",
  },
  deployment: {
    description:
      "Run starling-mcp well: Docker Compose, image tags and upgrades, building from source, TLS behind a reverse proxy, hardening, Homebrew and release binaries.",
  },
  security: {
    description:
      "How starling-mcp protects your Starling account: read-only by design, read-only tokens, masked identifiers, the opt-in raw tool and network exposure.",
  },
  compatibility: {
    description:
      "What starling-mcp supports: the Starling API it uses, personal, joint, sole trader and business accounts, currencies, and what isn't covered.",
  },
  troubleshooting: {
    description:
      "Fix common starling-mcp problems: a restarting container, connection failures, token and scope errors, missing data, odd totals and missing tools.",
  },
};

const ALERTS = {
  NOTE: "note",
  TIP: "tip",
  IMPORTANT: "note[Important]",
  WARNING: "caution",
  CAUTION: "danger",
};

function plain(md) {
  return md
    .replace(/!\[[^\]]*\]\([^)]*\)/g, "")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/[*_`>]/g, "")
    .replace(/\s+/g, " ")
    .trim();
}

function rewriteLink(target, from) {
  if (/^([a-z]+:|#|\/)/i.test(target)) return target;
  const [path, hash] = target.split("#");
  const resolved = normalize(join(dirname(from), path)).replace(/\\/g, "/");
  const anchor = hash ? `#${hash}` : "";
  if (pages.has(resolved)) {
    const slug = pages.get(resolved);
    return `${BASE}/docs/${slug ? `${slug}/` : ""}${anchor}`;
  }
  if (resolved.startsWith("..")) throw new Error(`${from}: link escapes the repo: ${target}`);
  const kind = resolved.includes(".") ? "blob" : "tree";
  return `${GITHUB}/${kind}/main/${resolved}${anchor}`;
}

function convert(file, slug) {
  let md = readFileSync(join(repo, file), "utf8").replace(/\r\n/g, "\n");

  // The docs index opens with a centred logo block; the site has its own header.
  md = md.replace(/^<div[\s\S]*?<\/div>\n+/, "");

  // Title: the first H1, either "# Title" or inside the removed block.
  let title;
  md = md.replace(/^# (.+)\n+/m, (_, t) => {
    title = t.trim();
    return "";
  });
  if (file === "docs/README.md") title = "Documentation";
  if (!title) throw new Error(`${file}: no "# Title" heading`);

  // Hand-written tables of contents: a run of "- [Text](#anchor)" lines.
  md = md.replace(/^(?:- \[[^\]]+\]\(#[^)]+\)\n)+\n?/m, "");

  // GitHub alerts → Starlight asides.
  md = md.replace(/^> \[!(\w+)\]\n((?:>.*\n?)*)/gm, (_, kind, body) => {
    const type = ALERTS[kind.toUpperCase()] ?? "note";
    const text = body.replace(/^> ?/gm, "").trimEnd();
    return `:::${type}\n${text}\n:::\n`;
  });

  // Links and images, outside fenced code blocks.
  md = md
    .split(/(^```[\s\S]*?^```)/m)
    .map((part, i) =>
      i % 2 === 1
        ? part
        : part.replace(/(!?)\[([^\]]*)\]\(([^)\s]+)\)/g, (_, bang, text, target) => `${bang}[${text}](${rewriteLink(target, file)})`),
    )
    .join("");

  const firstParagraph = md.split("\n\n").find((p) => p.trim() && !/^[#|<:`-]/.test(p.trim()));
  let description = firstParagraph ? plain(firstParagraph) : "";
  if (description.length > 160) description = `${description.slice(0, 157).replace(/\s+\S*$/, "")}…`;
  const seo = SEO[slug] ?? {};
  if (seo.description) {
    if (seo.description.length > 160) throw new Error(`${file}: SEO description is over 160 characters`);
    description = seo.description;
  }

  const head = [
    seo.title && `  - tag: title\n    content: ${JSON.stringify(seo.title)}`,
    NOINDEX.includes(slug) && "  - tag: meta\n    attrs:\n      name: robots\n      content: noindex",
  ].filter(Boolean);
  const frontmatter = [
    "---",
    `title: ${JSON.stringify(title)}`,
    description && `description: ${JSON.stringify(description)}`,
    // Starlight lets a page's own <title> replace the default "Title | starling-mcp".
    head.length ? `head:\n${head.join("\n")}` : "",
    `editUrl: ${JSON.stringify(`${GITHUB}/edit/main/${file}`)}`,
    "---",
    `<!-- Generated from ${file} by scripts/sync-docs.mjs. Edit that file instead. -->`,
    "",
  ].filter((l) => l !== "");
  return { path: join(out, `${slug || "index"}.md`), text: `${frontmatter.join("\n")}\n\n${md.trim()}\n` };
}

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
for (const [file, slug] of pages) {
  const { path, text } = convert(file, slug);
  writeFileSync(path, text);
}

// Brand assets come from the repo too.
mkdirSync(join(site, "src/assets"), { recursive: true });
copyFileSync(join(repo, "docs/assets/logo.svg"), join(site, "src/assets/logo.svg"));
mkdirSync(join(site, "public"), { recursive: true });
copyFileSync(join(repo, "docs/assets/logo.svg"), join(site, "public/favicon.svg"));

console.log(`sync-docs: wrote ${pages.size} pages to ${relative(site, out)}`);
