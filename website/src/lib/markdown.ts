import { DOCS_BASE, SECTION_LABELS, SITE_URL, type SectionId, docUrl, markdownUrl } from "../config/navigation";

export interface DocMarkdownEntry {
  id: string;
  body?: string;
  data: {
    title: string;
    description?: string;
    section?: SectionId;
  };
}

export function cleanMdxForMarkdown(raw: string): string {
  const withoutImports = raw.replace(/^import\s+[\s\S]*?from\s+["'][^"']+["'];?\s*$/gm, "");

  return withoutImports
    .replace(/<Terminal\s+lines=\{\[([\s\S]*?)\]\}\s*(?:title="[^"]*"\s*)?\/>/g, (_m, inner: string) => {
      const lines = Array.from(inner.matchAll(/"((?:[^"\\]|\\.)*)"/g)).map((m) =>
        m[1].replace(/\\"/g, '"').replace(/\\\\/g, "\\"),
      );
      return `\`\`\`sh\n${lines.join("\n")}\n\`\`\``;
    })
    .replace(/<Terminal\s+command="((?:[^"\\]|\\.)*)"\s*(?:title="[^"]*"\s*)?\/>/g, (_m, cmd: string) => {
      const clean = cmd.replace(/\\n/g, "\n").replace(/\\"/g, '"');
      return `\`\`\`sh\n${clean}\n\`\`\``;
    })
    .replace(/<KeyCombo\s+keys=\{\[([^\]]+)\]\}\s*\/>/g, (_m, inner: string) => {
      const keys = Array.from(inner.matchAll(/["']([^"']+)["']/g)).map((m) => m[1]);
      return keys.map((k) => `\`${k}\``).join(" + ");
    })
    .replace(/<StatusBadge\s+status="([^"]+)"\s*\/>/g, "`$1`")
    .replace(/<Callout[^>]*title="([^"]+)"[^>]*>/g, "> **$1**\n>")
    .replace(/<Callout[^>]*>/g, ">")
    .replace(/<\/Callout>/g, "")
    .replace(/<ApiDisclosure[^>]*title="([^"]+)"[^>]*>/g, "### `$1`\n")
    .replace(/<\/ApiDisclosure>/g, "")
    .replace(/<TabItem\s+label="([^"]+)"[^>]*>/g, "#### $1\n")
    .replace(/<\/TabItem>/g, "")
    .replace(/<\/?(?:Tabs|TablePanel)[^>]*>/g, "")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

export function renderDocMarkdown(entry: DocMarkdownEntry): string {
  const section = entry.data.section ?? "getting-started";
  const sectionLabel = SECTION_LABELS[section];
  const canonical = `${SITE_URL}${docUrl(entry.id)}`;
  const body = cleanMdxForMarkdown(entry.body ?? "");

  const lines = [
    `# ${entry.data.title}`,
    "",
    entry.data.description ? `> ${entry.data.description}` : "",
    "",
    `Section: ${sectionLabel}`,
    `URL: ${canonical}`,
    "",
    body,
    "",
  ];

  return lines.filter((line, i) => !(line === "" && lines[i - 1] === "")).join("\n");
}

export function renderLlmsIndex(entries: readonly DocMarkdownEntry[], sectionOrder: readonly { id: SectionId; label: string; items: readonly string[] }[]): string {
  const byId = new Map(entries.map((e) => [e.id, e]));
  const out: string[] = [
    "# dispatch documentation",
    "",
    "> Controlled orchestration for coding agents on your own machines and remote servers.",
    "",
    `Docs home: ${SITE_URL}${DOCS_BASE}`,
    "",
  ];

  for (const section of sectionOrder) {
    out.push(`## ${section.label}`);
    out.push("");
    for (const slug of section.items) {
      const entry = byId.get(slug);
      if (!entry) continue;
      const mdHref = `${SITE_URL}${markdownUrl(slug)}`;
      const desc = entry.data.description ? `: ${entry.data.description}` : "";
      out.push(`- [${entry.data.title}](${mdHref})${desc}`);
    }
    out.push("");
  }

  return `${out.join("\n").trimEnd()}\n`;
}
