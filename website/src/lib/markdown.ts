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

function dedent(text: string): string {
  const lines = text.replace(/^\n+|\s+$/g, "").split("\n");
  const indents = lines.filter((line) => line.trim() !== "").map((line) => line.length - line.trimStart().length);
  const indent = Math.min(...indents);
  return lines.map((line) => line.slice(indent)).join("\n");
}

function unescapeString(text: string): string {
  return text.replace(/\\(["\\])/g, "$1");
}

/** Turns the MDX components from `src/components/docs` into plain Markdown. A new component needs a rule here. */
export function cleanMdxForMarkdown(raw: string): string {
  return raw
    .replace(/^import\s.*?\sfrom\s+["'][^"']+["'];?[ \t]*$/gm, "")
    .replace(/^([ \t]*)<Terminal\s([\s\S]*?)\/>/gm, (_m, indent: string, props: string) => {
      const inner = props.match(/lines=\{\[([\s\S]*)\]\}/)?.[1] ?? "";
      const lines = Array.from(inner.matchAll(/"((?:[^"\\]|\\.)*)"/g), (m) => unescapeString(m[1]));
      return ["```sh", ...lines, "```"].map((line) => indent + line).join("\n");
    })
    .replace(/<StatusBadge\s+status="([^"]+)"\s*\/>/g, "`$1`")
    .replace(/<kbd>([^<]+)<\/kbd>/g, "`$1`")
    .replace(/<Callout([^>]*)>([\s\S]*?)<\/Callout>/g, (_m, props: string, inner: string) => {
      const title = props.match(/title="([^"]+)"/)?.[1];
      const body = dedent(inner).split("\n");
      return [...(title ? [`**${title}**`, ""] : []), ...body].map((line) => `> ${line}`.trimEnd()).join("\n");
    })
    .replace(
      /<TabItem\s+label="([^"]+)"[^>]*>([\s\S]*?)<\/TabItem>/g,
      (_m, label: string, inner: string) => `\n**${label}**\n\n${dedent(inner)}\n`,
    )
    .replace(/^[ \t]*<\/?(?:Tabs|TablePanel)[^>]*>[ \t]*$/gm, "")
    .replace(/^[ \t]+$/gm, "")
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
