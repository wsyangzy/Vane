import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { ESLint } from 'eslint';

const cwd = path.resolve(import.meta.dirname, '../..');
const eslint = new ESLint({ cwd });
const filename = 'src/features/boundary-probe.jsx';

for (const source of [
  "import api from '@bindings/example.js';",
  "import '@bindings';",
  "import '@/bindings/example.js';",
  "import '../bindings/example.js';",
  "import '../bindings/../bindings/example.js';",
  "import '/src/bindings/example.js';",
  "import '@app/../bindings/example.js';",
  "import '@features/../bindings/example.js';",
  "import '@shared/../bindings/example.js';",
  "import '@services/../bindings/example.js';",
  "import '@bindings/../bindings/example.js';",
  "export * from '@bindings/example.js';",
  "export { api } from '@/bindings/example.js';",
  "const api = import('@bindings/example.js');",
  'const api = import(`@/bindings/example.js`);',
]) {
  test(`Wails boundary rejects ${source}`, async () => {
    const [result] = await eslint.lintText(source, { filePath: filename });
    assert.equal(result.messages.filter(({ ruleId }) => ruleId === 'wails/generated-imports').length, 1);
    assert.equal(result.fatalErrorCount, 0);
  });
}

test('Wails boundary allows the explicit bridge and mapped services', async () => {
  for (const [filePath, source] of [
    ['src/services/wails/bindings.js', "export * from '../../bindings/example.js';"],
    [filename, "import api from '@/services/wails/claude.js';"],
    [filename, "import api from '../services/wails/bindings.js';"],
    [filename, "import api from '../bindings-helper.js';"],
    [filename, "import api from '@wailsio/runtime';"],
  ]) {
    const [result] = await eslint.lintText(source, { filePath });
    assert.equal(result.messages.filter(({ ruleId }) => ruleId === 'wails/generated-imports').length, 0);
    assert.equal(result.fatalErrorCount, 0);
  }
});
