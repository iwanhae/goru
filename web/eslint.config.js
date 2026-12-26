import js from '@eslint/js';
import globals from 'globals';
import path from 'node:path';
import reactHooks from 'eslint-plugin-react-hooks';
import tseslint from 'typescript-eslint';

const LAYERS = ['state', 'api', 'hooks', 'components'];
const ALLOWED_LAYER_IMPORTS = {
  state: ['state'],
  api: ['state', 'api'],
  hooks: ['state', 'api', 'hooks'],
  components: ['state', 'components'],
};
const MAX_COMPONENT_PROPS = 12;
const MAX_FILE_LINES = 400;
const LAYER_GUIDE = 'state <- api <- hooks <- components <- App';

function isHookCall(node, hookName) {
  if (!node || node.type !== 'CallExpression') return false;
  const { callee } = node;
  if (callee.type === 'Identifier' && callee.name === hookName) return true;
  return (
    callee.type === 'MemberExpression' &&
    !callee.computed &&
    callee.property.type === 'Identifier' &&
    callee.property.name === hookName
  );
}

function locateSource(filename) {
  const normalized = filename.split(path.sep).join('/');
  const srcIndex = normalized.lastIndexOf('/src/');
  const relFile = srcIndex >= 0 ? normalized.slice(srcIndex + 1) : normalized;
  if (!relFile.startsWith('src/')) return { relFile: null, layer: null };
  const segment = relFile.slice('src/'.length).split('/')[0];
  return { relFile, layer: LAYERS.includes(segment) ? segment : 'root' };
}

function resolveImportLayer(relFile, source) {
  const resolved = path.posix.normalize(path.posix.join(path.posix.dirname(relFile), source));
  if (!resolved.startsWith('src/')) return 'a path outside src/';
  const segment = resolved.slice('src/'.length).split('/')[0];
  return LAYERS.includes(segment) ? segment : 'the App/root layer';
}

const isTestFile = (relFile) => /\.(test|spec)\.tsx?$/.test(relFile) || relFile.includes('__tests__/');

function countPhysicalLines(text) {
  if (text.length === 0) return 0;
  return text.split('\n').length - (text.endsWith('\n') ? 1 : 0);
}

const KEY_PARENT_TYPES = new Set([
  'Property',
  'MethodDefinition',
  'PropertyDefinition',
  'TSPropertySignature',
  'TSMethodSignature',
  'TSEnumMember',
  'LabeledStmt',
  'BreakStatement',
  'ContinueStatement',
  'ImportSpecifier',
  'ImportDefaultSpecifier',
  'ImportNamespaceSpecifier',
  'ExportSpecifier',
  'ExportDefaultSpecifier',
]);

function isGlobalReference(sourceCode, node) {
  const { parent } = node;
  if (KEY_PARENT_TYPES.has(parent.type)) return false;
  if (sourceCode.getDeclaredVariables(node).length > 0) return false;
  let scope = sourceCode.getScope(node);
  while (scope) {
    const variable = scope.set.get(node.name);
    if (variable && variable.defs.length > 0) return false;
    scope = scope.upper;
  }
  return true;
}

function createGlobalReferenceRule(names, exemptFile, fix) {
  return {
    meta: {
      type: 'problem',
      docs: { description: `Restrict ${names.join('/')} access to ${exemptFile}.` },
      schema: [],
      messages: {
        forbidden: `Unexpected {{name}} access outside ${exemptFile}. ${fix}`,
      },
    },
    create(context) {
      const { relFile } = locateSource(context.filename);
      if (!relFile || relFile === exemptFile) return {};
      const { sourceCode } = context;
      return {
        Identifier(node) {
          if (!names.includes(node.name) || !isGlobalReference(sourceCode, node)) return;
          context.report({ node, messageId: 'forbidden', data: { name: node.name } });
        },
      };
    },
  };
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
    'layer-boundaries': {
      meta: {
        type: 'problem',
        docs: { description: 'Keep web/src dependencies pointing downward through the layer graph.' },
        schema: [],
        messages: {
          forbidden:
            'src/{{relFile}} must not import {{source}} ({{target}}). Dependencies must point downward ({{guide}}); from src/{{layer}}/ import only from {{allowed}}.',
        },
      },
      create(context) {
        const { relFile, layer } = locateSource(context.filename);
        if (!relFile || layer === 'root') return {};
        const allowed = ALLOWED_LAYER_IMPORTS[layer];
        const check = (sourceNode) => {
          const source = sourceNode.value;
          if (typeof source !== 'string') return;
          let target = null;
          if (source.startsWith('.')) {
            target = resolveImportLayer(relFile, source);
          } else if (layer === 'state' && !source.startsWith('node:')) {
            target = 'an external package';
          }
          if (target && !allowed.includes(target)) {
            context.report({
              node: sourceNode,
              messageId: 'forbidden',
              data: {
                relFile,
                source,
                target,
                layer,
                allowed: `src/${allowed.join('/ or src/')}/`,
                guide: LAYER_GUIDE,
              },
            });
          }
        };
        return {
          ImportDeclaration: (node) => check(node.source),
          ExportNamedDeclaration: (node) => node.source && check(node.source),
          ExportAllDeclaration: (node) => check(node.source),
          ImportExpression: (node) => {
            if (node.source.type === 'Literal') check(node.source);
          },
        };
      },
    },
    'no-direct-fetch': createGlobalReferenceRule(
      ['fetch'],
      'src/api/client.ts',
      'Add a function in web/src/api/client.ts and call that instead so every request shares error handling.',
    ),
    'no-raw-storage': createGlobalReferenceRule(
      ['localStorage', 'sessionStorage'],
      'src/state/storage.ts',
      'Add an accessor in web/src/state/storage.ts and call that instead so storage keys stay in one place.',
    ),
    'max-component-props': {
      meta: {
        type: 'problem',
        docs: { description: `Cap React component props at ${MAX_COMPONENT_PROPS}.` },
        schema: [],
        messages: {
          tooMany:
            "Component '{{name}}' takes {{count}} props (maximum {{max}}). Group related props into a domain object like ComposerProps in web/src/components/Composer.tsx ({ draft, model, context, tools }).",
        },
      },
      create(context) {
        const { relFile } = locateSource(context.filename);
        if (!relFile || (!relFile.endsWith('.tsx') && !relFile.startsWith('src/components/'))) return {};
        const { sourceCode } = context;
        const typeDecls = new Map();
        for (const stmt of sourceCode.ast.body) {
          if (stmt.type === 'TSInterfaceDeclaration' || stmt.type === 'TSTypeAliasDeclaration') {
            typeDecls.set(stmt.id.name, stmt);
          }
        }
        const sizeOfTypeName = (name, seen) => {
          const decl = typeDecls.get(name);
          if (!decl || seen.has(name)) return 0;
          seen.add(name);
          if (decl.type === 'TSInterfaceDeclaration') {
            return (
              decl.body.body.length +
              decl.extends.reduce(
                (total, heritage) =>
                  total +
                  (heritage.expression.type === 'Identifier'
                    ? sizeOfTypeName(heritage.expression.name, seen)
                    : 0),
                0,
              )
            );
          }
          return sizeOfTypeNode(decl.typeAnnotation, seen);
        };
        const sizeOfTypeNode = (typeNode, seen) => {
          if (!typeNode) return 0;
          switch (typeNode.type) {
            case 'TSTypeReference':
              return typeNode.typeName.type === 'Identifier'
                ? sizeOfTypeName(typeNode.typeName.name, seen)
                : 0;
            case 'TSTypeLiteral':
              return typeNode.members.length;
            case 'TSIntersectionType':
              return typeNode.types.reduce((total, part) => total + sizeOfTypeNode(part, seen), 0);
            default:
              return 0;
          }
        };
        const countProps = (fnNode) => {
          const param = fnNode.params[0];
          if (!param) return 0;
          const pattern = param.type === 'AssignmentPattern' ? param.left : param;
          const declared = sizeOfTypeNode(param.typeAnnotation, new Set());
          const destructured = pattern.type === 'ObjectPattern' ? pattern.properties.length : 1;
          return Math.max(declared, destructured);
        };
        const check = (fnNode, name) => {
          const count = countProps(fnNode);
          if (count <= MAX_COMPONENT_PROPS) return;
          context.report({
            node: fnNode.id ?? fnNode,
            messageId: 'tooMany',
            data: { name, count, max: MAX_COMPONENT_PROPS },
          });
        };
        const isComponent = (name) => /^[A-Z]/.test(name);
        return {
          FunctionDeclaration(node) {
            if (node.id && isComponent(node.id.name)) check(node, node.id.name);
          },
          'ArrowFunctionExpression, FunctionExpression'(node) {
            const { parent } = node;
            if (
              parent.type === 'VariableDeclarator' &&
              parent.init === node &&
              parent.id.type === 'Identifier' &&
              isComponent(parent.id.name)
            ) {
              check(node, parent.id.name);
            }
          },
        };
      },
    },
    'no-comments': {
      meta: {
        type: 'problem',
        docs: { description: 'Forbid comments in web/src so intent lives in names, structure, and commits.' },
        schema: [],
        messages: {
          forbidden:
            'Comments are forbidden in web/src/**/*.{ts,tsx}; delete this comment and express intent through naming, structure, or the commit message. Lint violations must be fixed, not suppressed.',
        },
      },
      create(context) {
        return {
          Program() {
            for (const comment of context.sourceCode.getAllComments()) {
              context.report({ loc: comment.loc, messageId: 'forbidden' });
            }
          },
        };
      },
    },
    'max-file-lines': {
      meta: {
        type: 'problem',
        docs: { description: `Cap production web/src TS/TSX files at ${MAX_FILE_LINES} physical lines.` },
        schema: [],
        messages: {
          tooLong:
            'File has {{count}} lines (maximum {{max}}). Split it by responsibility (as web/src/state/timeline.ts and web/src/state/restore.ts do) and keep each module focused.',
        },
      },
      create(context) {
        const { relFile } = locateSource(context.filename);
        if (!relFile || isTestFile(relFile)) return {};
        return {
          'Program:exit'(node) {
            const count = countPhysicalLines(context.sourceCode.text);
            if (count > MAX_FILE_LINES) {
              context.report({ node, messageId: 'tooLong', data: { count, max: MAX_FILE_LINES } });
            }
          },
        };
      },
    },
  },
};

export default tseslint.config(
  { ignores: ['dist/**', 'node_modules/**'] },
  {
    files: ['src/**/*.{ts,tsx}'],
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    linterOptions: { noInlineConfig: true },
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
      'goru/layer-boundaries': 'error',
      'goru/no-direct-fetch': 'error',
      'goru/no-raw-storage': 'error',
      'goru/max-component-props': 'error',
      'goru/no-comments': 'error',
      'goru/max-file-lines': 'error',
    },
  },
);
