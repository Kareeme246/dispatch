#!/usr/bin/env node
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = join(dirname(fileURLToPath(import.meta.url)), "..");
const DIST = join(ROOT, "dist");
const DOCS_SRC = join(ROOT, "src", "content", "docs");
const BASE = "/dispatch/docs";

function walk(dir, out = []) {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    const st = statSync(full);
    if (st.isDirectory()) {
      walk(full, out);
    } else {
      out.push(full);
    }
  }
  return out;
}

function collectIds(html) {
  const ids = new Set();
  for (const m of html.matchAll(/\bid="([^"]+)"/g)) {
    ids.add(m[1]);
  }
  return ids;
}

function routeToDistFile(pathname) {
  if (!pathname.startsWith(BASE)) return null;
  const rel = pathname.slice(BASE.length).replace(/^\/+/, "");
  if (!rel) return join(DIST, "index.html");
  const direct = join(DIST, rel);
  if (existsSync(direct) && statSync(direct).isFile()) return direct;
  const asIndex = join(DIST, rel, "index.html");
  if (existsSync(asIndex) && statSync(asIndex).isFile()) return asIndex;
  const asHtml = join(DIST, `${rel}.html`);
  if (existsSync(asHtml) && statSync(asHtml).isFile()) return asHtml;
  return null;
}

const errors = [];

if (!existsSync(DIST)) {
  console.error("validate-docs: dist/ not found; run `pnpm build` first");
  process.exit(1);
}

// 1. Verify every content doc file is registered in navigation.ts
const navSrc = readFileSync(join(ROOT, "src", "config", "navigation.ts"), "utf8");
const docFiles = walk(DOCS_SRC).filter((p) => p.endsWith(".md") || p.endsWith(".mdx"));
for (const file of docFiles) {
  const slug = relative(DOCS_SRC, file).replace(/\.(mdx|md)$/, "").replace(/\\/g, "/");
  if (!navSrc.includes(`"${slug}"`)) {
    errors.push(`unregistered doc page: ${slug} (add it to src/config/navigation.ts)`);
  }
}

// 2. Verify llms.txt exists and is non-empty
const llmsPath = join(DIST, "llms.txt");
if (!existsSync(llmsPath)) {
  errors.push("missing dist/llms.txt");
} else if (readFileSync(llmsPath, "utf8").trim().length < 50) {
  errors.push("dist/llms.txt appears empty");
}

// 3. Validate every built HTML page's internal /dispatch/docs links, #fragments, and .md alternates
const htmlFiles = walk(DIST).filter((p) => p.endsWith(".html") && !p.endsWith("404.html"));
const idCache = new Map();

function getIdsForFile(file) {
  let set = idCache.get(file);
  if (!set) {
    set = collectIds(readFileSync(file, "utf8"));
    idCache.set(file, set);
  }
  return set;
}

for (const file of htmlFiles) {
  const rel = relative(DIST, file);
  const html = readFileSync(file, "utf8");

  // Check alternate markdown link exists
  const altMatch = html.match(/<link[^>]+rel="alternate"[^>]+type="text\/markdown"[^>]+href="([^"]+)"/);
  if (!altMatch) {
    errors.push(`${rel}: missing <link rel="alternate" type="text/markdown">`);
  } else {
    const mdTarget = routeToDistFile(altMatch[1]);
    if (!mdTarget) {
      errors.push(`${rel}: broken markdown alternate ${altMatch[1]}`);
    }
  }

  // Whitespace inside a terminal's <pre> would show up as blank lines and indentation
  for (const [, code] of html.matchAll(/<div class="dp-terminal[\s\S]*?<pre[^>]*><code[^>]*>([\s\S]*?)<\/code>/g)) {
    if (/^\s|<\/span>\s+<span|\s$/.test(code)) {
      errors.push(`${rel}: stray whitespace in a <Terminal> block`);
    }
  }

  // Check internal hrefs under /dispatch/docs
  for (const match of html.matchAll(/\bhref="([^"]+)"/g)) {
    const href = match[1];
    if (
      href.startsWith("http://") ||
      href.startsWith("https://") ||
      href.startsWith("mailto:") ||
      href.startsWith("tel:")
    ) {
      continue;
    }
    if (href.startsWith("#")) {
      const frag = decodeURIComponent(href.slice(1));
      if (frag && !getIdsForFile(file).has(frag)) {
        errors.push(`${rel}: broken local anchor ${href}`);
      }
      continue;
    }
    if (!href.startsWith(BASE)) continue;
    const [pathname, rawFrag] = href.split("#");
    const target = routeToDistFile(pathname);
    if (!target) {
      errors.push(`${rel}: broken internal link ${href}`);
      continue;
    }
    if (rawFrag) {
      const frag = decodeURIComponent(rawFrag);
      if (frag && !getIdsForFile(target).has(frag)) {
        errors.push(`${rel}: broken anchor #${frag} in ${href}`);
      }
    }
  }
}

if (errors.length > 0) {
  console.error(`validate-docs: ${errors.length} error(s) found:`);
  for (const err of errors) {
    console.error(`  - ${err}`);
  }
  process.exit(1);
}

console.log(
  `validate-docs: ok (${htmlFiles.length} HTML pages, ${docFiles.length} content docs, llms.txt & .md alternates verified)`,
);
