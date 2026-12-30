#!/usr/bin/env node
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = join(dirname(fileURLToPath(import.meta.url)), "..");

const SECTION_DIRS = {
  "getting-started": "",
  concepts: "concepts",
  guide: "guide",
  servers: "servers",
  sandboxes: "sandboxes",
  automate: "automate",
  reference: "reference",
};

const [, , section, rawSlug, ...titleParts] = process.argv;
const title = titleParts.join(" ").trim();

if (!section || !rawSlug || !title || !(section in SECTION_DIRS)) {
  console.error(
    [
      "Usage: pnpm new:doc <section> <slug> \"<Title>\"",
      `Sections: ${Object.keys(SECTION_DIRS).join(", ")}`,
    ].join("\n"),
  );
  process.exit(1);
}

const slug = rawSlug.toLowerCase().replace(/[^a-z0-9-]+/g, "-").replace(/^-|-$/g, "");
if (!slug) {
  console.error("Invalid slug");
  process.exit(1);
}

const dir = SECTION_DIRS[section];
const relSlug = dir ? `${dir}/${slug}` : slug;
const target = join(ROOT, "src", "content", "docs", `${relSlug}.mdx`);

if (existsSync(target)) {
  console.error(`File already exists: ${target}`);
  process.exit(1);
}

const importPath = dir ? "../../../components/docs" : "../../components/docs";

const template = `---
title: ${JSON.stringify(title)}
description: One-sentence summary for search and social cards.
section: ${section}
---

import { Terminal } from "${importPath}";

Say what this page helps the reader do, in one sentence.

## First task

<Terminal
  lines={[
    "$ dispatch status",
  ]}
/>
`;

mkdirSync(dirname(target), { recursive: true });
writeFileSync(target, template, "utf8");
console.log(`Created ${target}`);
console.log(`Next: add "${relSlug}" to the "${section}" section in src/config/navigation.ts, then run: pnpm check`);
