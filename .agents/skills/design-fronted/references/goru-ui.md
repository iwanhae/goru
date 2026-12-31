# goru UI

Repository-specific constraints and patterns for `web/`. Read this before touching UI code.

## Stack

- React 19 + TypeScript, Vite, no Tailwind and no component library. Styles are hand-written CSS.
- Icons come from `lucide-react`.
- Markdown and code rendering use `react-markdown`, `remark-gfm`, `rehype-highlight`, and `highlight.js`; diffs use `diff`.
- Frontend tests run with `node --test`; lint runs ESLint, Stylelint, and `tsc`.

## Architecture and lint rules

- Layers: `state`, `api`, `hooks`, `components` (with `App.tsx` composing). Layer import rules and a 12-prop component cap are enforced by ESLint; do not bypass them. Network calls belong in `web/src/api/client.ts`; storage, location, and history access belong in `web/src/state/storage.ts`.
- TS files are capped at 400 lines; split by responsibility.
- CSS modules live in `web/src/styles/`, each capped at 400 lines, imported from `index.css` in cascade order:
  `tokens.css`, `base.css`, `layout.css`, `sidebar.css`, `chat.css`, `markdown.css`, `cards.css`, `composer.css`, `popovers.css`, `responsive.css`.
- **CSS comments are forbidden** in this repo. Express intent through class names and tokens.
- **Raw colors are forbidden outside `tokens.css`** — no hex, named colors, or `rgb()/hsl()/oklch()` literals in other stylesheets. Add or adjust a token in `tokens.css`, then reference it with `var(...)`. The lint rule only exempts `tokens.css`.
- Class selectors are kebab-case; a trailing `_suffix` is reserved for highlight.js scopes. Media-query or narrow-screen overrides go in `responsive.css` when they are cross-cutting; keep small component-specific overrides with their module when they fit naturally.
- All CSS rules also pass `stylelint-config-standard`; check `make lint` rather than guessing.

## Tokens

- Theme switch uses the `html.dark` and `html.light` classes on the root; `:root, html.dark` holds the dark palette and `html.light` overrides it. When you add or change a token, update both blocks and verify contrast on both surfaces. Do not introduce `prefers-color-scheme` token rules.
- Token families in `tokens.css`: `--surface-*` (base, l1, l2, elevated, inset, user bubble, composer, backdrop), `--fg-*` (primary, secondary, tertiary, invert, on-accent, accent, ok, danger, warning, diff and syntax colors), `--border-*` and `--input-border-focus`, `--accent-primary*`, `--shadow-*`, `--radius-*`, `--ease-frame`, and layout tokens such as `--chat-max-width`, `--composer-centered-max`, `--user-bubble-max`, `--sidebar-row-height`.
- Follow the purpose-based names already in use; add a new token only when a new semantic role exists, and add it to both themes.
- Raw syntax highlight colors are isolated as `--hljs-*`; diff backgrounds and text use `--diff-*` / `--hljs-*-bg`. Reuse those rather than inventing parallel colors.

## Typography and density

- Root typography: `--sans` (Inter) at 15px/24px, `--mono` (IBM Plex Mono) for code and data. Use the tokens; do not hardcode families.
- Numeric UI such as composer counters, timers, and token counts already uses `tabular-nums` — keep that for any new counters. Chat and markdown content are capped by `--chat-max-width`; keep new long-form text at a readable measure instead of running edge to edge.
- Tool cards and markdown output can contain long paths, URLs, and command output: apply `overflow-wrap: break-word` (or `anywhere`) on containers that must not widen the timeline, and truncate with an escape hatch (title or expandable view).

## Component patterns to respect

- **Popovers**: use the existing dismissal hook (`components/usePopoverDismiss.ts`) and popover CSS module. Set `transform-origin` toward the trigger; reuse the popover surface/shadow tokens. High-frequency menus skip entrance animation.
- **Copy feedback**: reuse `components/CopyButton.tsx` and `useCopyFeedback.ts`; feedback is exposed through a status live region, not color alone.
- **Markdown**: style through existing `markdown.css` hooks and highlight tokens; do not add inline styles or new raw colors.
- **Chat timeline**: messages stream token by token. Avoid animations, shadows, or layout work that re-triggers per chunk; animate only the surface that changed (new row enter, tool card expand) and keep transitions on `transform` and `opacity` where possible. Respect the reduced-motion handling in `responsive.css`.
- **Composer**: auto-growing textarea behavior and counter semantics live in `composer.css` / `Composer.tsx`; preserve keyboard and IME behavior when adjusting.
- **Empty and error states**: follow the existing `EmptyState.tsx` and `ErrorBanner.tsx` patterns; empty states explain what to do and offer one action, errors state the cause and the fix.
- **Sidebar and session rows**: fixed row height via `--sidebar-row-height`; labels truncate with access to the full name.

## Verification

- Run `make lint` after UI changes; it covers Stylelint, ESLint, and type checking. Run `make test` (or `cd web && npm test`) for frontend unit tests.
- To inspect visually: run the backend (`make run` or `./goru` on `:8080`) and `cd web && npm run dev` in another terminal — `/api` proxies to `:8080`. Take a screenshot if a browser tool is available and critique the result; check both wide and narrow widths.
- E2E (`make e2e`) covers only behavior unit tests cannot observe; do not add UI-cosmetic tests there.
