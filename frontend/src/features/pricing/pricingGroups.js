// ============================================
// 定价分组与档位保存计划
// 纯函数，供定价表单、定价卡片与测试共用
// ============================================

import officialPrices from '../../../../internal/pricing/service/openai-pricing.json' with { type: 'json' };

export const OPENAI_PRICING_URL = officialPrices.source;

// 定价表的档位取值：空串既是标准档定价也是其余档位的兜底，因此没有独立的 'standard' 选项
// （BillingRuleEditor 的 'standard' 是规则选择器语义，与定价行不是同一套取值）
export const PRICING_SERVICE_TIERS = [
  { value: '', label: '标准' },
  { value: 'fast', label: '快速' },
  { value: 'ultrafast', label: '超快速' },
  { value: 'batch', label: '批处理' },
  { value: 'flex', label: '弹性处理' }
];

export const BATCH_FLEX_LABEL = '批处理/弹性处理';

export const serviceTierLabel = (tier) =>
  PRICING_SERVICE_TIERS.find((item) => item.value === tier)?.label || tier;

export const groupPricingSpeeds = (records = []) => {
  const groups = new Map();
  for (const record of records) {
    const key = ['batch', 'flex'].includes(record.serviceTier) ? 'flex_batch' : record.serviceTier || '';
    if (!groups.has(key)) groups.set(key, { key, label: serviceTierLabel(record.serviceTier || ''), records: [] });
    const group = groups.get(key);
    group.records.push(record);
    if (key === 'flex_batch' && group.records.length > 1) group.label = BATCH_FLEX_LABEL;
  }
  return [...groups.values()].sort((a, b) => tierOrder(a.records[0].serviceTier) - tierOrder(b.records[0].serviceTier));
};

const officialPriceByKey = new Map(officialPrices.records.map((record) => [
  `${record.model_name}/${record.service_tier}`, record
]));
const cachePriceFields = {
  cacheReadPrice: 'cache_read_price',
  cacheWritePrice30m: 'cache_write_price_30m',
  cacheWritePrice12h: 'cache_write_price_12h',
  longContextCacheReadPrice: 'long_context_cache_read_price',
  longContextCacheWritePrice: 'long_context_cache_write_price',
  longContextCacheWritePrice12h: 'long_context_cache_write_price_12h'
};
const officialPriceFor = (pricing) => pricing.provider === 'codex'
  ? officialPriceByKey.get(`${pricing.modelName}/${pricing.serviceTier || ''}`) : null;

// 官网的提示词缓存分组也包含部分未公布写入价的模型。各速度沿用模型的分组。
export const hasPromptCaching = (pricing) => pricing.provider === 'codex' && (
  officialPrices.prompt_caching_without_write_prices.includes(pricing.modelName)
  || officialPriceByKey.get(`${pricing.modelName}/`)?.cache_write_price_30m > 0
  || ['cacheWritePrice30m', 'cacheWritePrice12h', 'longContextCacheWritePrice', 'longContextCacheWritePrice12h']
    .some((field) => pricing[field] > 0)
);

export const usesCachedInputOnly = (pricing) => Boolean(officialPriceFor(pricing)) && !hasPromptCaching(pricing);

export const pricingDisplayValue = (pricing, field) => {
  const value = pricing[field];
  const official = officialPriceFor(pricing);
  // 官网缺项用破折号显示，保留自定义单价和已公布价格被手动改为零的情况。
  if (official && cachePriceFields[field] && !official[cachePriceFields[field]] && !value) return null;
  return value ?? null;
};

export const pricingTierNote = (pricing) => {
  const note = officialPrices.tier_notes?.[pricing.serviceTier];
  return pricing.provider === 'codex' && note?.models.includes(pricing.modelName) ? note.text : '';
};

const tierOrder = (tier) => {
  const index = PRICING_SERVICE_TIERS.findIndex((item) => item.value === tier);
  return index < 0 ? PRICING_SERVICE_TIERS.length : index;
};

const pricingTimestamp = (value) => {
  const timestamp = Date.parse(value);
  return Number.isFinite(timestamp) && timestamp > 0 ? timestamp : 0;
};

// 空档位价格。新增档位时用全 0，由调用方决定是否从标准档带入初值——
// 直接继承标准档价会让用户以为已配好，实际是拿标准价在给折扣档计费
export const emptyTierValues = () => ({
  id: 0,
  enabled: false,
  inputPrice: 0,
  outputPrice: 0,
  cacheCreationPrice5m: 0,
  cacheCreationPrice1h: 0,
  cacheWritePrice30m: 0,
  cacheWritePrice12h: 0,
  longContextCacheWritePrice12h: 0,
  cacheReadPrice: 0,
  longContextThreshold: 0,
  longContextInputPrice: 0,
  longContextCacheReadPrice: 0,
  longContextCacheWritePrice: 0,
  longContextOutputPrice: 0
});

// 从后端记录还原单个档位的价格字段
export const tierValuesFromRecord = (record = {}) => ({
  id: record.id || 0,
  enabled: true,
  inputPrice: record.inputPrice ?? 0,
  outputPrice: record.outputPrice ?? 0,
  cacheCreationPrice5m: record.cacheCreationPrice5m ?? 0,
  cacheCreationPrice1h: record.cacheCreationPrice1h ?? 0,
  cacheWritePrice30m: record.cacheWritePrice30m ?? record.cacheCreationPrice5m ?? 0,
  cacheWritePrice12h: record.cacheWritePrice12h ?? 0,
  longContextCacheWritePrice12h: record.longContextCacheWritePrice12h ?? 0,
  cacheReadPrice: record.cacheReadPrice ?? 0,
  longContextThreshold: record.longContextThreshold ?? 0,
  longContextInputPrice: record.longContextInputPrice ?? 0,
  longContextCacheReadPrice: record.longContextCacheReadPrice ?? 0,
  longContextCacheWritePrice: record.longContextCacheWritePrice ?? 0,
  longContextOutputPrice: record.longContextOutputPrice ?? 0
});

/**
 * 按 (provider, modelName) 把定价行聚合成「一个模型」。
 *
 * 同一模型可以配置多个速度档位，后端唯一键为 (provider, model_name, service_tier)。不聚合的话，
 * 一个模型会摊成多张卡片，让人误以为「一个模型只能选一个档位」，且 React key 会因同名重复。
 *
 * provider 必须参与分组键：两侧模型名空间会重叠，只按模型名聚合会把 Claude 与 Codex
 * 的同名模型并成一张卡片。
 */
export const groupPricingsByModel = (records = []) => {
  const groups = new Map();

  for (const record of records) {
    const provider = record.provider || 'claude';
    const key = `${provider}::${record.modelName}`;
    let group = groups.get(key);
    if (!group) {
      group = { key, provider, modelName: record.modelName, standard: null, tiers: [], updatedAt: '', latestRecordId: 0 };
      groups.set(key, group);
    }
    const latestTime = pricingTimestamp(record.updatedAt) >= pricingTimestamp(record.createdAt) ? record.updatedAt : record.createdAt;
    if (pricingTimestamp(latestTime) > pricingTimestamp(group.updatedAt)) group.updatedAt = latestTime;
    group.latestRecordId = Math.max(group.latestRecordId, Number(record.id) || 0);
    if (record.serviceTier) {
      group.tiers.push(record);
    } else {
      group.standard = record;
    }
  }

  for (const group of groups.values()) {
    group.tiers.sort((a, b) => tierOrder(a.serviceTier) - tierOrder(b.serviceTier));
    // 模型级信息取标准档；标准档缺失（历史脏数据）时退到第一条档位子行，
    // 至少让卡片可见、可编辑，否则这些行只能靠改库删掉
    const primary = group.standard || group.tiers[0] || {};
    group.displayName = primary.displayName || '';
    group.description = primary.description || '';
    // 「默认」是 provider 级兜底行的属性，档位子行没有这个语义
    group.isDefault = Boolean(group.standard?.isDefault);
  }

  // 任一档位新增或修改都会将模型前移，同一秒内新增的记录按 ID 倒序。
  return Array.from(groups.values()).sort((a, b) =>
    pricingTimestamp(b.updatedAt) - pricingTimestamp(a.updatedAt) || b.latestRecordId - a.latestRecordId
  );
};

export const filterPricingGroups = (groups, provider, query) => {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  return groups.filter((group) => {
    if (provider !== 'all' && group.provider !== provider) return false;
    const name = `${group.modelName} ${group.displayName}`.toLowerCase();
    return terms.every((term) => name.includes(term));
  });
};

/**
 * 把表单的多档位数据拆成后端调用计划。
 *
 * 保存一次要落多行：启用的档位按 id 走新建或更新，取消启用且原本存在的档位要删除。
 *
 * @param {Object} form - { modelName, displayName, description, provider, isDefault, tiers }
 * @returns {{saves: Array, deletes: string[]}} saves 中 id>0 走更新、id===0 走新建
 */
export const buildTierPayloads = (form = {}) => {
  const saves = [];
  const deletes = [];
  const tiers = form.tiers || {};

  for (const { value: tier } of PRICING_SERVICE_TIERS) {
    // 档位子行仅 Codex 适用，其余 provider 只处理标准档，不误删历史子行
    if (tier !== '' && form.provider !== 'codex') continue;

    const values = tiers[tier];
    if (!values) continue;

    // 标准档是该模型的兜底行，永远存在，不可停用
    const enabled = tier === '' ? true : Boolean(values.enabled);
    if (!enabled) {
      if (values.id > 0) deletes.push(tier);
      continue;
    }

    const prices = { ...values };
    delete prices.enabled;
    saves.push({
      ...prices,
      id: values.id || 0,
      modelName: form.modelName,
      displayName: form.displayName,
      description: form.description,
      provider: form.provider,
      serviceTier: tier,
      // 「默认」是 provider 级兜底行的属性，档位子行不带这个标记
      isDefault: tier === '' ? Boolean(form.isDefault) : false
    });
  }

  return { saves, deletes };
};
