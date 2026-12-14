import { hasPromptCaching, pricingDisplayValue } from './pricingGroups.js';

const PricingRates = ({ pricing, fields, fieldMapping }) => {
  const promptCaching = hasPromptCaching(pricing);
  const visibleFields = promptCaching ? fields : fields.filter(({ field }) => !field.startsWith('cacheWrite'));
  const renderRates = (definitions) => <dl className="pricing-rate-list">{definitions.map(({ field, label }) => {
    const value = pricingDisplayValue(pricing, fieldMapping?.[field] || field);
    return <div key={field} data-field={field}><dt>{label}</dt><dd>{value === null ? '—' : <><span>$</span>{value}</>}</dd></div>;
  })}</dl>;

  if (!promptCaching) return renderRates(visibleFields);
  return <div className="pricing-rates">
    {renderRates(visibleFields.filter(({ field }) => !field.startsWith('cache')))}
    <section className="pricing-prompt-caching" aria-label="提示词缓存">
      <h4>提示词缓存</h4>
      {renderRates(visibleFields.filter(({ field }) => field.startsWith('cache')))}
    </section>
  </div>;
};

export default PricingRates;
