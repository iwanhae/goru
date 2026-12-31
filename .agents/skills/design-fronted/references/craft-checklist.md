# Craft Checklist

Concrete rules for building and reviewing UI. While writing code, treat every rule as a default and produce code that already follows it. While reviewing, scan in the category order below and report only violations with their concrete fix.

## Visual details

- **Concentric radii**: inner radius equals outer radius minus the gap between them. A card with a 16px radius and 8px padding gives its inner element an 8px radius; never reuse the parent's radius on a nested element.
- **Optical alignment**: center icons, arrows, and asymmetric glyphs by eye; a 1–2px adjustment is usually needed.
- **Button padding with icons**: trim padding slightly on the icon side, since the icon carries visual weight the text does not.
- **Elevation with layered shadows**: stack two or three shadow layers (a tight low-opacity ring plus softer, larger shadows) instead of a flat 1px border. Define the shadow once as a token in `tokens.css`.
- **Hairline outline on images**: add `outline: 1px solid rgb(0 0 0 / 8%); outline-offset: -1px` (use white at 8% in dark mode) so light images do not bleed into light backgrounds.
- **Icon stroke matches text weight**: an icon beside medium-weight text should read at a similar stroke weight; mismatched thin icons look off.

## Motion

- **Animate from the trigger**: set `transform-origin` toward the control that opened the surface (a menu opening below-left of its button gets `transform-origin: top right`).
- **High-frequency surfaces skip the entrance**: context menus and similar frequently reopened panels appear instantly and animate only on exit.
- **Exits are subtler than entrances**: move a shorter distance on exit, fade opacity, and add a small blur around 4px; do not mirror the entrance exactly.
- **Never `transition: all`**: name each property, for example `transition: background-color 150ms ease, color 150ms ease`.
- **Press feedback**: buttons scale to roughly 0.95–0.98 on `:active` with a 200ms ease-out transition.
- **Icon swaps crossfade**: the new icon scales from 0.25 to 1 and unblurs from 4px while the old one reverses; do not hard-swap.
- **Transitions for interactions, keyframes for sequences**: transitions can reverse mid-flight; use keyframes only for one-shot sequences.
- **Kill transitions during theme switches**: disable transitions while toggling light/dark so many properties do not animate at once.
- **Fix 1–2px jitter with `will-change: transform`** only where an element visibly shifts while animating (common on iOS Safari); do not apply it preemptively everywhere.
- **Stagger entrances in small groups** rather than one giant block or every element individually, and only when intentional.
- **No animations on page load** unless intentional; guard mount animations so a refresh does not replay every transition.
- **Frequent feedback is instant**: hover color changes and similar high-frequency states use zero or near-zero duration.

## Typography

- **Only `.woff2` on the web**; never ship `.ttf` or `.otf`, and use `.woff` only as a legacy fallback.
- **`font-variant-numeric: tabular-nums`** for timers, counters, token counts, prices, and table columns so digits do not shift layout. Skip it for monospace text.
- **Measure of 60–75 characters** for long-form text; cap with `max-width` such as `65ch`.
- **`text-wrap: balance` on headings** and **`text-wrap: pretty` on short descriptions**; not on long body text.
- **Contain overflow**: `overflow-wrap: break-word` keeps long URLs, paths, IDs, and keys inside their container; `white-space: nowrap` keeps short labels and badges from wrapping.
- **Root font smoothing**: `-webkit-font-smoothing: antialiased` and `-moz-osx-font-smoothing: grayscale` on the root layout.
- **Store text in normal case, transform with CSS**: apply `text-transform: uppercase` in styles only when display casing is truly wanted.
- **Smart punctuation**: curly quotes, en dash for ranges, em dash for asides, real ellipsis. The user's own writing preference wins for content they publish.
- **Clean underlines**: `text-underline-position: from-font` with `text-decoration-skip-ink: auto`.
- **Truncation needs an escape hatch**: anything cut with an ellipsis must be readable in full via tooltip or an expanded view.

## Color

- **Every palette step earns its place**: map each step to a purpose (page background, hover, border, solid fill, body text) and delete unused steps.
- **Semantic tokens in components, never primitives**: components reference meaning-level tokens such as `--fg-secondary`, never a raw hue ramp. Primitives feed tokens; tokens feed components.
- **Name tokens by purpose, not appearance or location**: avoid names tied to a specific blue or to one sidebar; they break when the theme or layout changes.
- **Reserve accent naming for brand color**: keep text hierarchy (`--fg-primary`, `--fg-secondary`, ...) separate from the accent family (`--accent-primary`).
- **Measure contrast against the immediate background**: text on a card is checked against the card surface, not the page behind it.
- **Dark mode gets its own palette**: do not invert the light palette; shadows, saturation, and hierarchy behave differently on dark surfaces.
- **One theming mechanism**: this repo themes through the `html.dark` / `html.light` classes in `tokens.css`; do not mix in `prefers-color-scheme` rules for tokens.

## Accessibility

- **Native elements first**: `<button>` for actions, `<a href>` for navigation. A clickable `<div>` loses middle-click, context menus, focus, and screen reader semantics.
- **Style `:focus-visible`, not `:focus`**: never remove the outline without a visible replacement.
- **`tabindex` only ever 0 or -1**; positive values scramble focus order.
- **Icon-only buttons get `aria-label`**; never put `aria-hidden="true"` on a focusable element.
- **Alt text describes purpose and content**; decorative images get empty `alt=""`.
- **Every input gets a visible `<label>`**: placeholders are not labels. Set `type` and `inputmode` so touch keyboards match the expected input.
- **Never block paste**; people paste passwords, tokens, and codes.
- **Form validation pattern**: keep submit enabled until the request starts; validate on submit; mark invalid fields `aria-invalid="true"`; connect error text with `aria-describedby`; move focus to the first invalid field.
- **Hit areas at least 24×24px**, targeting 44×44 on touch and 40×40 on desktop, and never overlapping.
- **`pointer-events: none` on decorative layers** (glows, gradients, overlays) so they never swallow clicks.
- **Hover styles inside `@media (hover: hover)`**: on touch screens sticky `:hover` makes items look selected.
- **Respect reduced motion**: wrap animations in `@media (prefers-reduced-motion: no-preference)` or neutralize them, matching the existing approach in `responsive.css`.
- **Live region roles**: `role="status"` for routine updates, `role="alert"` only for urgent errors.
- **Never rely on color alone for status**: pair it with an icon, label, or underline.
- **Skip link first**: the skip-to-content link is the first tab stop; add `scroll-margin-top` to headings so anchor jumps do not land flush against the viewport edge.

## Layout

- **Group spacing at least twice item spacing**: if items inside a group sit 8px apart, groups sit at least 16px apart. Proximity communicates grouping.

## Writing (microcopy)

- **Buttons start with a verb**: "Save draft", "Delete project" — not "OK" or a bare "Yes".
- **Confirmation buttons state the outcome**: pair "Delete project" with "Cancel", not "Yes" / "No".
- **One continue label per flow**: pick "Continue" or "Next" and reuse it across steps instead of rotating synonyms.
- **Links describe their destination**: "Read the docs", never "Click here".
- **One capitalization style everywhere**: sentence case is the safest default for buttons, headings, and labels.
- **Toggles are labeled by their on-state**: "Send read receipts", never "Disable read receipts".
- **Empty states explain and offer one action**: say what belongs there and give one starter action, not just "No results."
- **Address the reader as "you"**: "You'll receive an email", never "The user will receive an email."
