# Contributing to Dispatch Docs

This workspace (`website/`) is the single source of truth for Dispatch's documentation, built with Astro + Starlight and published to `https://offlinestudios.net/dispatch/docs`.

## Local development

```sh
cd website
pnpm install
pnpm dev
```

## Adding a new page

1. Scaffold a schema-valid page:

   ```sh
   pnpm new:doc concepts my-topic "My Topic"
   ```

2. Add `"concepts/my-topic"` to the matching section in `src/config/navigation.ts`.
3. Author content using the standardized components in `src/components/docs`:
   - `Terminal` — command prompts + dimmed output with command-only copy
   - `TablePanel` — squircle table panels with wide-viewport breakout
   - `Callout` — `note`, `tip`, `warning`, `danger` editorial callouts
   - `Tabs` / `TabItem` — synced multi-option panels
   - `KeyCombo` — TUI-style keycaps
   - `ApiDisclosure` — collapsible reference entries with typed badges
   - `StatusBadge` — Dispatch run lifecycle status pills
4. Validate types, build, internal links, anchors, and `.md` alternates:

   ```sh
   pnpm run check
   ```

## Standards

- Never hardcode hex/RGB colors inside components or pages; use `--dp-docs-*` tokens in `src/styles/tokens.css`.
- Every page automatically gets a raw Markdown endpoint (`/dispatch/docs/<slug>.md`) and is indexed in `/dispatch/docs/llms.txt`.
