import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import stylelint from 'stylelint';

const TOKENS_FIX =
  'Declare the color once in web/src/styles/tokens.css and reference it here with var(--token) so light and dark themes stay consistent.';
const NO_COMMENTS_FIX =
  'Comments are forbidden in CSS. Delete this comment and express intent through class and token naming; fix lint violations at their source instead of suppressing them.';
const HEX_COLOR_FIX = `Hex colors are raw colors. ${TOKENS_FIX}`;
const NAMED_COLOR_FIX = `Named colors are raw colors. ${TOKENS_FIX}`;
const RAW_COLOR_FIX = `Raw color in "color". ${TOKENS_FIX}`;
const MAX_LINES_FIX =
  'File has 401 lines (maximum 400). Split it by responsibility under web/src/styles/ and import the new module from web/src/styles/index.css (each module <= 400 lines).';
const CLASS_PATTERN_FIX =
  'Expected class selector to be kebab-case (a trailing _suffix is reserved for highlight.js scopes). Rename the class in the TSX and the stylesheet together.';

const webDir = path.resolve(import.meta.dirname, '..');
const CHAT = 'src/styles/chat.css';
const TOKENS = 'src/styles/tokens.css';
const MARKDOWN = 'src/styles/markdown.css';

type FailCase = [name: string, file: string, css: string, rule: string, messagePart?: string];
type PassCase = [name: string, file: string, css: string];

const lintCss = async (file: string, code: string) => {
  const result = await stylelint.lint({
    code,
    codeFilename: path.join(webDir, file),
    cwd: webDir,
  });
  return result.results[0].warnings;
};

type Warning = Awaited<ReturnType<typeof lintCss>>[number];

const assertWarning = (
  name: string,
  file: string,
  warnings: Warning[],
  rule: string,
  messagePart?: string,
): void => {
  const matched = warnings.some(
    (warning) =>
      warning.rule === rule && (messagePart === undefined || warning.text.includes(messagePart)),
  );
  assert.ok(
    matched,
    `${name} (${file}): expected ${rule}${messagePart ? ` matching ${JSON.stringify(messagePart)}` : ''}, got ${JSON.stringify(warnings)}`,
  );
};

const expectRule = async (
  name: string,
  file: string,
  code: string,
  rule: string,
  messagePart?: string,
): Promise<void> => {
  assertWarning(name, file, await lintCss(file, code), rule, messagePart);
};

const expectRules = async (
  name: string,
  file: string,
  code: string,
  rules: string[],
): Promise<Warning[]> => {
  const warnings = await lintCss(file, code);
  for (const rule of rules) assertWarning(name, file, warnings, rule);
  return warnings;
};

const expectPass = async (name: string, file: string, code: string): Promise<void> => {
  const warnings = await lintCss(file, code);
  assert.deepEqual(
    warnings,
    [],
    `${name} (${file}): expected stylelint to pass, got ${JSON.stringify(warnings)}`,
  );
};

const fails = async (cases: FailCase[]): Promise<void> => {
  for (const [name, file, css, rule, messagePart] of cases) {
    await expectRule(name, file, css, rule, messagePart);
  }
};

const passes = async (cases: PassCase[]): Promise<void> => {
  for (const [name, file, css] of cases) await expectPass(name, file, css);
};

const cssLines = (totalLines: number): string =>
  `:root {\n${Array.from({ length: totalLines - 2 }, (_, index) => `  --p-${index + 1}: 1px;`).join('\n')}\n}\n`;

const relativeColorCases: [name: string, css: string, rules: string[]][] = [
  ['relative_rgb_with_alpha', '.probe-box {\n  color: rgb(from var(--fg) r g b / 50%);\n}\n', ['goru/no-raw-colors']],
  ['relative_hsl', '.probe-box {\n  color: hsl(from var(--fg) h s l);\n}\n', ['goru/no-raw-colors']],
  ['relative_hwb', '.probe-box {\n  color: hwb(from var(--fg) h w b);\n}\n', ['goru/no-raw-colors']],
  ['relative_oklch', '.probe-box {\n  color: oklch(from var(--fg) l c h);\n}\n', ['goru/no-raw-colors']],
  ['relative_color_function', '.probe-box {\n  color: color(from var(--brand) srgb r g b);\n}\n', ['goru/no-raw-colors']],
  ['relative_multiline', '.probe-box {\n  color: rgb(\n    from var(--fg)\n    r g b\n  );\n}\n', ['goru/no-raw-colors']],
  ['relative_nested', '.probe-box {\n  color: rgb(from rgb(from var(--fg) r g b) r g b);\n}\n', ['goru/no-raw-colors']],
  ['relative_color_mix_base', '.probe-box {\n  color: rgb(from color-mix(in srgb, var(--fg), var(--bg)) r g b);\n}\n', ['goru/no-raw-colors']],
  ['relative_light_dark_base', '.probe-box {\n  color: rgb(from light-dark(var(--light-fg), var(--dark-fg)) r g b);\n}\n', ['goru/no-raw-colors']],
  ['relative_in_custom_property', ':root {\n  --probe-derived: rgb(from var(--fg) r g b);\n}\n', ['goru/no-raw-colors']],
  ['relative_hex_base', '.probe-box {\n  color: rgb(from #fff r g b / 50%);\n}\n', ['goru/no-raw-colors', 'color-no-hex']],
  ['relative_named_base', '.probe-box {\n  color: hsl(from white h s l);\n}\n', ['goru/no-raw-colors', 'color-named']],
  ['relative_function_base', '.probe-box {\n  color: rgb(from rgb(1 2 3) r g b);\n}\n', ['goru/no-raw-colors']],
  ['relative_hex_channel', '.probe-box {\n  color: rgb(from var(--fg) r g #fff);\n}\n', ['goru/no-raw-colors', 'color-no-hex']],
  ['relative_named_channel', '.probe-box {\n  color: rgb(from var(--fg) r g white);\n}\n', ['goru/no-raw-colors', 'color-named']],
  ['relative_function_channel', '.probe-box {\n  color: rgb(from var(--fg) r g rgb(0 0 0));\n}\n', ['goru/no-raw-colors']],
  ['relative_light_dark_base_hex', '.probe-box {\n  color: rgb(from light-dark(#fff, var(--fg)) r g b);\n}\n', ['goru/no-raw-colors', 'color-no-hex']],
];

test('Stylelint rejects relative colors outside tokens.css and states the token fix hint', async () => {
  for (const [index, [name, css, rules]] of relativeColorCases.entries()) {
    const warnings = await expectRules(name, CHAT, css, rules);
    if (index === 0) {
      assertWarning(name, CHAT, warnings, 'goru/no-raw-colors', RAW_COLOR_FIX);
    }
  }
});

test('Stylelint rejects raw color literals inside color-mix and light-dark', async () => {
  await expectRules('color_mix_hex', CHAT, '.probe-box {\n  color: color-mix(in srgb, #fff, var(--fg));\n}\n', ['color-no-hex']);
  await expectRules('color_mix_named', CHAT, '.probe-box {\n  color: color-mix(in srgb, white, var(--fg));\n}\n', ['color-named']);
  await expectRules('color_mix_function', CHAT, '.probe-box {\n  color: color-mix(in srgb, rgb(0 0 0), var(--fg));\n}\n', ['goru/no-raw-colors']);
  await expectRules('light_dark_named', CHAT, '.probe-box {\n  color: light-dark(white, var(--fg));\n}\n', ['color-named']);
  await expectRules('light_dark_function', CHAT, '.probe-box {\n  color: light-dark(var(--fg), rgb(0 0 0));\n}\n', ['goru/no-raw-colors']);
  const warnings = await lintCss(CHAT, '.probe-box {\n  color: light-dark(#fff, #000);\n}\n');
  const hexWarnings = warnings.filter((warning) => warning.rule === 'color-no-hex');
  assert.equal(hexWarnings.length, 2, `expected every hex literal reported, got ${JSON.stringify(warnings)}`);
});

test('Stylelint rejects raw color evasions in declarations and at-rules', async () => {
  await fails([
    ['device_cmyk', CHAT, '.probe-box {\n  color: device-cmyk(0 0 0 1);\n}\n', 'goru/no-raw-colors'],
    ['comment_between_name_and_paren', CHAT, '.probe-box {\n  color: rgb/**/(0 0 0);\n}\n', 'goru/no-raw-colors'],
    ['color_function_in_data_url', CHAT, '.probe-box {\n  background-image: url("data:image/svg+xml,<svg><rect width=\'4\' height=\'4\' fill=\'rgb(255,0,0)\'/></svg>");\n}\n', 'goru/no-raw-colors'],
    ['url_encoded_hex_in_data_url', CHAT, '.probe-box {\n  background-image: url("data:image/svg+xml,%3Csvg%3E%3Cpath fill=\'%23fff\'/%3E%3C/svg%3E");\n}\n', 'goru/no-raw-colors'],
    ['stylesheet_in_imported_data_url', 'src/styles/index.css', '@import url("data:text/css,.probe-box{color:rgb(255,0,0)}");\n\n.probe-box {\n  color: var(--fg);\n}\n', 'goru/no-raw-colors'],
    ['color_in_container_style_query', CHAT, '@container style(--probe-accent: rgb(0 0 0)) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n', 'goru/no-raw-colors'],
    ['hex_in_supports_condition', CHAT, '@supports (color: #fff) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n', 'goru/no-raw-colors'],
    ['hex_in_container_style_query', CHAT, '@container style(--probe-accent: #fff) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n', 'goru/no-raw-colors'],
    ['hex_fallback_in_supports_condition', CHAT, '@supports (color: var(--fg, #abc)) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n', 'goru/no-raw-colors'],
  ]);
});

test('Stylelint rejects comments and disable directives instead of letting them suppress findings', async () => {
  await fails([
    ['comment_in_chat_css', CHAT, '/* header */\n.probe-box {\n  color: var(--fg);\n}\n', 'goru/no-comments', NO_COMMENTS_FIX],
    ['comment_in_tokens_css', TOKENS, '/* token note */\n:root {\n  --probe-fg: #fff;\n}\n', 'goru/no-comments'],
    ['comment_in_markdown_css', MARKDOWN, '/* heading */\n.probe-box {\n  color: var(--fg);\n}\n', 'goru/no-comments'],
  ]);
  await expectRules('disable_cannot_suppress_raw_color', CHAT, '.probe-box {\n  /* stylelint-disable-next-line goru/no-raw-colors */\n  color: rgb(1 2 3);\n}\n', ['goru/no-comments', 'goru/no-raw-colors']);
  await expectRules('disable_cannot_suppress_hex', CHAT, '.probe-box {\n  /* stylelint-disable-next-line color-no-hex */\n  color: #112233;\n}\n', ['goru/no-comments', 'color-no-hex']);
});

test('Stylelint hex, named, and raw color rules state the token fix hints', async () => {
  await fails([
    ['hex_in_custom_property', CHAT, ':root {\n  --probe-local: #abc;\n}\n', 'color-no-hex', HEX_COLOR_FIX],
    ['raw_hex_in_chat_css', CHAT, '.probe-box {\n  color: #112233;\n}\n', 'color-no-hex'],
    ['raw_named_color', CHAT, '.probe-box {\n  color: white;\n}\n', 'color-named', NAMED_COLOR_FIX],
    ['raw_rgb_function', CHAT, '.probe-box {\n  color: rgb(10 20 30);\n}\n', 'goru/no-raw-colors'],
  ]);
});

test('Stylelint caps CSS files at 400 physical lines including carriage-return-separated lines', async () => {
  await expectPass('css_exact_400', 'src/styles/exact.css', cssLines(400));
  await expectRule('css_over_401', 'src/styles/exact.css', cssLines(401), 'goru/max-lines', MAX_LINES_FIX);
  await expectPass('css_cr_separated_400', 'src/styles/exact.css', cssLines(400).replaceAll('\n', '\r'));
  await expectRule('css_cr_separated_401', 'src/styles/exact.css', cssLines(401).replaceAll('\n', '\r'), 'goru/max-lines');
  await fails([
    ['oversize_tokens_css', TOKENS, cssLines(401), 'goru/max-lines'],
    ['oversize_markdown_css', MARKDOWN, cssLines(401), 'goru/max-lines'],
  ]);
});

test('Stylelint enforces kebab-case classes while allowing highlight.js scopes', async () => {
  await fails([
    ['camel_case_class', CHAT, '.probeBox {\n  color: var(--fg);\n}\n', 'selector-class-pattern', CLASS_PATTERN_FIX],
    ['block_element_modifier_class', CHAT, '.probe-box__title {\n  color: var(--fg);\n}\n', 'selector-class-pattern'],
    ['leading_underscore_class', CHAT, '._probe-box {\n  color: var(--fg);\n}\n', 'selector-class-pattern'],
  ]);
  await passes([
    ['kebab_case_classes', MARKDOWN, '.probe-box,\n.probe-box-title2,\n.hljs-keyword .hljs-literal {\n  color: var(--fg);\n}\n'],
    ['highlight_js_scope_suffixes', MARKDOWN, '.hljs-title.function_,\n.hljs-title.class_ {\n  color: var(--hljs-fg);\n}\n'],
  ]);
});

test('Stylelint checks markdown and root stylesheets unless they are the tokens file', async () => {
  await fails([
    ['hex_in_markdown_css', MARKDOWN, '.probe-box {\n  color: #fff;\n}\n', 'color-no-hex'],
    ['hex_in_root_stylesheet', 'theme.css', '.probe-box {\n  color: #fff;\n}\n', 'color-no-hex'],
    ['root_palette_is_not_the_tokens_file', 'tokens.css', ':root {\n  --probe-fg: #fff;\n}\n', 'color-no-hex'],
  ]);
  await passes([['token_only_root_stylesheet', 'theme.css', '.probe-box {\n  color: var(--fg);\n  background-color: var(--bg);\n}\n']]);
});

test('Stylelint allows raw and relative colors only inside src/styles/tokens.css', async () => {
  await passes([
    ['relative_rgb_in_tokens_css', TOKENS, '.probe-box {\n  color: rgb(from var(--fg) r g b / 50%);\n}\n'],
    ['relative_nested_in_tokens_css', TOKENS, '.probe-box {\n  color: rgb(from rgb(from var(--fg) r g b) r g b);\n}\n'],
    ['relative_custom_property_in_tokens_css', TOKENS, ':root {\n  --probe-derived: rgb(from var(--fg) r g b);\n}\n'],
    ['every_raw_color_form_in_tokens_css', TOKENS, ':root {\n  --probe-bg: #123;\n  --probe-fg: #fff;\n  --probe-named: white;\n  --probe-overlay: rgb(0 0 0 / 50%);\n  --probe-accent: hsl(210deg 50% 40%);\n  --probe-relative: rgb(from #fff r g b);\n  --probe-derived: rgb(from var(--probe-fg) r g b);\n}\n'],
    ['color_mix_tokens', CHAT, '.probe-box {\n  color: color-mix(in srgb, var(--fg) 40%, var(--bg));\n}\n'],
    ['color_mix_transparent', CHAT, '.probe-box {\n  border-color: color-mix(in srgb, var(--fg-accent) 40%, transparent);\n}\n'],
    ['light_dark_tokens', CHAT, '.probe-box {\n  color: light-dark(var(--light-fg), var(--dark-fg));\n}\n'],
  ]);

  const sheets = fs.readdirSync(path.join(webDir, 'src/styles')).filter((name) => name.endsWith('.css') && name !== 'tokens.css');
  assert.ok(sheets.length > 0, 'expected at least one stylesheet other than tokens.css');
  const rawForms = '.probe-box {\n  color: #fff;\n  border-color: white;\n  outline-color: rgb(0 0 0);\n}\n';
  for (const sheet of sheets) {
    await expectRules(`token_override_covers_only_tokens_${sheet}`, `src/styles/${sheet}`, rawForms, ['color-no-hex', 'color-named', 'goru/no-raw-colors']);
  }
});

test('Stylelint ignores fragments, remote URLs, and colorless data URLs or content strings', async () => {
  await passes([
    ['fragment_reference_and_content_string', CHAT, '.probe-box {\n  color: var(--fg);\n  mask: url("#fade");\n  content: \'#abc\';\n}\n'],
    ['remote_url_with_hex_looking_fragment', CHAT, '.probe-box {\n  mask-image: url("https://example.com/icons.svg#fade");\n  color: var(--fg);\n}\n'],
    ['data_url_without_color', CHAT, '.probe-box {\n  background-image: url("data:image/svg+xml,%3Csvg xmlns=\'http://www.w3.org/2000/svg\'%3E%3Cpath fill=\'currentColor\'/%3E%3C/svg%3E");\n  color: var(--fg);\n}\n'],
    ['at_rule_with_remote_url_fragment', CHAT, '@supports (mask: url("https://example.com/icons.svg#fade")) {\n  .probe-box {\n    mask: url("https://example.com/icons.svg#fade");\n  }\n}\n'],
    ['at_rule_without_color', CHAT, '@supports (display: grid) and (selector(a:hover)) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n'],
    ['non_data_url_with_color_like_name', CHAT, '.probe-box {\n  background-image: url("https://example.com/color(1).png");\n  color: var(--fg);\n}\n'],
    ['quoted_content_string_with_color_like_text', CHAT, '.probe-box {\n  content: "rgb(1,2,3)";\n  color: var(--fg);\n}\n'],
    ['at_rule_with_non_data_url_color_like_name', CHAT, '@supports (background-image: url("https://example.com/color(1).png")) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n'],
  ]);
});
