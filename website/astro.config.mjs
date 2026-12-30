// @ts-check
import sitemap from "@astrojs/sitemap";
import starlight from "@astrojs/starlight";
import { defineConfig } from "astro/config";
import {
  DOCS_BASE,
  REPO_URL,
  SITE_URL,
  buildStarlightSidebar,
} from "./src/config/navigation.ts";

export default defineConfig({
  site: SITE_URL,
  base: DOCS_BASE,
  trailingSlash: "never",
  integrations: [
    starlight({
      title: "dispatch",
      description:
        "Documentation for dispatch - controlled orchestration for coding agents on your own machines.",
      favicon: "/favicon.svg",
      disable404Route: false,
      pagefind: true,
      // The page outline lives in Sidebar.astro, under the active page.
      tableOfContents: false,
      editLink: {
        baseUrl: `${REPO_URL}/edit/main/website/`,
      },
      customCss: [
        "@fontsource-variable/instrument-sans",
        "@fontsource/commit-mono/400.css",
        "@fontsource/commit-mono/700.css",
        "./src/styles/tokens.css",
        "./src/styles/editorial.css",
      ],
      expressiveCode: {
        themes: ["kanagawa-wave", "github-light"],
        styleOverrides: {
          borderRadius: "0.75rem",
          borderColor: "var(--dp-docs-rule)",
          borderWidth: "1px",
          codeFontFamily: "var(--dp-docs-mono)",
          codeFontSize: "0.85rem",
          codeLineHeight: "1.6",
          codePaddingBlock: "0.9rem",
          codePaddingInline: "1.1rem",
          frames: {
            shadowColor: "transparent",
            editorTabBarBackground: "var(--dp-docs-surface-raised)",
            editorActiveTabBackground: "var(--dp-docs-surface)",
            terminalTitlebarBackground: "var(--dp-docs-surface-raised)",
            frameBoxShadowCssValue: "none",
          },
        },
      },
      sidebar: buildStarlightSidebar(),
      components: {
        Head: "./src/components/overrides/Head.astro",
        Header: "./src/components/overrides/Header.astro",
        Sidebar: "./src/components/overrides/Sidebar.astro",
        PageTitle: "./src/components/overrides/PageTitle.astro",
      },
    }),
    sitemap(),
  ],
});
