//go:build e2e

package e2e

import (
	"os"
	"path"
	"path/filepath"
	"testing"
)

func TestTier2_WebLint_StylelintTokenOverrideCoversOnlyTokensCSS(t *testing.T) {
	t.Parallel()
	sheets, err := os.ReadDir(filepath.Join(findRepoRoot(t), "web", "src", "styles"))
	if err != nil {
		t.Fatalf("read web/src/styles: %v", err)
	}
	const rawForms = ".probe-box {\n  color: #fff;\n  border-color: white;\n  outline-color: rgb(0 0 0);\n}\n"
	checked := 0
	for _, sheet := range sheets {
		name := sheet.Name()
		if path.Ext(name) != ".css" || name == "tokens.css" {
			continue
		}
		checked++
		res := runStylelintStdin(t, "src/styles/"+name, rawForms)
		assertStylelintHasRules(t, name, res, "color-no-hex", "color-named", "goru/no-raw-colors")
	}
	if checked == 0 {
		t.Fatalf("expected at least one stylesheet other than tokens.css under web/src/styles")
	}
}

func TestTier2_WebLint_StylelintIgnoresFragmentsRemoteUrlsAndColorlessDataUrls(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		css  string
	}{
		{
			name: "fragment_reference_and_content_string",
			css:  ".probe-box {\n  color: var(--fg);\n  mask: url(\"#fade\");\n  content: '#abc';\n}\n",
		},
		{
			name: "remote_url_with_a_hex_looking_fragment",
			css:  ".probe-box {\n  mask-image: url(\"https://example.com/icons.svg#fade\");\n  color: var(--fg);\n}\n",
		},
		{
			name: "data_url_without_a_color",
			css:  ".probe-box {\n  background-image: url(\"data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'%3E%3Cpath fill='currentColor'/%3E%3C/svg%3E\");\n  color: var(--fg);\n}\n",
		},
		{
			name: "at_rule_with_a_remote_url_fragment",
			css:  "@supports (mask: url(\"https://example.com/icons.svg#fade\")) {\n  .probe-box {\n    mask: url(\"https://example.com/icons.svg#fade\");\n  }\n}\n",
		},
		{
			name: "at_rule_without_a_color",
			css:  "@supports (display: grid) and (selector(a:hover)) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n",
		},
		{
			name: "non_data_url_with_a_color_like_name",
			css:  ".probe-box {\n  background-image: url(\"https://example.com/color(1).png\");\n  color: var(--fg);\n}\n",
		},
		{
			name: "quoted_content_string_with_color_like_text",
			css:  ".probe-box {\n  content: \"rgb(1,2,3)\";\n  color: var(--fg);\n}\n",
		},
		{
			name: "at_rule_with_a_non_data_url_color_like_name",
			css:  "@supports (background-image: url(\"https://example.com/color(1).png\")) {\n  .probe-box {\n    color: var(--fg);\n  }\n}\n",
		},
	}
	for _, tc := range cases {
		res := runStylelintStdin(t, "src/styles/chat.css", tc.css)
		assertStylelintPasses(t, tc.name, res)
	}
}

func TestTier2_WebLint_StylelintAllowsRelativeColorsInsideTokensCSS(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		css  string
	}{
		{name: "relative_rgb_with_alpha", css: ".probe-box {\n  color: rgb(from var(--fg) r g b / 50%);\n}\n"},
		{name: "relative_hsl", css: ".probe-box {\n  color: hsl(from var(--fg) h s l);\n}\n"},
		{name: "relative_hwb", css: ".probe-box {\n  color: hwb(from var(--fg) h w b);\n}\n"},
		{name: "relative_oklch", css: ".probe-box {\n  color: oklch(from var(--fg) l c h);\n}\n"},
		{name: "relative_color_function", css: ".probe-box {\n  color: color(from var(--brand) srgb r g b);\n}\n"},
		{name: "relative_multiline", css: ".probe-box {\n  color: rgb(\n    from var(--fg)\n    r g b\n  );\n}\n"},
		{name: "relative_nested", css: ".probe-box {\n  color: rgb(from rgb(from var(--fg) r g b) r g b);\n}\n"},
		{name: "relative_color_mix_base", css: ".probe-box {\n  color: rgb(from color-mix(in srgb, var(--fg), var(--bg)) r g b);\n}\n"},
		{name: "relative_light_dark_base", css: ".probe-box {\n  color: rgb(from light-dark(var(--light-fg), var(--dark-fg)) r g b);\n}\n"},
		{name: "relative_in_custom_property", css: ":root {\n  --probe-derived: rgb(from var(--fg) r g b);\n}\n"},
	}

	for _, tc := range cases {
		res := runStylelintStdin(t, "src/styles/tokens.css", tc.css)
		assertStylelintPasses(t, tc.name, res)
	}
}

func TestTier2_WebLint_StylelintAllowsTokenOnlyColorMixAndLightDark(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		css  string
	}{
		{name: "color_mix_tokens", css: ".probe-box {\n  color: color-mix(in srgb, var(--fg) 40%, var(--bg));\n}\n"},
		{name: "color_mix_transparent", css: ".probe-box {\n  border-color: color-mix(in srgb, var(--fg-accent) 40%, transparent);\n}\n"},
		{name: "light_dark_tokens", css: ".probe-box {\n  color: light-dark(var(--light-fg), var(--dark-fg));\n}\n"},
	}

	for _, tc := range cases {
		res := runStylelintStdin(t, "src/styles/chat.css", tc.css)
		assertStylelintPasses(t, tc.name, res)
	}
}

func TestTier2_WebLint_StylelintColorNoHexAllowsEveryRawColorFormInsideTokensCSS(t *testing.T) {
	t.Parallel()
	paletteCSS := ":root {\n  --probe-bg: #123;\n  --probe-fg: #fff;\n  --probe-named: white;\n  --probe-overlay: rgb(0 0 0 / 50%);\n  --probe-accent: hsl(210deg 50% 40%);\n  --probe-relative: rgb(from #fff r g b);\n  --probe-derived: rgb(from var(--probe-fg) r g b);\n}\n"
	res := runStylelintStdin(t, "src/styles/tokens.css", paletteCSS)
	assertStylelintPasses(t, "every_raw_color_form_in_tokens_css", res)
}

func TestTier2_WebLint_StylelintClassPatternAllowsKebabCaseAndHighlightJSScopes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		css  string
	}{
		{name: "kebab_case_classes", css: ".probe-box,\n.probe-box-title2,\n.hljs-keyword .hljs-literal {\n  color: var(--fg);\n}\n"},
		{name: "highlight_js_scope_suffixes", css: ".hljs-title.function_,\n.hljs-title.class_ {\n  color: var(--hljs-fg);\n}\n"},
	}
	for _, tc := range cases {
		res := runStylelintStdin(t, "src/styles/markdown.css", tc.css)
		assertStylelintPasses(t, tc.name, res)
	}
}

func TestTier2_WebLint_StylelintPassesTokenOnlyRootStylesheet(t *testing.T) {
	t.Parallel()
	res := runStylelintStdin(t, "theme.css", ".probe-box {\n  color: var(--fg);\n  background-color: var(--bg);\n}\n")
	assertStylelintPasses(t, "token_only_root_stylesheet", res)
}
