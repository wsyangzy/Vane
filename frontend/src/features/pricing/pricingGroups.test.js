import test from 'node:test';
import assert from 'node:assert/strict';

import {
  groupPricingsByModel,
  filterPricingGroups,
  groupPricingSpeeds,
  buildTierPayloads,
  emptyTierValues,
  tierValuesFromRecord,
  serviceTierLabel,
  hasPromptCaching,
  usesCachedInputOnly,
  pricingDisplayValue,
  pricingTierNote
} from './pricingGroups.js';

test('速度档位使用官方中文名称，保存值保持不变', () => {
  assert.deepEqual(['', 'fast', 'ultrafast', 'batch', 'flex'].map(serviceTierLabel), ['标准', '快速', '超快速', '批处理', '弹性处理']);
});

test('仅有批处理或弹性处理时只显示该档位', () => {
  for (const [tier, label] of [['batch', '批处理'], ['flex', '弹性处理']]) {
    const groups = groupPricingSpeeds([{ serviceTier: tier }, { serviceTier: '' }]);
    assert.deepEqual(groups.map((g) => g.label), ['标准', label]);
  }
});

test('速度聚合保留批处理和弹性处理的独立价格，并包含超快速', () => {
  const groups = groupPricingSpeeds([
    { serviceTier: '', inputPrice: 2 },
    { serviceTier: 'flex', inputPrice: 1 },
    { serviceTier: 'batch', inputPrice: .8 },
    { serviceTier: 'fast', inputPrice: 4 },
    { serviceTier: 'ultrafast', inputPrice: 12 }
  ]);
  assert.deepEqual(groups.map((g) => g.label), ['标准', '快速', '超快速', '批处理/弹性处理']);
  assert.deepEqual(groups[3].records.map((r) => [r.serviceTier, r.inputPrice]), [['flex', 1], ['batch', .8]]);
});

test('提示词缓存按官方模型能力展示，旧模型保持缓存输入，自定义写入仍可展示', () => {
  const pricing = (modelName, overrides = {}) => ({ provider: 'codex', modelName, serviceTier: '', ...overrides });
  for (const model of ['gpt-6.3-astra', 'gpt-5.6-sol', 'gpt-5.5', 'gpt-5.5-pro', 'gpt-5.4', 'gpt-5.4-pro']) {
    assert.equal(hasPromptCaching(pricing(model)), true, model);
  }
  assert.equal(hasPromptCaching(pricing('gpt-5.4', { serviceTier: 'fast' })), true);
  for (const model of ['gpt-5.4-mini', 'gpt-5.4-nano', 'gpt-5.2', 'gpt-4.1']) {
    assert.equal(hasPromptCaching(pricing(model)), false, model);
    assert.equal(usesCachedInputOnly(pricing(model)), true, model);
  }
  assert.equal(usesCachedInputOnly(pricing('custom')), false);
  assert.equal(usesCachedInputOnly(pricing('gpt-5.4-mini', { cacheWritePrice30m: 1 })), false);
  assert.equal(hasPromptCaching(pricing('custom', { cacheWritePrice30m: 1 })), true);
  assert.equal(hasPromptCaching({ provider: 'claude', cacheWritePrice30m: 1 }), false);
});

test('官网未提供的缓存价格显示缺项，自定义单价和有效零价保持可见', () => {
  const pricing = { provider: 'codex', modelName: 'gpt-5.5-pro', cacheReadPrice: 0, cacheWritePrice30m: 0 };
  assert.equal(pricingDisplayValue(pricing, 'cacheReadPrice'), null);
  assert.equal(pricingDisplayValue(pricing, 'cacheWritePrice30m'), null);
  assert.equal(pricingDisplayValue({ ...pricing, cacheReadPrice: .3 }, 'cacheReadPrice'), .3);
  assert.equal(pricingDisplayValue({ ...pricing, modelName: 'custom' }, 'cacheReadPrice'), 0);
  assert.equal(pricingDisplayValue({ ...pricing, modelName: 'gpt-6.3-astra' }, 'cacheReadPrice'), 0);
});

test('超快速优惠说明只用于官网指定的模型和档位', () => {
  assert.match(pricingTierNote({ provider: 'codex', modelName: 'gpt-6.2-astra', serviceTier: 'ultrafast' }), /2027 年 2 月 28 日/);
  assert.equal(pricingTierNote({ provider: 'codex', modelName: 'gpt-6.3-astra', serviceTier: 'ultrafast' }), '');
  assert.equal(pricingTierNote({ provider: 'codex', modelName: 'gpt-6.2-sol', serviceTier: 'fast' }), '');
});

test('保存档位计划携带 30m、12h 和长上下文写入价格', () => {
  const values = tierValuesFromRecord({ id: 7, cacheWritePrice30m: 5, cacheWritePrice12h: 10, longContextCacheWritePrice12h: 20 });
  const { saves } = buildTierPayloads({ provider: 'codex', modelName: 'test', tiers: { '': emptyTierValues(), ultrafast: values } });
  const ultra = saves.find((s) => s.serviceTier === 'ultrafast');
  assert.equal(ultra.cacheWritePrice30m, 5);
  assert.equal(ultra.cacheWritePrice12h, 10);
  assert.equal(ultra.longContextCacheWritePrice12h, 20);
  assert.equal(tierValuesFromRecord({ cacheWritePrice30m: 0, cacheCreationPrice5m: 8 }).cacheWritePrice30m, 0);
});

const row = (overrides) => ({
  id: 1,
  modelName: 'gpt-5',
  provider: 'codex',
  serviceTier: '',
  displayName: 'GPT-5',
  description: '',
  inputPrice: 1.25,
  outputPrice: 10,
  updatedAt: '2026-09-01',
  isDefault: false,
  ...overrides
});

test('模型搜索按模型 ID 或显示名称匹配，忽略大小写和首尾空格，保留完整档位', () => {
  const groups = groupPricingsByModel([
    row({ modelName: 'gpt-6.2-astra', displayName: 'GPT-6.2 Astra' }),
    row({ id: 2, modelName: 'gpt-6.2-astra', serviceTier: 'fast' }),
    row({ id: 3, modelName: 'gpt-6.2-sol', displayName: '每日助手' })
  ]);
  assert.deepEqual(filterPricingGroups(groups, 'all', '  GPT-6.2-ASTRA  ').map((g) => g.modelName), ['gpt-6.2-astra']);
  assert.deepEqual(filterPricingGroups(groups, 'all', '每日助手').map((g) => g.modelName), ['gpt-6.2-sol']);
  assert.equal(filterPricingGroups(groups, 'all', 'gpt 6.2 astra')[0].tiers.length, 1);
});

test('模型搜索与 provider 筛选叠加；清空搜索恢复当前 provider 的全部模型', () => {
  const groups = groupPricingsByModel([
    row({ modelName: 'gpt-6.2-sol', provider: 'claude' }),
    row({ id: 2, modelName: 'gpt-6.2-sol', provider: 'codex' }),
    row({ id: 3, modelName: 'gpt-6.2-astra', provider: 'codex' })
  ]);
  assert.deepEqual(filterPricingGroups(groups, 'codex', 'sol').map((g) => g.modelName), ['gpt-6.2-sol']);
  assert.deepEqual(filterPricingGroups(groups, 'codex', '  '), groups.filter((g) => g.provider === 'codex'));
  assert.deepEqual(filterPricingGroups(groups, 'all', ''), groups);
  assert.deepEqual(filterPricingGroups(groups, 'all', 'unknown-model'), []);
});

test('同一模型的多个档位聚合成一张卡片，档位按标准顺序排列', () => {
  const groups = groupPricingsByModel([
    row({ id: 3, serviceTier: 'flex', inputPrice: 0.625 }),
    row({ id: 1, serviceTier: '', isDefault: true }),
    row({ id: 2, serviceTier: 'batch', inputPrice: 0.3 })
  ]);

  assert.equal(groups.length, 1);
  const [group] = groups;
  assert.equal(group.key, 'codex::gpt-5');
  assert.equal(group.standard.id, 1);
  assert.deepEqual(group.tiers.map((t) => t.serviceTier), ['batch', 'flex']);
  assert.equal(group.displayName, 'GPT-5');
  assert.equal(group.isDefault, true);
});

test('两侧同名模型不会并成一张卡片（跨 provider 数据隔离）', () => {
  const groups = groupPricingsByModel([
    row({ id: 1, modelName: 'MiniMax-M2', provider: 'claude', inputPrice: 3 }),
    row({ id: 2, modelName: 'MiniMax-M2', provider: 'codex', inputPrice: 1 })
  ]);

  assert.deepEqual(groups.map((g) => g.key), ['codex::MiniMax-M2', 'claude::MiniMax-M2']);
  assert.equal(groups.find((g) => g.provider === 'claude').standard.inputPrice, 3);
  assert.equal(groups.find((g) => g.provider === 'codex').standard.inputPrice, 1);
});

test('模型按最近新增或修改时间倒序展示，默认模型遵循相同排序', () => {
  const groups = groupPricingsByModel([
    row({ id: 1, modelName: 'default', isDefault: true, createdAt: '2026-09-01', updatedAt: '2026-09-02' }),
    row({ id: 9, modelName: 'new', createdAt: '2026-12-14T10:00:00+08:00', updatedAt: '' }),
    row({ id: 3, modelName: 'edited', createdAt: '2026-10-01', updatedAt: '2026-12-14T10:01:00+08:00' }),
    row({ id: 10, modelName: 'newer', createdAt: '2026-12-14T10:02:00+08:00', updatedAt: '2026-09-01' })
  ]);
  assert.deepEqual(groups.map((g) => g.modelName), ['newer', 'edited', 'new', 'default']);
  assert.equal(groups[0].updatedAt, '2026-12-14T10:02:00+08:00');
});

test('任一档位最近新增或修改都会更新模型排序和卡片更新时间，保留标准档元信息', () => {
  const records = [
    row({ id: 1, modelName: 'tier-edited', displayName: '标准档名称', updatedAt: '2026-10-01' }),
    row({ id: 2, modelName: 'tier-edited', serviceTier: 'fast', displayName: '档位名称', updatedAt: '2026-12-14T10:02:00Z' }),
    row({ id: 3, modelName: 'tier-added', updatedAt: '2026-10-01' }),
    row({ id: 4, modelName: 'tier-added', serviceTier: 'batch', createdAt: '2026-12-14T10:01:00Z', updatedAt: '' }),
    row({ id: 5, modelName: 'standard-edited', updatedAt: '2026-12-14T10:00:00Z' })
  ];
  const original = structuredClone(records);
  const groups = groupPricingsByModel(records);
  assert.deepEqual(groups.map((g) => g.modelName), ['tier-edited', 'tier-added', 'standard-edited']);
  assert.equal(groups[0].displayName, '标准档名称');
  assert.equal(groups[0].updatedAt, '2026-12-14T10:02:00Z');
  assert.equal(groups[1].updatedAt, '2026-12-14T10:01:00Z');
  assert.deepEqual(records, original);
});

test('排序按实际时间比较时区，同一时刻按最新记录 ID 倒序并保持完全相同的顺序稳定', () => {
  const groups = groupPricingsByModel([
    row({ id: 1, modelName: 'same-time-older', updatedAt: '2026-12-14T10:00:00+08:00' }),
    row({ id: 2, modelName: 'actually-older', updatedAt: '2026-12-14T10:30:00+09:00' }),
    row({ id: 3, modelName: 'same-time-newer', updatedAt: '2026-12-14T02:00:00Z' }),
    row({ id: 3, modelName: 'stable', updatedAt: '2026-12-14T02:00:00Z' })
  ]);
  assert.deepEqual(groups.map((g) => g.modelName), ['same-time-newer', 'stable', 'same-time-older', 'actually-older']);
});

test('无有效时间的模型排在最后，同样按记录 ID 倒序', () => {
  const groups = groupPricingsByModel([
    row({ id: 3, modelName: 'invalid', updatedAt: 'invalid', createdAt: '0001-01-01T00:00:00Z' }),
    row({ id: 1, modelName: 'valid', updatedAt: '2026-12-14' }),
    row({ id: 4, modelName: 'missing', updatedAt: null, createdAt: null })
  ]);
  assert.deepEqual(groups.map((g) => g.modelName), ['valid', 'missing', 'invalid']);
  assert.equal(groups[1].updatedAt, '');
  assert.equal(groups[2].updatedAt, '');
});

test('标准档缺失的历史脏数据仍可见可编辑', () => {
  const [group] = groupPricingsByModel([
    row({ id: 9, serviceTier: 'batch', displayName: '孤儿档位', updatedAt: '2026-08-08' })
  ]);

  assert.equal(group.standard, null);
  assert.equal(group.displayName, '孤儿档位');
  assert.equal(group.updatedAt, '2026-08-08');
  assert.equal(group.isDefault, false);
});

test('保存计划：启用的档位按 id 分流新建/更新，取消启用的档位进删除列表', () => {
  const { saves, deletes } = buildTierPayloads({
    modelName: 'gpt-5',
    displayName: 'GPT-5',
    description: '说明',
    provider: 'codex',
    isDefault: true,
    tiers: {
      '': { ...tierValuesFromRecord({ id: 1, inputPrice: 1.25, outputPrice: 10 }) },
      batch: { ...emptyTierValues(), enabled: true, inputPrice: 0.625, outputPrice: 5 },
      flex: { ...tierValuesFromRecord({ id: 7, inputPrice: 0.3 }), enabled: false },
      fast: { ...emptyTierValues() }
    }
  });

  assert.deepEqual(deletes, ['flex']);
  assert.deepEqual(saves.map((s) => [s.serviceTier, s.id]), [['', 1], ['batch', 0]]);

  // 模型级信息落到每一行，「默认」只落标准档
  assert.ok(saves.every((s) => s.modelName === 'gpt-5' && s.displayName === 'GPT-5'));
  assert.equal(saves[0].isDefault, true);
  assert.equal(saves[1].isDefault, false);
  // enabled 是表单态，不能混进后端载荷
  assert.ok(saves.every((s) => !('enabled' in s)));
});

test('标准档是兜底行，enabled=false 也照样保存', () => {
  const { saves, deletes } = buildTierPayloads({
    modelName: 'claude-sonnet-4',
    provider: 'claude',
    tiers: { '': { ...emptyTierValues(), id: 4, enabled: false, inputPrice: 3 } }
  });

  assert.deepEqual(deletes, []);
  assert.deepEqual(saves.map((s) => [s.serviceTier, s.id]), [['', 4]]);
});

test('非 Codex provider 不碰档位行：不新建也不误删历史子行', () => {
  const { saves, deletes } = buildTierPayloads({
    modelName: 'claude-sonnet-4',
    provider: 'claude',
    tiers: {
      '': { ...emptyTierValues(), id: 4, inputPrice: 3 },
      batch: { ...emptyTierValues(), enabled: true, inputPrice: 1.5 },
      flex: { ...tierValuesFromRecord({ id: 8 }), enabled: false }
    }
  });

  assert.deepEqual(deletes, []);
  assert.deepEqual(saves.map((s) => s.serviceTier), ['']);
});
