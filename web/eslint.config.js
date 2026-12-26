import js from '@eslint/js';
import globals from 'globals';
import reactHooks from 'eslint-plugin-react-hooks';
import tseslint from 'typescript-eslint';

function isHookCall(node, hookName) {
  if (!node || node.type !== 'CallExpression') return false;
  const { callee } = node;
  if (callee.type === 'Identifier' && callee.name === hookName) return true;
  if (
    callee.type === 'MemberExpression' &&
    !callee.computed &&
    callee.property.type === 'Identifier' &&
    callee.property.name === hookName
  ) {
    return true;
  }
  return false;
}

const goruPlugin = {
  rules: {
    'no-callback-in-effect-deps': {
      meta: {
        type: 'problem',
        docs: {
          description:
            'Disallow useCallback identifiers in useEffect dependency arrays to prevent indirect refetch/render cycles.',
        },
        schema: [],
        messages: {
          forbidden:
            "Avoid putting useCallback identifier '{{name}}' in useEffect dependency arrays; inline the logic in useEffect or read via a ref to prevent refetch/render cycles.",
        },
      },
      create(context) {
        const callbackNames = new Set();
        const effectCalls = [];

        return {
          VariableDeclarator(node) {
            if (node.id.type === 'Identifier' && isHookCall(node.init, 'useCallback')) {
              callbackNames.add(node.id.name);
            }
          },
          CallExpression(node) {
            if (
              isHookCall(node, 'useEffect') &&
              node.arguments.length >= 2 &&
              node.arguments[1].type === 'ArrayExpression'
            ) {
              effectCalls.push(node.arguments[1]);
            }
          },
          'Program:exit'() {
            for (const deps of effectCalls) {
              for (const el of deps.elements) {
                if (el && el.type === 'Identifier' && callbackNames.has(el.name)) {
                  context.report({
                    node: el,
                    messageId: 'forbidden',
                    data: { name: el.name },
                  });
                }
              }
            }
          },
        };
      },
    },
  },
};

export default tseslint.config(
  { ignores: ['dist'] },
  {
    files: ['src/**/*.{ts,tsx}'],
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    languageOptions: {
      ecmaVersion: 2022,
      globals: globals.browser,
    },
    plugins: {
      'react-hooks': reactHooks,
      goru: goruPlugin,
    },
    rules: {
      'react-hooks/rules-of-hooks': 'error',
      'react-hooks/exhaustive-deps': 'error',
      'goru/no-callback-in-effect-deps': 'error',
    },
  },
);
