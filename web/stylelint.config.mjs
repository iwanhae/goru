import stylelint from 'stylelint';

const maxLinesName = 'goru/max-lines';
const noCommentsName = 'goru/no-comments';
const noRawColorsName = 'goru/no-raw-colors';

const MAX_LINES = 400;
const RAW_COLOR_FUNCTION_PATTERN = /\b(?:rgb|rgba|hsl|hsla|hwb|lab|lch|oklab|oklch|color)\((?!\s*from\b)/i;
const URL_PATTERN = /url\(\s*(?:"[^"]*"|'[^']*'|[^)]*)\)/gi;
const STRING_PATTERN = /"[^"]*"|'[^']*'/g;

const rawColorIn = (value) => {
  const sanitized = value.replace(URL_PATTERN, 'url()').replace(STRING_PATTERN, '""');
  return RAW_COLOR_FUNCTION_PATTERN.test(sanitized);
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

const countPhysicalLines = (css) => css.split('\n').length - (css.endsWith('\n') ? 1 : 0);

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
  root.walkDecls((decl) => {
    if (!rawColorIn(decl.value)) {
      return;
    }
    stylelint.utils.report({
      ruleName: noRawColorsName,
      result,
      node: decl,
      message: noRawColorsMessages.found(decl.prop),
    });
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
          'Expected class selector to be kebab-case (a trailing _suffix is reserved for highlight.js scopes). Rename the class in the TSX and the CSS module together.',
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
