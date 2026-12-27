import stylelint from 'stylelint';

const maxLinesName = 'goru/max-lines';
const noCommentsName = 'goru/no-comments';
const noRawColorsName = 'goru/no-raw-colors';

const MAX_LINES = 400;
const HEX_COLOR = /#(?:[\da-f]{8}|[\da-f]{6}|[\da-f]{4}|[\da-f]{3})\b/i;
const URL_FUNCTION = /url\(\s*(?:"[^"]*"|'[^']*'|[^)]*)\)/gi;
const DATA_URL_SCHEME = /^url\(\s*["']?data:/i;
const QUOTED_STRING = /"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'/g;
const RAW_COLOR_FUNCTION_OPENING =
  /\b(?:rgb|rgba|hsl|hsla|hwb|lab|lch|oklab|oklch|color|device-cmyk)\s*(?:\/\*.*?\*\/)?\s*\(/i;

const dataUrlHasHex = (value) =>
  value
    .match(URL_FUNCTION)
    ?.some((url) => DATA_URL_SCHEME.test(url) && HEX_COLOR.test(url.replaceAll('%23', '#')));

const sanitizeColorValue = (value) => {
  let result = '';
  let last = 0;
  URL_FUNCTION.lastIndex = 0;
  let match = URL_FUNCTION.exec(value);
  while (match) {
    result += value.slice(last, match.index).replace(QUOTED_STRING, '');
    const url = match[0];
    result += DATA_URL_SCHEME.test(url) ? url : 'url()';
    last = match.index + url.length;
    match = URL_FUNCTION.exec(value);
  }
  result += value.slice(last).replace(QUOTED_STRING, '');
  return result;
};

const rawColorIn = (value) => {
  const sanitized = sanitizeColorValue(value);
  return RAW_COLOR_FUNCTION_OPENING.test(sanitized) || Boolean(dataUrlHasHex(value));
};

const atRuleHasRawColor = (params) => {
  const sanitized = sanitizeColorValue(params);
  return (
    RAW_COLOR_FUNCTION_OPENING.test(sanitized) ||
    Boolean(dataUrlHasHex(params)) ||
    HEX_COLOR.test(sanitized.replace(URL_FUNCTION, ''))
  );
};

const TOKENS_FIX =
  'Declare the color once in web/src/styles/tokens.css and reference it here with var(--token) so light and dark themes stay consistent.';

const maxLinesMessages = stylelint.utils.ruleMessages(maxLinesName, {
  tooLong: (lines, max) =>
    `File has ${lines} lines (maximum ${max}). Split it by responsibility under web/src/styles/ and import the new module from web/src/styles/index.css (each module <= ${max} lines).`,
});

const noCommentsMessages = stylelint.utils.ruleMessages(noCommentsName, {
  found: 'Comments are forbidden in CSS. Delete this comment and express intent through class and token naming; fix lint violations at their source instead of suppressing them.',
});

const noRawColorsMessages = stylelint.utils.ruleMessages(noRawColorsName, {
  found: (prop) => `Raw color in "${prop}". ${TOKENS_FIX}`,
});

const countPhysicalLines = (css) => {
  const lines = css.replace(/\r\n?/g, '\n');
  return lines.split('\n').length - (lines.endsWith('\n') ? 1 : 0);
};

const maxLines = () => (root, result) => {
  const lines = countPhysicalLines(root.source.input.css);
  if (lines > MAX_LINES) {
    stylelint.utils.report({
      ruleName: maxLinesName,
      result,
      node: root,
      message: maxLinesMessages.tooLong(lines, MAX_LINES),
    });
  }
};

const noComments = () => (root, result) => {
  root.walkComments((comment) => {
    stylelint.utils.report({
      ruleName: noCommentsName,
      result,
      node: comment,
      message: noCommentsMessages.found,
    });
  });
};

const noRawColors = () => (root, result) => {
  const report = (node, label) => {
    stylelint.utils.report({
      ruleName: noRawColorsName,
      result,
      node,
      message: noRawColorsMessages.found(label),
    });
  };
  root.walkDecls((decl) => {
    if (rawColorIn(decl.value)) {
      report(decl, decl.prop);
    }
  });
  root.walkAtRules((atRule) => {
    if (atRuleHasRawColor(atRule.params)) {
      report(atRule, `@${atRule.name}`);
    }
  });
};

export default {
  extends: ['stylelint-config-standard'],
  ignoreDisables: true,
  ignoreFiles: ['node_modules/**', 'dist/**'],
  plugins: [
    stylelint.createPlugin(maxLinesName, maxLines),
    stylelint.createPlugin(noCommentsName, noComments),
    stylelint.createPlugin(noRawColorsName, noRawColors),
  ],
  rules: {
    'goru/max-lines': true,
    'goru/no-comments': true,
    'goru/no-raw-colors': true,
    'color-no-hex': [true, { message: `Hex colors are raw colors. ${TOKENS_FIX}` }],
    'color-named': ['never', { message: `Named colors are raw colors. ${TOKENS_FIX}` }],
    'selector-class-pattern': [
      '^[a-z][a-z0-9]*(?:-[a-z0-9]+)*(?:_[a-z0-9]*)?$',
      {
        message:
          'Expected class selector to be kebab-case (a trailing _suffix is reserved for highlight.js scopes). Rename the class in the TSX and the stylesheet together.',
      },
    ],
  },
  overrides: [
    {
      files: ['src/styles/tokens.css'],
      rules: {
        'goru/no-raw-colors': null,
        'color-no-hex': null,
        'color-named': null,
      },
    },
  ],
};
