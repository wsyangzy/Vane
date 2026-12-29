import path from 'node:path';

const sourceRoot = path.resolve(import.meta.dirname, '../../src');
const generatedRoot = path.join(sourceRoot, 'bindings');
const bridge = path.join(sourceRoot, 'services/wails/bindings.js');
const aliases = { '@bindings': 'bindings', '@services': 'services', '@features': 'features', '@shared': 'shared', '@app': 'app' };

function isGeneratedImport(specifier, filename) {
  let target;
  const alias = Object.keys(aliases).find(name => specifier === name || specifier.startsWith(`${name}/`));
  if (alias) {
    target = path.join(sourceRoot, aliases[alias], specifier.slice(alias.length));
  } else if (specifier.startsWith('@/')) {
    target = path.resolve(sourceRoot, specifier.slice(2));
  } else if (specifier.startsWith('/src/')) {
    target = path.resolve(sourceRoot, specifier.slice(5));
  } else if (specifier.startsWith('.')) {
    target = path.resolve(path.dirname(filename), specifier);
  }
  return target === generatedRoot || target?.startsWith(`${generatedRoot}${path.sep}`);
}

export default {
  rules: {
    'generated-imports': {
      meta: {
        type: 'problem',
        schema: [],
        messages: { boundary: '请通过 src/services/wails/ 的映射调用，仅 bindings.js 可直接导入生成绑定。' },
      },
      create(context) {
        const filename = path.resolve(context.filename);
        if (filename === bridge) return {};
        const check = (node) => {
          const source = node.source;
          const value = source?.type === 'Literal'
            ? source.value
            : source?.type === 'TemplateLiteral' && source.expressions.length === 0
              ? source.quasis[0].value.cooked : null;
          if (typeof value === 'string' && isGeneratedImport(value, filename)) {
            context.report({ node: source, messageId: 'boundary' });
          }
        };
        return {
          ImportDeclaration: check,
          ExportNamedDeclaration: check,
          ExportAllDeclaration: check,
          ImportExpression: check,
        };
      },
    },
  },
};
