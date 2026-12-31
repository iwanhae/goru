import test from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import ts from 'typescript';

const INTERACTIVE_ROLES = new Set(['button', 'link', 'textbox', 'menuitem']);
const INTERACTIVE_TAGS = new Set(['button', 'a', 'input', 'select', 'textarea']);

const srcDir = path.join(import.meta.dirname, '..');

function componentSources(): Array<[relPath: string, sourceFile: ts.SourceFile]> {
  const files = readdirSync(import.meta.dirname, { recursive: true, encoding: 'utf8' })
    .filter((entry) => entry.endsWith('.tsx'))
    .map((entry) => path.join(import.meta.dirname, entry));
  files.push(path.join(srcDir, 'App.tsx'));
  return files
    .sort()
    .map((file) => [
      path.relative(srcDir, file).split(path.sep).join('/'),
      ts.createSourceFile(
        file,
        readFileSync(file, 'utf8'),
        ts.ScriptTarget.Latest,
        true,
        ts.ScriptKind.TSX,
      ),
    ]);
}

function stringAttribute(
  element: ts.JsxOpeningElement | ts.JsxSelfClosingElement,
  name: string,
): string | null {
  for (const attribute of element.attributes.properties) {
    if (!ts.isJsxAttribute(attribute) || attribute.name.getText() !== name) continue;
    const initializer = attribute.initializer;
    const value =
      initializer && ts.isJsxExpression(initializer) ? initializer.expression : initializer;
    return value && ts.isStringLiteral(value) ? value.text : null;
  }
  return null;
}

interface NestedInteractive {
  relPath: string;
  line: number;
  tag: string;
  role: string;
}

function nestedInteractiveContent(relPath: string, sourceFile: ts.SourceFile): NestedInteractive[] {
  const found: NestedInteractive[] = [];
  const visit = (node: ts.Node, enclosingRole: string | null) => {
    let role = enclosingRole;
    if (ts.isJsxElement(node) || ts.isJsxSelfClosingElement(node)) {
      const element = ts.isJsxElement(node) ? node.openingElement : node;
      const tag = element.tagName.getText(sourceFile);
      if (enclosingRole && INTERACTIVE_TAGS.has(tag)) {
        const { line } = sourceFile.getLineAndCharacterOfPosition(element.getStart(sourceFile));
        found.push({ relPath, line: line + 1, tag, role: enclosingRole });
      }
      const ownRole = stringAttribute(element, 'role');
      if (ownRole && INTERACTIVE_ROLES.has(ownRole)) role = ownRole;
    }
    ts.forEachChild(node, (child) => visit(child, role));
  };
  visit(sourceFile, null);
  return found;
}

test('no element with an interactive role nests a button, link, or form control', () => {
  const sources = componentSources();
  const relPaths = sources.map(([relPath]) => relPath);
  assert.ok(
    relPaths.includes('components/SessionSidebar.tsx') && relPaths.includes('App.tsx'),
    `the scan must cover every component and App.tsx, got ${relPaths.join(', ')}`,
  );

  const violations = sources.flatMap(([relPath, sourceFile]) =>
    nestedInteractiveContent(relPath, sourceFile),
  );
  assert.deepEqual(
    violations.map(({ relPath, line, tag, role }) => `${relPath}:${line}: <${tag}> inside role="${role}"`),
    [],
    'interactive content must not be nested: an element with role="button", "link", "textbox", or "menuitem" ' +
      'may not contain <button>, <a>, <input>, <select>, or <textarea>; keep such a row a plain container ' +
      'with sibling buttons (as the .session-item row in SessionSidebar.tsx)',
  );
});

test('the scan itself tells nested interactive content from a plain container and from other roles', () => {
  const scan = (jsx: string) =>
    nestedInteractiveContent(
      'components/Probe.tsx',
      ts.createSourceFile(
        'Probe.tsx',
        `export const P = () => (\n  ${jsx}\n);\n`,
        ts.ScriptTarget.Latest,
        true,
        ts.ScriptKind.TSX,
      ),
    ).map(({ line, tag, role }) => `${line}:${tag}:${role}`);
  assert.deepEqual(scan('<div role="button"><button type="button">x</button></div>'), [
    '2:button:button',
  ]);
  assert.deepEqual(scan('<div role={"button"}>\n    <input type="text" />\n  </div>'), [
    '3:input:button',
  ]);
  assert.deepEqual(scan('<div role="button"><span>plain</span></div>'), []);
  assert.deepEqual(scan('<div role="alert"><button type="button">x</button></div>'), []);
  assert.deepEqual(scan('<div role="alert">\n    <a href="#x">x</a>\n  </div>'), []);
});
