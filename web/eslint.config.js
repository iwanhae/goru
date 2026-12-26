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
const GLOBAL_OBJECTS = new Set(['window', 'globalThis', 'self']);
const WRAPPERS = new Set(['memo', 'forwardRef']);
const MAX_COMPONENT_PROPS = 12;
const MAX_FILE_LINES = 400;
const LAYER_GUIDE =
  'state <- api/client.ts <- hooks <- App.tsx and state <- components <- App.tsx';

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

function isBoundInScope(sourceCode, node) {
  let scope = sourceCode.getScope(node);
  while (scope) {
    const variable = scope.set.get(node.name);
    if (variable && variable.defs.length > 0) return true;
    scope = scope.upper;
  }
  return false;
}

function isPropertyOfLocalObject(sourceCode, node) {
  const { parent } = node;
  if (parent.type !== 'MemberExpression' || parent.computed || parent.property !== node) {
    return false;
  }
  if (parent.object.type === 'Identifier' && GLOBAL_OBJECTS.has(parent.object.name)) {
    return false;
  }
  return parent.object.type === 'Identifier' && isBoundInScope(sourceCode, parent.object);
}

function isGlobalReference(sourceCode, node) {
  const { parent } = node;
  if (KEY_PARENT_TYPES.has(parent.type) || isPropertyOfLocalObject(sourceCode, node)) return false;
  if (sourceCode.getDeclaredVariables(node).length > 0) return false;
  return !isBoundInScope(sourceCode, node);
}

function createGlobalReferenceRule(names, exemptFile, fix) {
  const nameSet = new Set(names);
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
      if (!relFile || isTestFile(relFile) || relFile === exemptFile) return {};
      const { sourceCode } = context;
      return {
        Identifier(node) {
          if (!nameSet.has(node.name) || !isGlobalReference(sourceCode, node)) return;
          context.report({ node, messageId: 'forbidden', data: { name: node.name } });
        },
        MemberExpression(node) {
          if (
            node.computed &&
            node.property.type === 'Literal' &&
            nameSet.has(node.property.value) &&
            node.object.type === 'Identifier' &&
            GLOBAL_OBJECTS.has(node.object.name)
          ) {
            context.report({
              node: node.property,
              messageId: 'forbidden',
              data: { name: node.property.value },
            });
          }
        },
        ObjectPattern(node) {
          const declarator = node.parent;
          if (
            declarator.type !== 'VariableDeclarator' ||
            !declarator.init ||
            declarator.init.type !== 'Identifier' ||
            !GLOBAL_OBJECTS.has(declarator.init.name)
          ) {
            return;
          }
          for (const property of node.properties) {
            if (property.type === 'Property' && property.key.type === 'Identifier' && nameSet.has(property.key.name)) {
              context.report({
                node: property.key,
                messageId: 'forbidden',
                data: { name: property.key.name },
              });
            }
          }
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
            '{{relFile}} sits in a src/ directory that is not a registered layer ({{layers}}). Move the file into the matching layer, or register the directory in ALLOWED_LAYER_IMPORTS in web/eslint.config.js together with the layers it may import.',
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
    'no-direct-fetch': createGlobalReferenceRule(
      ['fetch'],
      'src/api/client.ts',
      'Add a function in web/src/api/client.ts and call that instead so every request shares error handling.',
    ),
    'no-raw-storage': createGlobalReferenceRule(
      ['localStorage', 'sessionStorage', 'location', 'history'],
      'src/state/storage.ts',
      'Add an accessor in web/src/state/storage.ts and call that instead so storage keys and URLs stay in one place.',
    ),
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
        if (!relFile || (!relFile.endsWith('.tsx') && !relFile.startsWith('src/components/'))) {
          return {};
        }
        const { sourceCode } = context;
        const typeDeclarations = new Map();
        for (const statement of sourceCode.ast.body) {
          const declaration = statement.type === 'ExportNamedDeclaration' ? statement.declaration : statement;
          if (declaration && (declaration.type === 'TSInterfaceDeclaration' || declaration.type === 'TSTypeAliasDeclaration')) {
            typeDeclarations.set(declaration.id.name, declaration);
          }
        }
        const sizeOfTypeName = (name, seen) => {
          const declaration = typeDeclarations.get(name);
          if (!declaration || seen.has(name)) return 0;
          seen.add(name);
          if (declaration.type === 'TSInterfaceDeclaration') {
            return (
              declaration.body.body.length +
              declaration.extends.reduce(
                (total, heritage) =>
                  total +
                  (heritage.expression.type === 'Identifier'
                    ? sizeOfTypeName(heritage.expression.name, seen)
                    : 0),
                0,
              )
            );
          }
          return sizeOfTypeNode(declaration.typeAnnotation, seen);
        };
        const sizeOfTypeNode = (typeNode, seen) => {
          if (!typeNode) return 0;
          switch (typeNode.type) {
            case 'TSTypeReference':
              if (typeNode.typeName.type !== 'Identifier' || typeNode.typeArguments) return 0;
              return sizeOfTypeName(typeNode.typeName.name, seen);
            case 'TSTypeLiteral':
              return typeNode.members.length;
            case 'TSIntersectionType':
              return typeNode.types.reduce((total, part) => total + sizeOfTypeNode(part, seen), 0);
            default:
              return 0;
          }
        };
        const countProps = (fnNode, wrapperPropsType) => {
          const param = fnNode.params[0];
          if (!param) return 0;
          const pattern = param.type === 'AssignmentPattern' ? param.left : param;
          const annotation =
            (param.typeAnnotation && param.typeAnnotation.typeAnnotation) || wrapperPropsType;
          const destructured = pattern.type === 'ObjectPattern' ? pattern.properties.length : 1;
          if (!annotation) return destructured;
          const declared = sizeOfTypeNode(annotation, new Set());
          return declared === 0 ? -1 : Math.max(declared, destructured);
        };
        const check = (fnNode, name, wrapperPropsType) => {
          const count = countProps(fnNode, wrapperPropsType);
          if (count < 0) {
            context.report({ node: fnNode, messageId: 'unresolvable', data: { name, max: MAX_COMPONENT_PROPS } });
          } else if (count > MAX_COMPONENT_PROPS) {
            context.report({
              node: fnNode.id ?? fnNode,
              messageId: 'tooMany',
              data: { name, count, max: MAX_COMPONENT_PROPS },
            });
          }
        };
        const isComponent = (name) => /^[A-Z]/.test(name);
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
            if (node.id && isComponent(node.id.name)) check(node, node.id.name);
          },
          'ArrowFunctionExpression, FunctionExpression'(node) {
            const { parent } = node;
            if (parent.type === 'VariableDeclarator' && parent.init === node && parent.id.type === 'Identifier') {
              if (isComponent(parent.id.name)) check(node, parent.id.name);
              return;
            }
            if (parent.type === 'CallExpression' && isWrapperCall(parent) && parent.arguments[0] === node) {
              const name = componentNameFromWrapper(parent);
              if (name && (name === 'default export' || isComponent(name))) {
                check(node, name, wrapperPropsType(parent));
              }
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
    files: ['src/**/*.{js,jsx,mjs,cjs,ts,tsx}'],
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
  {
    files: ['vite.config.ts'],
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    linterOptions: { noInlineConfig: true },
    languageOptions: {
      ecmaVersion: 2022,
      globals: globals.node,
    },
    plugins: { goru: goruPlugin },
    rules: {
      'goru/no-comments': 'error',
    },
  },
);
