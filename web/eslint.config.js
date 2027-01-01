import js from '@eslint/js';
import globals from 'globals';
import path from 'node:path';
import reactHooks from 'eslint-plugin-react-hooks';
import tseslint from 'typescript-eslint';

const WEB_ROOT = import.meta.dirname;
const LAYERS = ['state', 'api', 'hooks', 'components'];
const ALLOWED_LAYER_IMPORTS = {
  state: ['state'],
  api: ['state', 'api'],
  hooks: ['state', 'api', 'hooks'],
  components: ['state', 'components'],
};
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
  frameMessage: `Reading 'fetch' off a frame (frames[0].fetch) bypasses the ban on calling it outside web/src/api/client.ts. ${FETCH_FIX}`,
};
const STORAGE_BAN = {
  names: ['localStorage', 'sessionStorage', 'location', 'history'],
  holders: ['window', 'globalThis', 'self', 'document', 'top', 'parent', 'frames'],
  message: STORAGE_FIX,
  frameMessage: `Reading storage, location, or history off a frame (frames[0].localStorage) bypasses the ban on touching it outside web/src/state/storage.ts. ${STORAGE_FIX}`,
};
const frameMemberSyntax = (ban) => {
  const names = ban.names.join('|');
  return `MemberExpression[object.type='MemberExpression'][object.object.name='frames']:matches([property.name=/^(${names})$/], [property.value=/^(${names})$/])`;
};
const CONCURRENT_FUNCTIONS = 'startTransition|useTransition|useDeferredValue';
const CONCURRENT_IMPORTS = ['startTransition', 'useTransition', 'useDeferredValue', 'Suspense'];
const CONCURRENT_NAME = `/^(${CONCURRENT_FUNCTIONS}|Suspense)$/`;
const CONCURRENT_SYNTAX = [
  `CallExpression[callee.name=/^(${CONCURRENT_FUNCTIONS})$/]`,
  `MemberExpression[property.name=${CONCURRENT_NAME}]`,
  `MemberExpression[property.value=${CONCURRENT_NAME}]`,
  `ObjectPattern > Property[key.name=${CONCURRENT_NAME}]`,
  `ObjectPattern > Property[key.value=${CONCURRENT_NAME}]`,
  'JSXOpeningElement[name.name="Suspense"]',
  'JSXOpeningElement[name.property.name="Suspense"]',
].join(', ');
const CONCURRENT_FIX =
  'Concurrent React features are banned here: latest-value refs are assigned during render, so a render that React discards would leave them stale. Keep updates synchronous (no startTransition, useTransition, useDeferredValue, or Suspense).';
const REACT_ALIAS_SYNTAX = [
  "ImportDeclaration[source.value='react']:not([importKind='type']) > ImportDefaultSpecifier",
  "ImportDeclaration[source.value='react']:not([importKind='type']) > ImportNamespaceSpecifier",
  "ImportExpression[source.value='react']",
].join(', ');
const REACT_ALIAS_FIX =
  "Import 'react' only through named specifiers or a type-only namespace (import { useState } from 'react'; import type * as React from 'react') so the ban on startTransition, useTransition, useDeferredValue, and Suspense cannot be bypassed through aliases such as const { startTransition: st } = React.";
const TIMELINE_UPDATER_SYNTAX = [
  "CallExpression[callee.name='setTimeline'] > :matches(ArrowFunctionExpression, FunctionExpression):first-child",
  "CallExpression[callee.property.name='setTimeline'] > :matches(ArrowFunctionExpression, FunctionExpression):first-child",
].join(', ');
const TIMELINE_UPDATER_FIX =
  'Timeline state is reduced in state/timeline.ts and applied as a whole value: compute the next state from timelineRef.current and call setTimeline(next) directly instead of passing an updater function.';
const TIMELINE_SETTER_IN_ARRAY =
  ":has(ArrayPattern > Identifier[name='timeline']) > ArrayPattern > Identifier:nth-child(2):not([name='setTimeline'])";
const TIMELINE_HOOKS = ['useState', 'useReducer'];
const TIMELINE_ALIAS_SYNTAX = [
  "VariableDeclarator[init.name='setTimeline']",
  "AssignmentExpression[right.name='setTimeline']",
  `VariableDeclarator[init.callee.name='useState']${TIMELINE_SETTER_IN_ARRAY}`,
  `VariableDeclarator[init.callee.property.name='useState']${TIMELINE_SETTER_IN_ARRAY}`,
  "ObjectExpression > Property[value.name='setTimeline']",
].join(', ');
const TIMELINE_ALIAS_FIX =
  'Keep the timeline setter under the name setTimeline: an alias (const set = setTimeline, const [timeline, update] = useState(...), or { s: setTimeline }) would hide an updater function from this check. Compute the next state from timelineRef.current and call setTimeline(next) directly.';
const HOOK_ALIAS_SYNTAX = TIMELINE_HOOKS.flatMap((hook) => [
  `ImportDeclaration:not([importKind='type']) > ImportSpecifier:not([importKind='type'])[imported.name='${hook}']:not([local.name='${hook}'])`,
  `ExportNamedDeclaration:not([exportKind='type']) > ExportSpecifier[local.name='${hook}']:not([exported.name='${hook}'])`,
  `VariableDeclarator[init.name='${hook}']:not([id.name='${hook}'])`,
  `VariableDeclarator[init.property.name='${hook}']:not([id.name='${hook}'])`,
  `ObjectPattern > Property[key.name='${hook}']:not([value.name='${hook}'])`,
]).join(', ');
const HOOK_ALIAS_FIX =
  "Keep the React hook names useState and useReducer: a binding under another local name (import { useState as us } from 'react'; const us = useState; const { useState: us } = hooks; export { useState as us }) hides the timeline setter from the setTimeline checks (const [timeline, update] = us(...)). Compute the next state from timelineRef.current and call setTimeline(next) directly.";
const REFLECT_SYNTAX =
  "MemberExpression[object.name='Reflect'], MemberExpression[property.name='Reflect'], MemberExpression[property.value='Reflect']";
const REFLECT_FIX =
  "`Reflect` is banned: reading or writing a property through it (Reflect.get(window, 'fetch'), Reflect.set(globalThis, 'history', x), Reflect.has(window, 'localStorage')) hides the accessed name from the global bans; use direct property access.";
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
const URL_FUNCTION = /url\(\s*(?:"[^"]*"|'[^']*'|[^)]*)\)/gi;
const DATA_URL_SCHEME = /^url\(\s*["']?data:/i;
const HEX_COLOR = /#(?:[\da-f]{8}|[\da-f]{6}|[\da-f]{4}|[\da-f]{3})\b/i;
const CSS_ESCAPE = /\\(?:[\da-f]{6}|[\da-f]{1,5}\s)/i;
const COLOR_FUNCTION_OPENING =
  /\b(?:rgb|rgba|hsl|hsla|hwb|lab|lch|oklab|oklch|color|color-mix|color-contrast|light-dark|device-cmyk)\s*(?:\/\*.*?\*\/)?\s*\(/i;
const COMPONENT_NAME = /^[A-Z]/;

const maskNonDataUrls = (value) =>
  value.replace(URL_FUNCTION, (url) => (DATA_URL_SCHEME.test(url) ? url : 'url()'));

const rawColorIn = (value) => {
  const color = value.trim();
  const body = maskNonDataUrls(color).replaceAll('%23', '#');
  const hex = body.match(HEX_COLOR)?.[0];
  if (hex) return hex;
  if (CSS_ESCAPE.test(body) || COLOR_FUNCTION_OPENING.test(body)) return color;
  return NAMED_COLORS.has(color.toLowerCase()) ? color : null;
};

const topLevelDeclarations = (sourceCode) =>
  sourceCode.ast.body.map((statement) =>
    statement.type === 'ExportNamedDeclaration' ? statement.declaration : statement,
  );

const RESTRICTED_SYNTAX = [
  { selector: CONCURRENT_SYNTAX, message: CONCURRENT_FIX },
  { selector: REACT_ALIAS_SYNTAX, message: REACT_ALIAS_FIX },
  { selector: TIMELINE_UPDATER_SYNTAX, message: TIMELINE_UPDATER_FIX },
  { selector: TIMELINE_ALIAS_SYNTAX, message: TIMELINE_ALIAS_FIX },
  { selector: HOOK_ALIAS_SYNTAX, message: HOOK_ALIAS_FIX },
  { selector: REFLECT_SYNTAX, message: REFLECT_FIX },
];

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
  'no-restricted-syntax': [
    'error',
    ...RESTRICTED_SYNTAX,
    ...bans.map((ban) => ({ selector: frameMemberSyntax(ban), message: ban.frameMessage })),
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

function isHookCallFrom(node, hookNames) {
  if (!node || node.type !== 'CallExpression') return false;
  const { callee } = node;
  if (callee.type === 'Identifier') return hookNames.has(callee.name);
  if (callee.type !== 'MemberExpression') return false;
  const property = callee.computed ? callee.property.value : callee.property.name;
  return typeof property === 'string' && hookNames.has(property);
}

function locateSource(filename) {
  const relFile = path.relative(WEB_ROOT, filename).split(path.sep).join('/');
  if (!relFile.startsWith('src/')) return { relFile, layer: null };
  const rest = relFile.slice('src/'.length);
  if (!rest.includes('/')) return { relFile, layer: 'root' };
  const segment = rest.split('/')[0];
  return { relFile, layer: LAYERS.includes(segment) ? segment : 'unregistered' };
}

const GLOB_BRANCHING_SYNTAX = /[{}[\]!]/;

function resolveImportLayer(relFile, source) {
  const target = source.startsWith('/') ? source.slice(1) : path.posix.join(path.posix.dirname(relFile), source);
  const resolved = path.posix.normalize(target);
  if (!resolved.startsWith('src/')) {
    if (isTestFile(relFile) && resolved.startsWith('test/')) return 'test-support';
    return 'a path outside src/';
  }
  const segment = resolved.slice('src/'.length).split('/')[0];
  return LAYERS.includes(segment) ? segment : 'the App/root layer';
}

const isTestFile = (relFile) => /\.test\.tsx?$/.test(relFile);

function countPhysicalLines(text) {
  const lines = text.replace(/\r\n?/g, '\n');
  if (lines.length === 0) return 0;
  return lines.split('\n').length - (lines.endsWith('\n') ? 1 : 0);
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

const isFunction = (node) =>
  ['ArrowFunctionExpression', 'FunctionDeclaration', 'FunctionExpression'].includes(node?.type);

const isClass = (node) => node?.type === 'ClassDeclaration' || node?.type === 'ClassExpression';

const memoizedFunction = (node) =>
  node?.type === 'CallExpression' &&
  node.callee.type === 'Identifier' &&
  node.callee.name === 'memo' &&
  isFunction(node.arguments[0])
    ? node.arguments[0]
    : null;

const definesComponent = (node) => {
  if (isFunction(node) || isClass(node) || node?.type === 'TaggedTemplateExpression') return true;
  if (node?.type === 'TSInstantiationExpression') return definesComponent(node.expression);
  return node?.type === 'CallExpression' && [node.callee, ...node.arguments].some(definesComponent);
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
        const sourceCode = context.sourceCode;
        const hookNames = new Set(['useCallback']);
        const declarators = [];
        const effects = [];
        return {
          ImportDeclaration(node) {
            for (const specifier of node.specifiers) {
              if (
                specifier.type === 'ImportSpecifier' &&
                specifier.imported.type === 'Identifier' &&
                specifier.imported.name === 'useCallback'
              ) {
                hookNames.add(specifier.local.name);
              }
            }
          },
          VariableDeclarator(node) {
            if (node.id.type === 'Identifier') declarators.push(node);
          },
          CallExpression(node) {
            const isEffect = isHookCall(node, 'useEffect') || isHookCall(node, 'useLayoutEffect');
            if (!isEffect || node.arguments.length < 2) return;
            const deps = node.arguments[1];
            if (deps.type === 'ArrayExpression' || deps.type === 'Identifier') {
              effects.push(deps);
            }
          },
          'Program:exit'() {
            let hookAliasChanged = true;
            while (hookAliasChanged) {
              hookAliasChanged = false;
              for (const decl of declarators) {
                const init = decl.init;
                if (
                  init &&
                  init.type === 'Identifier' &&
                  hookNames.has(init.name) &&
                  !hookNames.has(decl.id.name)
                ) {
                  hookNames.add(decl.id.name);
                  hookAliasChanged = true;
                }
              }
            }
            const variableFor = (node) => {
              let scope = sourceCode.getScope(node);
              while (scope) {
                const variable = scope.set?.get(node.name);
                if (variable) return variable;
                scope = scope.upper;
              }
              return null;
            };
            const declaredVariable = (decl) => {
              const variables = sourceCode.getDeclaredVariables(decl);
              return variables.length === 1 ? variables[0] : null;
            };
            const callbackVars = new Set();
            const arrayVars = new Map();
            for (const decl of declarators) {
              if (decl.init && decl.init.type === 'ArrayExpression') {
                const variable = declaredVariable(decl);
                if (variable) arrayVars.set(variable, decl.init);
              }
              if (isHookCallFrom(decl.init, hookNames)) {
                const variable = declaredVariable(decl);
                if (variable) callbackVars.add(variable);
              }
            }
            let aliasChanged = true;
            while (aliasChanged) {
              aliasChanged = false;
              for (const decl of declarators) {
                if (!decl.init || decl.init.type !== 'Identifier') continue;
                const target = variableFor(decl.init);
                if (!target || !callbackVars.has(target)) continue;
                const alias = declaredVariable(decl);
                if (alias && !callbackVars.has(alias)) {
                  callbackVars.add(alias);
                  aliasChanged = true;
                }
              }
            }
            for (const deps of effects) {
              let array = deps;
              if (deps.type === 'Identifier') {
                const variable = variableFor(deps);
                array = variable ? arrayVars.get(variable) : undefined;
              }
              if (!array) continue;
              for (const element of array.elements) {
                if (!element || element.type !== 'Identifier') continue;
                const variable = variableFor(element);
                if (variable && callbackVars.has(variable)) {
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
            '{{relFile}} uses a dynamic import or import.meta.glob() whose path cannot be resolved statically: it is not a single string literal, or it is a glob with brace, bracket, or negation syntax ({a,b}, [ab], !x) whose first directory segment does not tell which layers it reaches. Pass a single literal path so layer-boundaries can verify it ({{guide}}).',
        },
      },
      create(context) {
        const { relFile, layer } = locateSource(context.filename);
        if (layer === null || layer === 'root') return {};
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
          if (source.startsWith('.') || source.startsWith('/src/')) {
            target = resolveImportLayer(relFile, source);
          } else if (layer === 'state' && !source.startsWith('node:')) {
            target = 'an external package';
          }
          if (target && target !== 'test-support' && !allowed.includes(target)) {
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
        const checkDynamicSource = (node, sourceNode) => {
          const literal = sourceNode?.type === 'Literal' ? sourceNode.value : null;
          if (typeof literal !== 'string' || GLOB_BRANCHING_SYNTAX.test(literal)) {
            context.report({
              node,
              messageId: 'unresolved',
              data: { relFile, guide: LAYER_GUIDE },
            });
            return;
          }
          check(sourceNode);
        };
        return {
          ImportDeclaration: (node) => check(node.source),
          ExportNamedDeclaration: (node) => node.source && check(node.source),
          ExportAllDeclaration: (node) => check(node.source),
          ImportExpression: (node) => checkDynamicSource(node, node.source),
          "CallExpression[callee.object.type='MetaProperty']:matches([callee.property.name=/^glob(Eager)?$/], [callee.property.value=/^glob(Eager)?$/])": (node) =>
            checkDynamicSource(node, node.arguments[0]),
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
            "Component '{{name}}' declares props through a form that cannot be counted here (imported, merged, generic, inherited, or utility type; React.FC; a class; or a wrapper other than a single memo(function ...)). Declare the component as a plain function or memo(function ...) whose props interface is declared directly in the component file so max-component-props can verify it stays at or below {{max}}.",
        },
      },
      create(context) {
        const { relFile } = locateSource(context.filename);
        if (!context.filename.endsWith('.tsx') && !relFile.startsWith('src/components/')) return {};
        const interfaces = new Map();
        for (const statement of topLevelDeclarations(context.sourceCode)) {
          if (statement?.type !== 'TSInterfaceDeclaration') continue;
          interfaces.set(statement.id.name, interfaces.has(statement.id.name) ? null : statement);
        }
        const scalarTypeNodes = new Set([
          'TSAnyKeyword',
          'TSArrayType',
          'TSBigIntKeyword',
          'TSBooleanKeyword',
          'TSConstructorType',
          'TSFunctionType',
          'TSLiteralType',
          'TSNeverKeyword',
          'TSNullKeyword',
          'TSNumberKeyword',
          'TSObjectKeyword',
          'TSStringKeyword',
          'TSSymbolKeyword',
          'TSTupleType',
          'TSTypeOperator',
          'TSTypeQuery',
          'TSUndefinedKeyword',
          'TSUnknownKeyword',
          'TSVoidKeyword',
        ]);
        const isScalarAnnotation = (typeNode) => {
          if (typeNode.type === 'TSParenthesizedType') return isScalarAnnotation(typeNode.typeAnnotation);
          if (typeNode.type === 'TSUnionType') return true;
          return scalarTypeNodes.has(typeNode.type);
        };
        const declaredProps = (typeNode) => {
          if (typeNode.type === 'TSTypeLiteral') return typeNode.members.length;
          if (isScalarAnnotation(typeNode)) return 1;
          if (typeNode.type !== 'TSTypeReference' || typeNode.typeArguments) return null;
          const declaration = interfaces.get(typeNode.typeName.name);
          return declaration && declaration.extends.length === 0 ? declaration.body.body.length : null;
        };
        const countProps = (component) => {
          const param = component.params[0];
          if (!param) return 0;
          const pattern = param.type === 'AssignmentPattern' ? param.left : param;
          const destructured = pattern.type === 'ObjectPattern' ? pattern.properties.length : 0;
          const annotation = param.typeAnnotation?.typeAnnotation ?? pattern.typeAnnotation?.typeAnnotation;
          if (!annotation) return destructured || null;
          const declared = declaredProps(annotation);
          return declared === null ? null : Math.max(declared, destructured);
        };
        const report = (node, name, count) => {
          if (count === null) {
            context.report({ node, messageId: 'unresolvable', data: { name, max: MAX_COMPONENT_PROPS } });
          } else if (count > MAX_COMPONENT_PROPS) {
            context.report({ node, messageId: 'tooMany', data: { name, count, max: MAX_COMPONENT_PROPS } });
          }
        };
        const declare = (node, name, value, hasPropsAnnotation) => {
          if (!definesComponent(value)) return;
          const component = isFunction(value) ? value : memoizedFunction(value);
          report(node, name, component && !hasPropsAnnotation ? countProps(component) : null);
        };
        return {
          FunctionDeclaration(node) {
            if (node.parent.type !== 'ExportDefaultDeclaration' && node.id && COMPONENT_NAME.test(node.id.name)) {
              report(node.id, node.id.name, countProps(node));
            }
          },
          ClassDeclaration(node) {
            if (node.parent.type !== 'ExportDefaultDeclaration' && node.id && COMPONENT_NAME.test(node.id.name)) {
              report(node.id, node.id.name, null);
            }
          },
          VariableDeclarator(node) {
            if (node.id.type === 'Identifier' && COMPONENT_NAME.test(node.id.name)) {
              declare(node.id, node.id.name, node.init, Boolean(node.id.typeAnnotation));
            }
          },
          ExportDefaultDeclaration(node) {
            declare(node, node.declaration.id?.name ?? 'default export', node.declaration, false);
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
        if (isTestFile(relFile)) return {};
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
        if (isTestFile(relFile)) return {};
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
            report(node, node.quasis.map((quasi) => quasi.value.cooked).join(''));
          },
        };
      },
    },
  },
};

const RESTRICTION_RULES = {
  'no-restricted-imports': [
    'error',
    {
      paths: [{ name: 'react', importNames: CONCURRENT_IMPORTS, message: CONCURRENT_FIX, allowTypeImports: true }],
      patterns: [{ regex: '^(?!react$)', importNames: CONCURRENT_IMPORTS, message: CONCURRENT_FIX, allowTypeImports: true }],
    },
  ],
  ...restrictAccess(FETCH_BAN, STORAGE_BAN),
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
  ...RESTRICTION_RULES,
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
  typescriptSources(['src/**/*.{js,jsx,mjs,cjs,ts,tsx,mts,cts}', 'test/**/*.ts'], globals.browser),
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
    rules: { 'goru/no-comments': 'error', ...RESTRICTION_RULES },
  },
  typescriptSources(['*.{ts,tsx,mts,cts}'], globals.node),
);
