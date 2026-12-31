---
name: design-fronted
description: Design direction and UI craft rules for this repository's React web UI. Use when building, reshaping, polishing, or reviewing any interface under web/ — pages, components, styles, popovers, forms, empty and error states, motion, color tokens, or interface copy. Trigger on "make it look better", "polish this", "redesign", "review my component", or any frontend work even if design is not mentioned.
---

# Frontend Design

Two halves of one workflow: choose a deliberate visual direction, then build it with disciplined craft. Apply the relevant references without narrating each rule to the user.

## Modes

### Building or reshaping UI

1. Read `references/goru-ui.md` first for the stack, CSS architecture, tokens, and lint rules that constrain the work.
2. When the task introduces or reshapes a visual direction (new view, significant layout or component redesign), read `references/art-direction.md`. Produce a short plan — color, type, layout, principles — check it against the brief for generic defaults, then write code.
3. Apply `references/craft-checklist.md` as defaults while writing. Do not announce each rule; let the code already satisfy them.
4. Self-critique before finishing: inspect the result (take a screenshot if a browser is available), remove decoration that does not serve the brief, then run `make lint` and the relevant tests.

### Reviewing UI

1. Read `references/goru-ui.md`, then scan the code against `references/craft-checklist.md` in category order: visual details → motion → typography → color → accessibility → layout → writing. Report only violations, each with the concrete fix and location.
2. Check the direction against `references/art-direction.md`: call out generic, templated choices worth revisiting, limited to the few with real impact.
3. Report by default. If asked to fix, apply the fixes and verify with `make lint`.

## Priority

- The user's explicit instruction wins, including when it asks for a look listed as a default to avoid.
- The repository's established design system, tokens, and component patterns win over skill defaults. Note the deviation once and move on.
- Repository lint rules are never negotiable. In CSS: no comments, no raw colors outside `web/src/styles/tokens.css`, 400-line module cap, kebab-case classes. In TS: 400-line file cap, component props cap, layer import rules. When a checklist rule conflicts with these, follow the lint rule and express intent through naming and structure.

## References

- `references/art-direction.md` — subject-grounded direction, token plan, defaults to avoid, typography, motion, restraint.
- `references/craft-checklist.md` — concrete rules for visual detail, motion, typography, color, accessibility, layout, and microcopy.
- `references/goru-ui.md` — goru's stack, CSS modules, token families, chat UI specifics, and verification commands.

## Attribution

Synthesized and rewritten for this repository from Anthropic's `frontend-design` skill (anthropics/claude-plugins-official) and Tsavsar's `interface-polish` (MIT packaging of rules adapted with permission from the interfaces.dev cheat sheet by Jakub Krehel). Rules are restated and combined, not copied verbatim; each source retains its own license.
