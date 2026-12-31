# Art Direction

Approach the work as a design lead at a studio known for giving each client a distinct identity. The client has already rejected templated proposals and expects deliberate, specific choices about palette, typography, and layout. Take aesthetic risk when the brief justifies it.

## Ground the design in the subject

goru is a local AI agent harness: a single-binary server with a streaming chat timeline, tool-call cards, session history, model and context metadata, and a composer. Its users run coding and shell tasks locally and read dense output for long stretches. That subject — a quiet, dense developer tool that stays out of the way of text and tool output — is where direction comes from.

If the task does not state the audience or the job of the screen, state your assumption in one line before designing.

## Plan before coding

For any new view or major reshuffle, write a compact plan first:

- **Color**: 4–6 named hex values describing the core palette. Start from the existing `tokens.css` families (`--surface-*`, `--fg-*`, `--border-*`, `--accent-*`) and extend them; do not replace the theme wholesale unless asked.
- **Type**: families and their roles. goru already uses `--sans` (Inter) and `--mono` (IBM Plex Mono); vary size, weight, spacing, and measure before reaching for a new family.
- **Layout**: one-sentence concept plus a small ASCII wireframe to compare options. Say whether content is left-, center-, or right-aligned and why.
- **Principles**: what makes this screen specific to goru rather than a generic chat dashboard.

Review the plan against the brief before building: would the same prompt on any similar product produce this plan? If a part looks like your default, revise it, say what changed and why, then code.

## Defaults to avoid

These looks are legitimate for some briefs, but they appear regardless of subject and read as generated. Where the brief pins a direction, follow it; where an axis is free, do not spend that freedom here.

- Warm cream background with a high-contrast serif display and a terracotta or clay accent.
- Near-black background with a single acid-green or vermilion accent.
- Broadsheet layout: hairline rules, zero border radius, dense newspaper columns.
- SaaS card kit: identical rounded cards for every piece of content, one radius for all hierarchy levels, the same soft grey shadow under each, gradient washes as decoration.
- Template chrome: a tracked-out all-caps eyebrow above every heading, meta strings joined with middle dots, `WORD — fragment` labels, tinted near-black standing in for true black, monospace for small labels, `→` appended to links and buttons.

The current goru tokens are a dark-first, neutral warm-grey developer-tool palette with a blue accent. Treat them as the established client system: keep them unless the brief explicitly asks for a new theme.

## Typography

- One or two families total; if two, make their roles clearly distinct (sans for UI, mono for code and numeric data).
- Set a deliberate type scale and weight range. Do not add a display face just to make a heading feel designed.
- Keep long-form line length at 60–75 characters; cap the measure with `max-width`, for example `65ch`. Headings can run shorter.
- Avoid default tells: accenting a single word in a heading with italic, bold, or color; all-caps labels; decorative labels above content.
- Let type carry personality through scale, spacing, and weight rather than decoration.

## Structure and motion

- Structural devices — borders, dividers, labels, numbering — must encode real information. Use numbered markers only when the content truly is a sequence.
- Use non-user-triggered motion sparingly for one orchestrated moment, not scattered fade-and-slide entrances on every section or hover transition on every card. Motion that answers a user action (opening, expanding, confirming, streaming) is welcome when it clarifies what changed.
- Keep the chat timeline calm: streaming content updates constantly, so avoid decorative motion that competes with it or re-animates existing rows.

## Writing as design material

- Words exist to make the interface easier to understand and use; treat copy with the same intentionality as spacing and color.
- Write from the user's side: name things by what people recognize ("notifications", not "webhook configuration") and describe what something does plainly.
- Use active voice and sentence case. A button names its outcome ("Save changes"); the resulting status reuses the same vocabulary ("Saved").
- Treat errors and empty screens as direction, not mood. Errors say what went wrong and how to fix it without apologizing or being vague. An empty screen explains what belongs there and offers one starting action.
- Keep tone plain and conversational: verbs first, no filler, one job per written element.

## Restraint and critique

- Spend boldness in one place. Let one element be memorable and keep everything around it quiet. Before finishing, remove one accessory.
- Build to the quality floor without announcing it: responsive to narrow widths, visible keyboard focus, reduced motion respected, accessible contrast, sensible light and dark themes.
- Critique your own output while building. Take a screenshot when a browser is available; a picture catches spacing and contrast problems that reading CSS does not.
