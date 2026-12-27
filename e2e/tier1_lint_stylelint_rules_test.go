//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

const stylelintTokensFix = "Declare the color once in web/src/styles/tokens.css and reference it here with var(--token) so light and dark themes stay consistent."

func assertStylelintMessageContains(t *testing.T, name string, res CmdResult, rule string, message string) {
	t.Helper()
	assertStylelintHasRules(t, name, res, rule)
	if !strings.Contains(res.Combined, message) {
		t.Fatalf("%s: expected stylelint %q message to contain %q, got:\n%s", name, rule, message, res.Combined)
	}
}

func assertStylelintRuleCount(t *testing.T, name string, res CmdResult, rule string, want int) {
	t.Helper()
	assertStylelintHasRules(t, name, res, rule)
	if got := strings.Count(res.Combined, rule); got != want {
		t.Fatalf("%s: expected %d stylelint reports for %q, got %d:\n%s", name, want, rule, got, res.Combined)
	}
}

func TestTier1_WebLint_StylelintRejectsRelativeColorsOutsideTokensCSS(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		css   string
		rules []string
	}{
		{name: "relative_rgb_with_alpha", css: ".probe-box {\n  color: rgb(from var(--fg) r g b / 50%);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_hsl", css: ".probe-box {\n  color: hsl(from var(--fg) h s l);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_hwb", css: ".probe-box {\n  color: hwb(from var(--fg) h w b);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_oklch", css: ".probe-box {\n  color: oklch(from var(--fg) l c h);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_color_function", css: ".probe-box {\n  color: color(from var(--brand) srgb r g b);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_multiline", css: ".probe-box {\n  color: rgb(\n    from var(--fg)\n    r g b\n  );\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_nested", css: ".probe-box {\n  color: rgb(from rgb(from var(--fg) r g b) r g b);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_color_mix_base", css: ".probe-box {\n  color: rgb(from color-mix(in srgb, var(--fg), var(--bg)) r g b);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_light_dark_base", css: ".probe-box {\n  color: rgb(from light-dark(var(--light-fg), var(--dark-fg)) r g b);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_in_custom_property", css: ":root {\n  --probe-derived: rgb(from var(--fg) r g b);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_hex_base", css: ".probe-box {\n  color: rgb(from #fff r g b / 0.5);\n}\n", rules: []string{"goru/no-raw-colors", "color-no-hex"}},
		{name: "relative_named_base", css: ".probe-box {\n  color: hsl(from white h s l);\n}\n", rules: []string{"goru/no-raw-colors", "color-named"}},
		{name: "relative_function_base", css: ".probe-box {\n  color: rgb(from rgb(1 2 3) r g b);\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_hex_channel", css: ".probe-box {\n  color: rgb(from var(--fg) r g #fff);\n}\n", rules: []string{"goru/no-raw-colors", "color-no-hex"}},
		{name: "relative_named_channel", css: ".probe-box {\n  color: rgb(from var(--fg) r g white);\n}\n", rules: []string{"goru/no-raw-colors", "color-named"}},
		{name: "relative_function_channel", css: ".probe-box {\n  color: rgb(from var(--fg) r g rgb(0 0 0));\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "relative_light_dark_base_hex", css: ".probe-box {\n  color: rgb(from light-dark(#fff, var(--fg)) r g b);\n}\n", rules: []string{"goru/no-raw-colors", "color-no-hex"}},
	}

	for _, tc := range cases {
		res := runStylelintStdin(t, "src/styles/chat.css", tc.css)
		assertStylelintHasRules(t, tc.name, res, tc.rules...)
	}

	resRelativeFix := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: rgb(from var(--fg) r g b);\n}\n")
	assertStylelintMessageContains(t, "relative_color_fix_hint", resRelativeFix, "goru/no-raw-colors", "Raw color in \"color\". "+stylelintTokensFix)
}

func TestTier1_WebLint_StylelintRejectsCommentsOversizeAndHexInTokensAndMarkdownCSS(t *testing.T) {
	t.Parallel()
	resTokensComment := runStylelintStdin(t, "src/styles/tokens.css", "/* token note */\n:root {\n  --probe-fg: #fff;\n}\n")
	assertStylelintMessageContains(t, "comment_in_tokens_css", resTokensComment, "goru/no-comments", "Comments are forbidden in CSS.")

	resTokensLines := runStylelintStdin(t, "src/styles/tokens.css", generateCSSLines(401))
	assertStylelintMessageContains(t, "oversize_tokens_css", resTokensLines, "goru/max-lines", "File has 401 lines (maximum 400).")

	resMarkdownComment := runStylelintStdin(t, "src/styles/markdown.css", "/* heading */\n.probe-box {\n  color: var(--fg);\n}\n")
	assertStylelintMessageContains(t, "comment_in_markdown_css", resMarkdownComment, "goru/no-comments", "Comments are forbidden in CSS.")

	resMarkdownLines := runStylelintStdin(t, "src/styles/markdown.css", generateCSSLines(401))
	assertStylelintMessageContains(t, "oversize_markdown_css", resMarkdownLines, "goru/max-lines", "File has 401 lines (maximum 400).")

	resMarkdownHex := runStylelintStdin(t, "src/styles/markdown.css", ".probe-box {\n  color: #fff;\n}\n")
	assertStylelintMessageContains(t, "hex_in_markdown_css", resMarkdownHex, "color-no-hex", "Hex colors are raw colors. "+stylelintTokensFix)
}

func TestTier1_WebLint_StylelintRejectsRawColorEvasions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		file    string
		css     string
		message string
	}{
		{
			name:    "device_cmyk",
			file:    "src/styles/chat.css",
			css:     ".probe-box {\n  color: device-cmyk(0 0 0 1);\n}\n",
			message: `Raw color in "color". ` + stylelintTokensFix,
		},
		{
			name:    "comment_between_the_name_and_the_parenthesis",
			file:    "src/styles/chat.css",
			css:     ".probe-box {\n  color: rgb/**/(0 0 0);\n}\n",
			message: `Raw color in "color". ` + stylelintTokensFix,
		},
		{
			name:    "color_function_inside_a_data_url",
			file:    "src/styles/chat.css",
			css:     ".probe-box {\n  background-image: url(\"data:image/svg+xml,<svg><rect width='4' height='4' fill='rgb(255,0,0)'/></svg>\");\n}\n",
			message: `Raw color in "background-image". ` + stylelintTokensFix,
		},
		{
			name:    "url_encoded_hex_inside_a_data_url",
			file:    "src/styles/chat.css",
			css:     ".probe-box {\n  background-image: url(\"data:image/svg+xml,%3Csvg%3E%3Cpath fill='%23fff'/%3E%3C/svg%3E\");\n}\n",
			message: `Raw color in "background-image". ` + stylelintTokensFix,
		},
		{
			name:    "stylesheet_inside_an_imported_data_url",
			file:    "src/styles/index.css",
			css:     "@import url(\"data:text/css,.probe-box{color:rgb(255,0,0)}\");\n\n.probe-box {\n  color: var(--fg);\n}\n",
			message: `Raw color in "@import". ` + stylelintTokensFix,
		},
		{
			name:    "color_inside_a_container_style_query",
			file:    "src/styles/chat.css",
			css:     "@container style(--probe-accent: rgb(0 0 0)) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n",
			message: `Raw color in "@container". ` + stylelintTokensFix,
		},
		{
			name:    "hex_inside_a_supports_condition",
			file:    "src/styles/chat.css",
			css:     "@supports (color: #fff) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n",
			message: `Raw color in "@supports". ` + stylelintTokensFix,
		},
		{
			name:    "hex_inside_a_container_style_query",
			file:    "src/styles/chat.css",
			css:     "@container style(--probe-accent: #fff) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n",
			message: `Raw color in "@container". ` + stylelintTokensFix,
		},
		{
			name:    "hex_fallback_inside_a_supports_condition",
			file:    "src/styles/chat.css",
			css:     "@supports (color: var(--fg, #abc)) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n",
			message: `Raw color in "@supports". ` + stylelintTokensFix,
		},
	}
	for _, tc := range cases {
		res := runStylelintStdin(t, tc.file, tc.css)
		assertStylelintMessageContains(t, tc.name, res, "goru/no-raw-colors", tc.message)
	}
}

func TestTier1_WebLint_StylelintRejectsRawLiteralInsideColorMixAndLightDark(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		css   string
		rules []string
	}{
		{name: "color_mix_hex", css: ".probe-box {\n  color: color-mix(in srgb, #fff, var(--fg));\n}\n", rules: []string{"color-no-hex"}},
		{name: "color_mix_named", css: ".probe-box {\n  color: color-mix(in srgb, white, var(--fg));\n}\n", rules: []string{"color-named"}},
		{name: "color_mix_function", css: ".probe-box {\n  color: color-mix(in srgb, rgb(0 0 0), var(--fg));\n}\n", rules: []string{"goru/no-raw-colors"}},
		{name: "light_dark_named", css: ".probe-box {\n  color: light-dark(white, var(--fg));\n}\n", rules: []string{"color-named"}},
		{name: "light_dark_function", css: ".probe-box {\n  color: light-dark(var(--fg), rgb(0 0 0));\n}\n", rules: []string{"goru/no-raw-colors"}},
	}

	for _, tc := range cases {
		res := runStylelintStdin(t, "src/styles/chat.css", tc.css)
		assertStylelintHasRules(t, tc.name, res, tc.rules...)
	}

	resHexPair := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: light-dark(#fff, #000);\n}\n")
	assertStylelintRuleCount(t, "light_dark_every_hex_literal_reported", resHexPair, "color-no-hex", 2)
}

func TestTier1_WebLint_StylelintHexColorMessageStatesFixHint(t *testing.T) {
	t.Parallel()
	res := runStylelintStdin(t, "src/styles/chat.css", ":root {\n  --probe-local: #abc;\n}\n")
	assertStylelintMessageContains(t, "hex_in_custom_property_outside_tokens", res, "color-no-hex", "Hex colors are raw colors. "+stylelintTokensFix)
}

func TestTier1_WebLint_StylelintNamedColorMessageStatesFixHint(t *testing.T) {
	t.Parallel()
	res := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: white;\n}\n")
	assertStylelintMessageContains(t, "css_named_fix_hint", res, "color-named", "Named colors are raw colors. "+stylelintTokensFix)
}

func TestTier1_WebLint_StylelintDisableCommentCannotSuppressRawColorFunction(t *testing.T) {
	t.Parallel()
	res := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  /* stylelint-disable-next-line goru/no-raw-colors */\n  color: rgb(1 2 3);\n}\n")
	assertStylelintHasRules(t, "css_disable_raw_color_bypass", res, "goru/no-comments", "goru/no-raw-colors")
}

func TestTier1_WebLint_StylelintCustomRuleMessagesStateTheFix(t *testing.T) {
	t.Parallel()
	resComment := runStylelintStdin(t, "src/styles/chat.css", "/* header */\n.probe-box {\n  color: var(--fg);\n}\n")
	assertStylelintMessageContains(t, "comment_fix", resComment, "goru/no-comments", "Comments are forbidden in CSS. Delete this comment and express intent through class and token naming; fix lint violations at their source instead of suppressing them.")

	resRawFunction := runStylelintStdin(t, "src/styles/chat.css", ".probe-box {\n  color: rgb(10 20 30);\n}\n")
	assertStylelintMessageContains(t, "raw_color_function_fix", resRawFunction, "goru/no-raw-colors", "Raw color in \"color\". "+stylelintTokensFix)

	resLines := runStylelintStdin(t, "src/styles/chat.css", generateCSSLines(401))
	assertStylelintMessageContains(t, "file_lines_fix", resLines, "goru/max-lines", "File has 401 lines (maximum 400). Split it by responsibility under web/src/styles/ and import the new module from web/src/styles/index.css (each module <= 400 lines).")
}

func TestTier1_WebLint_StylelintClassPatternRejectsNonKebabCaseClasses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		selector string
	}{
		{name: "camel_case_class", selector: ".probeBox"},
		{name: "block_element_modifier_class", selector: ".probe-box__title"},
		{name: "leading_underscore_class", selector: "._probe-box"},
	}
	for _, tc := range cases {
		res := runStylelintStdin(t, "src/styles/chat.css", tc.selector+" {\n  color: var(--fg);\n}\n")
		assertStylelintMessageContains(t, tc.name, res, "selector-class-pattern", "Expected class selector to be kebab-case (a trailing _suffix is reserved for highlight.js scopes). Rename the class in the TSX and the stylesheet together.")
	}
}

func TestTier1_WebLint_StylelintLintsRootStylesheets(t *testing.T) {
	t.Parallel()
	resHex := runStylelintStdin(t, "theme.css", ".probe-box {\n  color: #fff;\n}\n")
	assertStylelintMessageContains(t, "hex_in_root_stylesheet", resHex, "color-no-hex", "Hex colors are raw colors. "+stylelintTokensFix)

	resPalette := runStylelintStdin(t, "tokens.css", ":root {\n  --probe-fg: #fff;\n}\n")
	assertStylelintMessageContains(t, "root_palette_is_not_the_token_file", resPalette, "color-no-hex", "Hex colors are raw colors. "+stylelintTokensFix)
}
