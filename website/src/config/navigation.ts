export const SITE_URL = "https://offlinestudios.net";
export const DOCS_BASE = "/dispatch/docs";
export const APP_URL = "/dispatch";
export const REPO_URL = "https://github.com/Kareeme246/dispatch";

export type SectionId =
  | "getting-started"
  | "concepts"
  | "guide"
  | "servers"
  | "sandboxes"
  | "automate"
  | "reference";

export interface SectionDefinition {
  readonly id: SectionId;
  readonly label: string;
  readonly directory: string;
  readonly topLevel?: boolean;
  readonly items: readonly string[];
}

export const SECTIONS: readonly SectionDefinition[] = [
  {
    id: "getting-started",
    label: "Getting Started",
    directory: "",
    topLevel: true,
    items: ["index", "installation"],
  },
  {
    id: "concepts",
    label: "Core Concepts",
    directory: "concepts",
    items: [
      "concepts/run-lifecycle",
      "concepts/agent-context",
      "concepts/folder-trust",
    ],
  },
  {
    id: "guide",
    label: "Using Dispatch",
    directory: "guide",
    items: ["guide/tui", "guide/issue-sources", "guide/trace"],
  },
  {
    id: "servers",
    label: "Master & Servers",
    directory: "servers",
    items: ["servers/setup", "servers/architecture"],
  },
  {
    id: "sandboxes",
    label: "Sandboxed Agents",
    directory: "sandboxes",
    items: ["sandboxes/overview", "sandboxes/internals"],
  },
  {
    id: "automate",
    label: "Automate & Extend",
    directory: "automate",
    items: ["automate/cli", "automate/agent-skill", "automate/connectors"],
  },
  {
    id: "reference",
    label: "Reference",
    directory: "reference",
    items: [
      "reference/cli",
      "reference/config",
      "reference/keys",
      "reference/authoring-docs",
    ],
  },
] as const;

export const SECTION_LABELS: Record<SectionId, string> = Object.fromEntries(
  SECTIONS.map((s) => [s.id, s.label]),
) as Record<SectionId, string>;

export type TopNavLink =
  | { readonly label: string; readonly href: string; readonly matchPrefix: string; readonly external?: false }
  | { readonly label: string; readonly href: string; readonly external: true };

export const TOP_NAV_LINKS: readonly TopNavLink[] = [
  { label: "Docs", href: DOCS_BASE, matchPrefix: DOCS_BASE },
  { label: "CLI", href: `${DOCS_BASE}/reference/cli`, matchPrefix: `${DOCS_BASE}/reference/cli` },
  { label: "GitHub", href: REPO_URL, external: true },
];

export type StarlightSidebarItem =
  | { slug: string }
  | { label: string; items: { slug: string }[] };

export function buildStarlightSidebar(): StarlightSidebarItem[] {
  const out: StarlightSidebarItem[] = [];
  for (const section of SECTIONS) {
    if (section.topLevel) {
      for (const slug of section.items) {
        out.push({ slug });
      }
    } else {
      out.push({
        label: section.label,
        items: section.items.map((slug) => ({ slug })),
      });
    }
  }
  return out;
}

export function docUrl(slug: string): string {
  const clean = slug.replace(/^\/+|\/+$/g, "");
  if (!clean || clean === "index") {
    return DOCS_BASE;
  }
  return `${DOCS_BASE}/${clean}`;
}

export function markdownUrl(slug: string): string {
  const clean = slug.replace(/^\/+|\/+$/g, "");
  if (!clean || clean === "index") {
    return `${DOCS_BASE}/index.md`;
  }
  return `${DOCS_BASE}/${clean}.md`;
}
