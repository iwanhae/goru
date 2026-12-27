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
const WRAPPERS = new Set(['memo', 'forwardRef']);
const FUNCTION_COMPONENT_TYPES = new Set([
  'FC',
  'VFC',
  'FunctionComponent',
  'VoidFunctionComponent',
  'ComponentType',
]);
const CLASS_COMPONENT_BASES = new Set(['Component', 'PureComponent']);
const EMPTY_PROPS = { type: 'TSTypeLiteral', members: [] };
const MAX_COMPONENT_PROPS = 12;
const MAX_FILE_LINES = 400;
const LAYER_GUIDE =
  'state <- api/client.ts <- hooks <- App.tsx and state <- components <- App.tsx';
const FETCH_FIX =
  'Add a function in web/src/api/client.ts and call that instead so every request shares error handling.';
const STORAGE_FIX =
  'Add an accessor in web/src/state/storage.ts and call that instead so storage keys and URLs stay in one place.';
const FETCH_OWNER_FILES = ['src/api/client.ts', 'src/api/*.test.ts'];
const STORAGE_OWNER_FILES = ['src/state/storage.ts', 'src/state/storage.test.ts'];
const FETCH_BAN = {
  names: ['fetch'],
  holders: ['window', 'globalThis', 'self', 'top', 'parent', 'frames'],
  message: FETCH_FIX,
};
const STORAGE_BAN = {
  names: ['localStorage', 'sessionStorage', 'location', 'history'],
  holders: ['window', 'globalThis', 'self', 'document', 'top', 'parent', 'frames'],
  message: STORAGE_FIX,
};
const CONCURRENT_IMPORTS = ['startTransition', 'useTransition', 'useDeferredValue', 'Suspense'];
const CONCURRENT_SYNTAX = [
  'CallExpression[callee.name=/^(startTransition|useTransition|useDeferredValue)$/]',
  'CallExpression[callee.property.name=/^(startTransition|useTransition|useDeferredValue)$/]',
  'JSXOpeningElement[name.name="Suspense"]',
  'JSXOpeningElement[name.type="JSXMemberExpression"][name.property.name="Suspense"]',
].join(', ');
const CONCURRENT_FIX =
  'Concurrent React features are banned here: latest-value refs are assigned during render, so a render that React discards would leave them stale. Keep updates synchronous (no startTransition, useTransition, useDeferredValue, or Suspense) and see ARCHITECTURE.md.';
const REACT_ALIAS_SYNTAX = [
  "ImportDeclaration[source.value='react']:not([importKind='type']) > ImportDefaultSpecifier",
  "ImportExpression[source.value='react']",
].join(', ');
const REACT_ALIAS_FIX =
  "Import 'react' only through named specifiers or a type-only namespace (import { useState } from 'react'; import type * as React from 'react') so the ban on startTransition, useTransition, useDeferredValue, and Suspense cannot be bypassed through aliases such as const { startTransition: st } = React.";
const TIMELINE_UPDATER_SYNTAX = [
  "CallExpression[callee.name='setTimeline'] > :matches(ArrowFunctionExpression, FunctionExpression):first-child",
  "CallExpression[callee.property.name='setTimeline'] > :matches(ArrowFunctionExpression, FunctionExpression):first-child",
].join(', ');
const TIMELINE_UPDATER_FIX =
  'Timeline state is reduced in state/timeline.ts and applied as a whole value. Compute the next state from timelineRef.current and call setTimeline(next) instead of passing an updater function.';
const NAMED_COLORS = new Set(
  (
    'aliceblue antiquewhite aqua aquamarine azure beige bisque black blanchedalmond blue blueviolet brown ' +
    'burlywood cadetblue chartreuse chocolate coral cornflowerblue cornsilk crimson cyan darkblue ' +
    'darkcyan darkgoldenrod darkgray darkgreen darkgrey darkkhaki darkmagenta darkolivegreen darkorange ' +
    'darkorchid darkred darksalmon darkseagreen darkslateblue darkslategray darkslategrey darkturquoise ' +
    'darkviolet deeppink deepskyblue dimgray dimgrey dodgerblue firebrick floralwhite forestgreen fuchsia ' +
    'gainsboro ghostwhite gold goldenrod gray green greenyellow grey honeydew hotpink indianred indigo ' +
    'ivory khaki lavender lavenderblush lawngreen lemonchiffon lightblue lightcoral lightcyan ' +
    'lightgoldenrodyellow lightgray lightgreen lightgrey lightpink lightsalmon lightseagreen lightskyblue ' +
    'lightslategray lightslategrey lightsteelblue lightyellow lime limegreen linen magenta maroon ' +
    'mediumaquamarine mediumblue mediumorchid mediumpurple mediumseagreen mediumslateblue ' +
    'mediumspringgreen mediumturquoise mediumvioletred midnightblue mintcream mistyrose moccasin ' +
    'navajowhite navy oldlace olive olivedrab orange orangered orchid palegoldenrod palegreen ' +
    'paleturquoise palevioletred papayawhip peachpuff peru pink plum powderblue purple rebeccapurple red ' +
    'rosybrown royalblue saddlebrown salmon sandybrown seagreen seashell sienna silver skyblue slateblue ' +
    'slategray slategrey snow springgreen steelblue tan teal thistle tomato turquoise violet wheat white ' +
    'whitesmoke yellow yellowgreen'
  ).split(' '),
);
const URL_REFERENCE = /url\(\s*(?:"[^"]*"|'[^']*'|[^)]*)\)/gi;
const HEX_COLOR = /#(?:[\da-f]{8}|[\da-f]{6}|[\da-f]{4}|[\da-f]{3})\b/i;
const COLOR_FUNCTION =
  /\b(?:rgb|rgba|hsl|hsla|hwb|lab|lch|oklab|oklch|color|light-dark)\((?:[^()]*|\([^()]*\))*\)/i;

const rawColorIn = (value) => {
  const color = value.trim();
  const body = color.replace(URL_REFERENCE, '');
  return (
    body.match(HEX_COLOR)?.[0] ??
    body.match(COLOR_FUNCTION)?.[0] ??
    (NAMED_COLORS.has(color.toLowerCase()) ? color : null)
  );
};

const topLevelDeclarations = (sourceCode) =>
  sourceCode.ast.body.map((statement) =>
    statement.type === 'ExportNamedDeclaration' ? statement.declaration : statement,
  );

const restrictAccess = (...bans) => ({
  'no-restricted-globals': [
    'error',
    ...bans.flatMap((ban) => ban.names.map((name) => ({ name, message: ban.message }))),
  ],
  'no-restricted-properties': [
    'error',
    ...bans.flatMap((ban) =>
      ban.holders.flatMap((object) =>
        ban.names.map((property) => ({ object, property, message: ban.message })),
      ),
    ),
  ],
});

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
  const rest = relFile.slice('src/'.length);
  if (!rest.includes('/')) return { relFile, layer: 'root' };
  const segment = rest.split('/')[0];
  return { relFile, layer: LAYERS.includes(segment) ? segment : 'unregistered' };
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

const colorContext = (node) => {
  const { parent } = node;
  if (parent.type === 'JSXAttribute') return `the ${parent.name.name} attribute`;
  if (parent.type === 'Property' && parent.value === node) return `the ${parent.key.name ?? parent.key.value} property`;
  if (parent.type === 'VariableDeclarator' && parent.init === node && parent.id.type === 'Identifier') {
    return `the ${parent.id.name} constant`;
  }
  return node.type === 'TemplateLiteral' ? 'a template literal' : 'a string literal';
};

const goruPlugin = {
  rules: {
    'no-callback-in-effect-deps': {
      meta: {
        type: 'problem',
        docs: {
          description:
            'Disallow useCallback identifiers in effect dependency arrays to prevent indirect refetch/render cycles.',
        },
        schema: [],
        messages: {
          forbidden:
            "Avoid putting useCallback identifier '{{name}}' in effect dependency arrays; inline the logic in the effect or read via a ref to prevent refetch/render cycles.",
        },
      },
      create(context) {
        const callbackNames = new Set();
        const aliases = [];
        const arrayDeclarations = new Map();
        const effectDeps = [];
        return {
          VariableDeclarator(node) {
            if (node.id.type !== 'Identifier') return;
            if (isHookCall(node.init, 'useCallback')) {
              callbackNames.add(node.id.name);
            } else if (node.init && node.init.type === 'Identifier') {
              aliases.push([node.id.name, node.init.name]);
            } else if (node.init && node.init.type === 'ArrayExpression') {
              arrayDeclarations.set(node.id.name, node.init);
            }
          },
          CallExpression(node) {
            const isEffect = isHookCall(node, 'useEffect') || isHookCall(node, 'useLayoutEffect');
            if (!isEffect || node.arguments.length < 2) return;
            const deps = node.arguments[1];
            if (deps.type === 'ArrayExpression') effectDeps.push(deps);
            else if (deps.type === 'Identifier' && arrayDeclarations.has(deps.name)) {
              effectDeps.push(arrayDeclarations.get(deps.name));
            }
          },
          'Program:exit'() {
            let resolved = true;
            while (resolved) {
              resolved = false;
              for (const [alias, target] of aliases) {
                if (!callbackNames.has(alias) && callbackNames.has(target)) {
                  callbackNames.add(alias);
                  resolved = true;
                }
              }
            }
            for (const deps of effectDeps) {
              for (const element of deps.elements) {
                if (element && element.type === 'Identifier' && callbackNames.has(element.name)) {
                  context.report({
                    node: element,
                    messageId: 'forbidden',
                    data: { name: element.name },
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
            '{{relFile}} must not import {{source}} ({{target}}). Dependencies must point downward ({{guide}}); from src/{{layer}}/ import only from {{allowed}}.',
          unregistered:
            '{{relFile}} sits in a src/ directory that is not a registered layer ({{layers}}). Move the file into the matching layer, or register the directory in `LAYERS` and `ALLOWED_LAYER_IMPORTS` in web/eslint.config.js together with the layers it may import.',
          unresolved:
            '{{relFile}} uses a dynamic import whose specifier cannot be resolved statically. Import from a literal path so layer-boundaries can verify it ({{guide}}).',
        },
      },
      create(context) {
        const { relFile, layer } = locateSource(context.filename);
        if (!relFile || layer === 'root') return {};
        if (layer === 'unregistered') {
          return {
            Program(node) {
              context.report({ node, messageId: 'unregistered', data: { relFile, layers: LAYERS.join(', ') } });
            },
          };
        }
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
            if (node.source.type === 'Literal') {
              check(node.source);
              return;
            }
            context.report({
              node,
              messageId: 'unresolved',
              data: { relFile, guide: LAYER_GUIDE },
            });
          },
        };
      },
    },
    'max-component-props': {
      meta: {
        type: 'problem',
        docs: { description: `Cap React component props at ${MAX_COMPONENT_PROPS}.` },
        schema: [],
        messages: {
          tooMany:
            "Component '{{name}}' takes {{count}} props (maximum {{max}}). Group related props into a domain object like ComposerProps in web/src/components/Composer.tsx ({ draft, model, context, tools }).",
          unresolvable:
            "Component '{{name}}' declares props through a type that cannot be counted here (imported, generic, or utility type). Declare the props interface directly in the component file so max-component-props can verify it stays at or below {{max}}.",
        },
      },
      create(context) {
        const { relFile } = locateSource(context.filename);
        if (!context.filename.endsWith('.tsx') && !relFile?.startsWith('src/components/')) {
          return {};
        }
        const typeDeclarations = new Map();
        for (const declaration of topLevelDeclarations(context.sourceCode)) {
          if (
            declaration &&
            (declaration.type === 'TSInterfaceDeclaration' || declaration.type === 'TSTypeAliasDeclaration')
          ) {
            typeDeclarations.set(declaration.id.name, declaration);
          }
        }
        const sizeOfTypeName = (name, seen) => {
          const declaration = typeDeclarations.get(name);
          if (!declaration) return null;
          if (seen.has(name)) return 0;
          seen.add(name);
          if (declaration.type !== 'TSInterfaceDeclaration') {
            return sizeOfTypeNode(declaration.typeAnnotation, seen);
          }
          const inherited = sizeOfParts(
            declaration.extends.map((heritage) => heritage.expression),
            seen,
          );
          return inherited === null ? null : inherited + declaration.body.body.length;
        };
        const sizeOfParts = (parts, seen) => {
          const sizes = parts.map((part) =>
            part.type === 'Identifier' ? sizeOfTypeName(part.name, seen) : sizeOfTypeNode(part, seen),
          );
          return sizes.includes(null) ? null : sizes.reduce((total, size) => total + size, 0);
        };
        const sizeOfTypeNode = (typeNode, seen) => {
          switch (typeNode?.type) {
            case 'TSTypeReference':
              return typeNode.typeArguments ? null : sizeOfTypeName(typeNode.typeName.name, seen);
            case 'TSTypeLiteral':
              return typeNode.members.length;
            case 'TSIntersectionType':
              return sizeOfParts(typeNode.types, seen);
            default:
              return null;
          }
        };
        const typeNameOf = (typeNode) =>
          typeNode.typeName.type === 'TSQualifiedName' ? typeNode.typeName.right.name : typeNode.typeName.name;
        const functionComponentProps = (typeNode) => {
          if (typeNode?.type === 'TSIntersectionType') {
            return typeNode.types.map(functionComponentProps).find(Boolean) ?? null;
          }
          return typeNode?.type === 'TSTypeReference' && FUNCTION_COMPONENT_TYPES.has(typeNameOf(typeNode))
            ? typeNode.typeArguments?.params[0] ?? EMPTY_PROPS
            : null;
        };
        const classComponentProps = (classNode) => {
          const { superClass, superTypeArguments } = classNode;
          const base = superClass?.type === 'Identifier' ? superClass.name : superClass?.property?.name;
          return CLASS_COMPONENT_BASES.has(base)
            ? superTypeArguments?.params[0] ?? EMPTY_PROPS
            : null;
        };
        const countProps = (fnNode, contextType) => {
          const param = fnNode.params[0];
          if (!param) return contextType ? sizeOfTypeNode(contextType, new Set()) : 0;
          const pattern = param.type === 'AssignmentPattern' ? param.left : param;
          const destructured = pattern.type === 'ObjectPattern' ? pattern.properties.length : 1;
          const annotation =
            param.typeAnnotation?.typeAnnotation ?? pattern.typeAnnotation?.typeAnnotation ?? contextType;
          if (!annotation) return pattern.type === 'ObjectPattern' ? destructured : null;
          const declared = sizeOfTypeNode(annotation, new Set());
          return declared === null ? null : Math.max(declared, destructured);
        };
        const report = (node, name, count) => {
          if (count === null) {
            context.report({ node, messageId: 'unresolvable', data: { name, max: MAX_COMPONENT_PROPS } });
          } else if (count > MAX_COMPONENT_PROPS) {
            context.report({
              node: node.id ?? node,
              messageId: 'tooMany',
              data: { name, count, max: MAX_COMPONENT_PROPS },
            });
          }
        };
        const isComponent = (name) => name === 'default export' || /^[A-Z]/.test(name);
        const declaredName = (node) => {
          const { parent } = node;
          if (node.id) return node.id.name;
          if (parent.type === 'ExportDefaultDeclaration') return 'default export';
          return parent.type === 'VariableDeclarator' && parent.init === node && parent.id.type === 'Identifier'
            ? parent.id.name
            : null;
        };
        const wrapperPropsType = (call) => {
          const args =
            (call.typeArguments && call.typeArguments.params) ||
            (call.callee.type === 'TSInstantiationExpression' && call.callee.typeArguments.params) ||
            [];
          const callee = unwrapInstantiation(call.callee);
          const wrapper =
            callee.type === 'Identifier' ? callee.name : callee.property.name;
          return wrapper === 'forwardRef' ? args[1] : args[0];
        };
        const unwrapInstantiation = (node) =>
          node.type === 'TSInstantiationExpression' ? node.expression : node;
        const isWrapperCall = (node) => {
          if (node.type !== 'CallExpression') return false;
          const callee = unwrapInstantiation(node.callee);
          if (callee.type === 'Identifier') return WRAPPERS.has(callee.name);
          return (
            callee.type === 'MemberExpression' &&
            !callee.computed &&
            callee.object.type === 'Identifier' &&
            callee.object.name === 'React' &&
            callee.property.type === 'Identifier' &&
            WRAPPERS.has(callee.property.name)
          );
        };
        const componentNameFromWrapper = (call) => {
          const holder = call.parent;
          if (holder.type === 'VariableDeclarator' && holder.init === call && holder.id.type === 'Identifier') {
            return holder.id.name;
          }
          return holder.type === 'ExportDefaultDeclaration' ? 'default export' : null;
        };
        return {
          FunctionDeclaration(node) {
            const name = declaredName(node);
            if (name && isComponent(name)) report(node, name, countProps(node));
          },
          'ArrowFunctionExpression, FunctionExpression'(node) {
            const { parent } = node;
            if (parent.type === 'ExportDefaultDeclaration') {
              report(node, 'default export', countProps(node));
            } else if (
              parent.type === 'VariableDeclarator' &&
              parent.init === node &&
              parent.id.type === 'Identifier' &&
              isComponent(parent.id.name)
            ) {
              const propsType = functionComponentProps(parent.id.typeAnnotation?.typeAnnotation);
              report(node, parent.id.name, countProps(node, propsType));
            } else if (parent.type === 'CallExpression' && isWrapperCall(parent) && parent.arguments[0] === node) {
              const name = componentNameFromWrapper(parent);
              if (name && isComponent(name)) report(node, name, countProps(node, wrapperPropsType(parent)));
            }
          },
          'ClassDeclaration, ClassExpression'(node) {
            const name = declaredName(node);
            const propsType = name && isComponent(name) ? classComponentProps(node) : null;
            if (propsType) report(node, name, sizeOfTypeNode(propsType, new Set()));
          },
        };
      },
    },
    'no-comments': {
      meta: {
        type: 'problem',
        docs: {
          description: 'Forbid comments in web/ source and config files so intent lives in names, structure, and commits.',
        },
        schema: [],
        messages: {
          forbidden:
            'Comments are forbidden in web/ source and config files; delete this comment and express intent through naming, structure, or the commit message. Lint violations must be fixed, not suppressed.',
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
        docs: { description: `Cap production web/ TS/TSX files at ${MAX_FILE_LINES} physical lines.` },
        schema: [],
        messages: {
          tooLong:
            'File has {{count}} lines (maximum {{max}}). Split it by responsibility (as web/src/state/timeline.ts and web/src/state/restore.ts do) and keep each module focused.',
        },
      },
      create(context) {
        const { relFile } = locateSource(context.filename);
        if (relFile && isTestFile(relFile)) return {};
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
    'no-raw-colors': {
      meta: {
        type: 'problem',
        docs: {
          description:
            'Confine raw colors to web/src/styles/tokens.css by rejecting every raw color string or template literal in web/ TS/TSX sources.',
        },
        schema: [],
        messages: {
          forbidden:
            "Raw color '{{value}}' in {{context}}. Use a class from web/src/styles backed by a var(--token) from web/src/styles/tokens.css so light and dark themes stay consistent.",
        },
      },
      create(context) {
        const { relFile } = locateSource(context.filename);
        if (relFile && isTestFile(relFile)) return {};
        const report = (node, value) => {
          const color = rawColorIn(value);
          if (color) {
            context.report({ node, messageId: 'forbidden', data: { value: color, context: colorContext(node) } });
          }
        };
        return {
          Literal: (node) => {
            if (typeof node.value === 'string') report(node, node.value);
          },
          TemplateLiteral: (node) => {
            if (node.expressions.length === 0) {
              report(node, node.quasis.map((quasi) => quasi.value.cooked).join(''));
            }
          },
        };
      },
    },
  },
};

const SOURCE_RULES = {
  'react-hooks/rules-of-hooks': 'error',
  'react-hooks/exhaustive-deps': 'error',
  'goru/no-callback-in-effect-deps': 'error',
  'goru/layer-boundaries': 'error',
  'goru/max-component-props': 'error',
  'goru/no-comments': 'error',
  'goru/max-file-lines': 'error',
  'goru/no-raw-colors': 'error',
  'no-restricted-syntax': [
    'error',
    { selector: CONCURRENT_SYNTAX, message: CONCURRENT_FIX },
    { selector: REACT_ALIAS_SYNTAX, message: REACT_ALIAS_FIX },
    { selector: TIMELINE_UPDATER_SYNTAX, message: TIMELINE_UPDATER_FIX },
  ],
  'no-restricted-imports': [
    'error',
    {
      paths: [{ name: 'react', importNames: CONCURRENT_IMPORTS, message: CONCURRENT_FIX, allowTypeImports: true }],
    },
  ],
  ...restrictAccess(FETCH_BAN, STORAGE_BAN),
};

const typescriptSources = (files, environment) => ({
  files,
  extends: [js.configs.recommended, ...tseslint.configs.recommended],
  linterOptions: { noInlineConfig: true },
  languageOptions: { ecmaVersion: 2022, globals: environment },
  plugins: { 'react-hooks': reactHooks, goru: goruPlugin },
  rules: SOURCE_RULES,
});

export default tseslint.config(
  { ignores: ['dist/**', 'node_modules/**'] },
  typescriptSources(['src/**/*.{js,jsx,mjs,cjs,ts,tsx}'], globals.browser),
  { files: FETCH_OWNER_FILES, rules: restrictAccess(STORAGE_BAN) },
  { files: STORAGE_OWNER_FILES, rules: restrictAccess(FETCH_BAN) },
  {
    files: ['*.{js,mjs,cjs,jsx}'],
    extends: [js.configs.recommended],
    linterOptions: { noInlineConfig: true },
    languageOptions: {
      ecmaVersion: 2022,
      globals: globals.node,
      parserOptions: { ecmaFeatures: { jsx: true } },
    },
    plugins: { goru: goruPlugin },
    rules: { 'goru/no-comments': 'error' },
  },
  typescriptSources(['*.{ts,tsx}'], globals.node),
);
