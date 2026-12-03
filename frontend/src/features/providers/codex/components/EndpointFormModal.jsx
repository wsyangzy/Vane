import { useState } from 'react';
import { Clock3, Database, KeyRound, Pencil, Route, Save, ShieldOff, X } from 'lucide-react';
import { Button, CustomSelect, SegmentedTabs } from '@/shared/ui/index.js';
import { renderModalPortal } from '@/shared/ui/modalPortal.js';
import { isSubscriptionGroup } from '@/features/providers/shared/subscriptions/subscriptionSettings.js';
import { isWailsEnvironment } from '@/services/wails/index.js';
import { formatMultiplierExpression } from '@/shared/lib/multiplier.js';
import { CODEX_ENDPOINT_FORM_TABS, getNextCodexEndpointPriority, BILLING_OUTPUT_TOKEN_SOURCE_OPTIONS, formatEndpointTimeoutInputValue, parseEndpointTimeoutPayload, parseEndpointPriorityPayload } from '../model.js';
import { EndpointToggleTile } from './EndpointToggleTile.jsx';
import EndpointPathPolicy from './EndpointPathPolicy.jsx';
import FieldErrorBubble from '@/features/providers/shared/FieldErrorBubble.jsx';

const EndpointFormModal = ({ mode, channel, endpoint, credentialGroup, initialSetup = false, loading, serverError, onCancel, onSave, embedded = false, formId, pathStrategyOverride, setupSection, onSectionReady, onCredentialGroupChange }) => {
  const [name, setName] = useState(endpoint?.name || '');
  const [baseURL, setBaseURL] = useState(endpoint?.baseURL || endpoint?.base_url || '');
  const [pathStrategy, setPathStrategy] = useState(endpoint?.pathStrategy || endpoint?.path_strategy || (mode === 'edit' ? 'legacy' : 'v1'));
  const [storedActiveTab, setActiveTab] = useState('basic');
  const activeTab = setupSection || storedActiveTab;
  const credentialGroups = channel?.credentialGroups || [];
  const defaultCredentialGroup =
    credentialGroups.find((group) => group.isDefault || group.is_default) || credentialGroups[0] || null;
  const initialCredentialGroupId =
    endpoint?.credentialGroupId || endpoint?.credential_group_id || credentialGroup?.id || defaultCredentialGroup?.id || 0;
  const [credentialGroupId, setCredentialGroupId] = useState(initialCredentialGroupId);
  const selectedCredentialGroup =
    credentialGroups.find((group) => Number(group.id) === Number(credentialGroupId)) ||
    credentialGroup ||
    defaultCredentialGroup;
  const subscriptionGroup = isSubscriptionGroup(selectedCredentialGroup);
  const selectedCredentialGroupId = Number(selectedCredentialGroup?.id || credentialGroupId || 0);
  const credentialGroupOptions = [
    ...(!credentialGroups.some((group) => Number(group.id) === selectedCredentialGroupId) && selectedCredentialGroupId > 0
      ? [{ value: String(selectedCredentialGroupId), label: `${selectedCredentialGroup?.name || '当前分组'} (当前)` }]
      : []),
    ...credentialGroups.map((group) => ({
      value: String(group.id),
      label: `${group.name || '默认分组'}${group.isDefault || group.is_default ? ' · 默认' : ''}`
    }))
  ];
  const isEdit = mode === 'edit';
  const initialPriority = getNextCodexEndpointPriority(channel, initialCredentialGroupId);
  const [priority, setPriority] = useState(() => (isEdit ? String(endpoint?.priority ?? initialPriority) : ''));
  const [timeoutSeconds, setTimeoutSeconds] = useState(formatEndpointTimeoutInputValue(endpoint?.timeoutSeconds ?? endpoint?.timeout_seconds ?? 0));
  const failoverEnabled = endpoint?.failoverEnabled !== false;
  const [skipHealthCheck, setSkipHealthCheck] = useState(Boolean(endpoint?.skipHealthCheck || endpoint?.skip_health_check));
  const [fieldErrors, setFieldErrors] = useState({});
  const [fieldErrorAttempt, setFieldErrorAttempt] = useState(0);
  const isWails = isWailsEnvironment();
  const modalTopPadding = isWails ? 48 : 16;
  const modalBottomPadding = 16;
  const modalMaxHeight = `calc(100vh - ${modalTopPadding + modalBottomPadding}px)`;
  const groupMultiplierItems = [
    ['总', selectedCredentialGroup?.costMultiplier ?? 1],
    ['输入', selectedCredentialGroup?.inputCostMultiplier ?? 1],
    ['输出', selectedCredentialGroup?.outputCostMultiplier ?? 1],
    ['缓存读取', selectedCredentialGroup?.cacheReadCostMultiplier ?? 1],
    ['缓存创建', selectedCredentialGroup?.cacheCreationCostMultiplier ?? 1],
    ['Long context', selectedCredentialGroup?.longContextCostMultiplier ?? 1]
  ];
  const groupBillingSource = selectedCredentialGroup?.billingOutputTokenSource || 'output_tokens';
  const groupBillingLabel = BILLING_OUTPUT_TOKEN_SOURCE_OPTIONS.find((option) => option.value === groupBillingSource)?.label || groupBillingSource;

  const setEndpointFieldError = (field, message) => {
    setFieldErrors({ [field]: message });
    setFieldErrorAttempt((attempt) => attempt + 1);
  };

  const clearEndpointFieldError = (field) => {
    setFieldErrors((current) => {
      if (!current[field]) return current;
      const next = { ...current };
      delete next[field];
      return next;
    });
  };

  const validateBasic = (trimmedName, trimmedURL) => {
    if (!trimmedName) {
      setActiveTab('basic');
      setEndpointFieldError('name', '端点名称不能为空');
      return false;
    }
    clearEndpointFieldError('name');
    if (!trimmedURL) {
      setActiveTab('basic');
      setEndpointFieldError('baseURL', 'base_url 不能为空');
      return false;
    }
    if (!/^https?:\/\//i.test(trimmedURL)) {
      setActiveTab('basic');
      setEndpointFieldError('baseURL', 'base_url 必须以 http:// 或 https:// 开头');
      return false;
    }
    clearEndpointFieldError('baseURL');
    return true;
  };

  const handleSubmit = async (event) => {
    event.preventDefault();
    const trimmedName = name.trim();
    const trimmed = subscriptionGroup ? 'https://chatgpt.com/backend-api/codex' : baseURL.trim();
    if (!validateBasic(trimmedName, trimmed)) return;
    if (setupSection === 'basic' || setupSection === 'path') {
      onSectionReady?.();
      return;
    }
    const priorityResult = parseEndpointPriorityPayload(priority);
    if (priorityResult.error) {
      setActiveTab('routing');
      setEndpointFieldError('priority', priorityResult.error);
      return;
    }
    clearEndpointFieldError('priority');
    const timeoutResult = parseEndpointTimeoutPayload(timeoutSeconds);
    if (timeoutResult.error) {
      setActiveTab('routing');
      setEndpointFieldError('timeoutSeconds', timeoutResult.error);
      return;
    }
    clearEndpointFieldError('timeoutSeconds');
    await onSave?.({
      name: trimmedName,
      baseURL: trimmed,
      pathStrategy: subscriptionGroup ? 'legacy' : pathStrategyOverride || pathStrategy,
      credentialGroupId: selectedCredentialGroupId,
      failoverEnabled,
      skipHealthCheck,
      priority: priorityResult.priority,
      timeoutSeconds: timeoutResult.timeoutSeconds
    });
  };

  return (embedded ? content => content : renderModalPortal)(
    <div
      className={embedded ? 'contents' : 'fixed inset-0 z-[100] flex items-start justify-center overflow-y-auto bg-slate-900/30 px-4 pb-4 backdrop-blur-sm animate-fade-in'}
      style={embedded ? undefined : { paddingTop: `${modalTopPadding}px` }}
    >
      <div
        className={embedded ? 'channel-setup-embedded' : 'flex w-full max-w-2xl flex-col overflow-hidden rounded-2xl bg-white shadow-xl'}
        style={embedded ? undefined : { maxHeight: modalMaxHeight }}
      >
        {!embedded && <div className="flex items-center justify-between border-b border-slate-100 px-6 py-4">
          <div>
            <h2 className="text-lg font-semibold text-slate-900">{initialSetup ? '添加渠道 · 3/3' : isEdit ? '编辑端点' : '新建端点'}</h2>
            {initialSetup && <p className="mt-0.5 text-xs text-slate-500">配置首个端点，确认后创建渠道</p>}
          </div>
          <button
            type="button"
            onClick={onCancel}
            className="rounded-lg p-2 text-slate-400 transition-colors hover:bg-slate-100 hover:text-slate-700"
            disabled={loading}
            aria-label="关闭"
          >
            <X size={20} />
          </button>
        </div>}

        <form id={formId} className="flex min-h-0 flex-1 flex-col overflow-hidden" onSubmit={handleSubmit} autoComplete="off">
          {!setupSection && <div className="flex-shrink-0 border-b border-slate-100 bg-slate-50/70 px-6 py-3">
            <SegmentedTabs
              tabs={subscriptionGroup || embedded ? CODEX_ENDPOINT_FORM_TABS : [...CODEX_ENDPOINT_FORM_TABS, { key: 'path', label: '接口路径' }]}
              activeTab={activeTab}
              onChange={setActiveTab}
              disabled={loading}
              className={subscriptionGroup || embedded ? 'grid-cols-2' : 'grid-cols-3'}
              buttonPaddingClass="px-2 sm:px-3"
            />
          </div>}
          <div className={`space-y-4 overflow-y-auto px-6 py-6 ${embedded ? 'channel-setup-fields' : ''}`}>
            {((!embedded && Object.values(fieldErrors).some(Boolean)) || serverError) && (
              <div role="alert" className="rounded-lg border border-rose-200 bg-rose-50 px-4 py-3 text-sm text-rose-700">
                {serverError || Object.values(fieldErrors).find(Boolean)}
              </div>
            )}

            {activeTab === 'basic' && <div className="rounded-xl border border-slate-200 bg-slate-50/70 p-3">
              <div className="flex items-center gap-2 text-xs font-medium text-slate-700">
                <KeyRound size={14} />
                归属凭证分组
              </div>
              <div className="mt-2 flex min-w-0 flex-wrap items-center gap-2 text-xs">
                <span className="inline-flex max-w-full items-center gap-1 rounded-md bg-white px-2.5 py-1.5 font-medium text-slate-700">
                  <span className="truncate">{selectedCredentialGroup?.name || '默认分组'}</span>
                  {(selectedCredentialGroup?.isDefault || selectedCredentialGroup?.is_default) && (
                    <span className="rounded bg-emerald-50 px-1 text-[10px] font-semibold text-emerald-600">默认</span>
                  )}
                </span>
                {groupMultiplierItems.map(([label, value]) => (
                  <span key={label} className="inline-flex items-center gap-1 rounded-md bg-white px-2 py-1 font-mono text-[11px] font-semibold text-slate-600">
                    <span className="font-sans text-[10px] font-medium text-slate-400">{label}</span>
                    {formatMultiplierExpression(Number(value) || 1, 3)}x
                  </span>
                ))}
                <span className="inline-flex min-w-0 items-center gap-1 rounded-md bg-white px-2 py-1 text-[11px] font-medium text-slate-500">
                  <Database size={11} />
                  <span className="truncate">{groupBillingLabel}</span>
                </span>
              </div>
            </div>}

            {activeTab === 'basic' ? (
              <div className="space-y-4">
                <h3 className="text-sm font-semibold uppercase tracking-wide text-slate-500">基本信息</h3>

                <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <div>
                    <label className="mb-1.5 block text-sm font-medium text-slate-700">
                      渠道 <span className="text-rose-500">*</span>
                    </label>
                    <input
                      type="text"
                      value={channel?.name || ''}
                      disabled
                      className="w-full cursor-not-allowed rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-sm text-slate-400"
                    />
                    <p className="mt-1 text-xs text-slate-400">用于分块展示端点，并作为故障转移的第一层边界</p>
                  </div>

                  <div>
                    <label className="mb-1.5 block text-sm font-medium text-slate-700">凭证分组</label>
                    <CustomSelect
                      options={credentialGroupOptions}
                      value={String(selectedCredentialGroupId || '')}
                      onChange={(value) => {
                        const nextCredentialGroupId = Number(value) || 0;
                        setCredentialGroupId(nextCredentialGroupId);
                        onCredentialGroupChange?.(nextCredentialGroupId);
                        if (isEdit) {
                          if (nextCredentialGroupId !== Number(initialCredentialGroupId || 0)) {
                            setPriority(String(getNextCodexEndpointPriority(channel, nextCredentialGroupId)));
                          } else {
                            setPriority(String(endpoint?.priority ?? getNextCodexEndpointPriority(channel, nextCredentialGroupId)));
                          }
                        }
                        clearEndpointFieldError('priority');
                      }}
                      disabled={loading || credentialGroupOptions.length === 0}
                      size="md"
                      fullWidth
                      placeholder="请选择凭证分组"
                    />
                    <p className="mt-1 text-xs text-slate-400">
                      {subscriptionGroup ? '使用该分组所选的订阅账号或客户端登录凭证' : '端点归属到该分组后复用其中的 API Key 与默认倍率'}
                    </p>
                  </div>

                  <div>
                    <label className="mb-1.5 block text-sm font-medium text-slate-700">
                      端点名称 <span className="text-rose-500">*</span>
                    </label>
                    <FieldErrorBubble error={embedded ? fieldErrors.name : undefined} attempt={fieldErrorAttempt}>
                    <input
                      type="text"
                      autoFocus
                      value={name}
                      onChange={(event) => {
                        setName(event.target.value);
                        if (!embedded) clearEndpointFieldError('name');
                      }}
                      placeholder="e.g. api-primary"
                      aria-invalid={fieldErrors.name ? 'true' : undefined}
                      className={`w-full rounded-lg border px-3 py-2 text-sm focus:outline-none focus:ring-2 ${fieldErrors.name ? 'border-rose-300 focus:border-rose-500 focus:ring-rose-500/20' : 'border-slate-200 focus:border-indigo-500 focus:ring-indigo-500/20'}`}
                    />
                    </FieldErrorBubble>
                    <p className="mt-1 text-xs text-slate-400">同一凭证分组下端点名称唯一，仅作 UI 标识</p>
                  </div>

                  <div>
                    <label className="mb-1.5 block text-sm font-medium text-slate-700">
                      URL <span className="text-rose-500">*</span>
                    </label>
                    <FieldErrorBubble error={embedded ? fieldErrors.baseURL : undefined} attempt={fieldErrorAttempt}>
                    <input
                      type="text"
                      value={subscriptionGroup ? 'https://chatgpt.com/backend-api/codex' : baseURL}
                      disabled={loading || subscriptionGroup}
                      onChange={(event) => {
                        setBaseURL(event.target.value);
                        if (!embedded) clearEndpointFieldError('baseURL');
                      }}
                      placeholder="https://api.example.com"
                      aria-invalid={fieldErrors.baseURL ? 'true' : undefined}
                      className={`w-full rounded-lg border px-3 py-2 font-mono text-sm focus:outline-none focus:ring-2 ${fieldErrors.baseURL ? 'border-rose-300 focus:border-rose-500 focus:ring-rose-500/20' : 'border-slate-200 focus:border-indigo-500 focus:ring-indigo-500/20'}`}
                    />
                    </FieldErrorBubble>
                    <p className="mt-1 text-xs text-slate-400">
                      {subscriptionGroup ? '订阅端点固定连接官方 Codex 服务，凭证来源在分组中配置' : '端点只保存线路信息；API Key 与计费倍率来自上方凭证分组'}
                    </p>
                  </div>
                </div>
              </div>
            ) : activeTab === 'path' ? (
              <EndpointPathPolicy channel={channel} credentialGroup={selectedCredentialGroup} endpoint={endpoint} baseURL={baseURL} strategy={pathStrategy} onChange={setPathStrategy} disabled={loading} />
            ) : (
              <div className="space-y-3">
                <section className="rounded-xl border border-slate-200 bg-slate-50/60 p-4">
                  <div className="mb-4 flex min-w-0 flex-wrap items-center justify-between gap-2">
                    <h3 className="flex items-center gap-2 text-sm font-semibold text-slate-800"><Route size={15} className="text-slate-500" />线路选择与超时</h3>
                    <span className="max-w-full truncate rounded-md border border-slate-200 bg-white px-2 py-1 text-xs text-slate-500">{channel?.name} · {selectedCredentialGroup?.name || '默认分组'}</span>
                  </div>
                  <p className="mb-4 text-xs leading-5 text-slate-500">优先级用于同一凭证分组内的多条线路，只有一个端点时可保留默认。渠道与分组的选用在调度方案中配置；实际线路还受可用状态、选路策略和上次成功线路影响。</p>
                  <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                    <div>
                      <label className="mb-1.5 block text-sm font-medium text-slate-700">优先级</label>
                      <FieldErrorBubble error={embedded ? fieldErrors.priority : undefined} attempt={fieldErrorAttempt}>
                      <input
                        type="number"
                        min="0"
                        value={priority}
                        onChange={(event) => {
                          setPriority(event.target.value);
                          if (!embedded) clearEndpointFieldError('priority');
                        }}
                        disabled={loading}
                        aria-invalid={fieldErrors.priority ? 'true' : undefined}
                        className={`w-full rounded-lg border px-3 py-2 text-sm focus:outline-none focus:ring-2 disabled:cursor-not-allowed disabled:bg-slate-50 disabled:text-slate-400 ${fieldErrors.priority ? 'border-rose-300 focus:border-rose-500 focus:ring-rose-500/20' : 'border-slate-200 focus:border-indigo-500 focus:ring-indigo-500/20'}`}
                        placeholder={isEdit ? '0 = 最高优先级' : `留空自动分配 P${getNextCodexEndpointPriority(channel, selectedCredentialGroupId)}`}
                      />
                      </FieldErrorBubble>
                      <p className="mt-1 text-xs text-slate-400">
                        {isEdit ? '数字越小越优先；同分组优先级相同则交换。' : `留空分配 P${getNextCodexEndpointPriority(channel, selectedCredentialGroupId)}；数字越小越优先。`}
                      </p>
                    </div>

                    <div>
                      <label className="mb-1.5 block text-sm font-medium text-slate-700">非流式超时（秒）</label>
                      <FieldErrorBubble error={embedded ? fieldErrors.timeoutSeconds : undefined} attempt={fieldErrorAttempt}>
                      <input
                        type="number"
                        min="0"
                        step="1"
                        value={timeoutSeconds}
                        onChange={(event) => {
                          setTimeoutSeconds(event.target.value);
                          if (!embedded) clearEndpointFieldError('timeoutSeconds');
                        }}
                        disabled={loading}
                        aria-invalid={fieldErrors.timeoutSeconds ? 'true' : undefined}
                        className={`w-full rounded-lg border px-3 py-2 text-sm focus:outline-none focus:ring-2 disabled:cursor-not-allowed disabled:bg-slate-50 disabled:text-slate-400 ${fieldErrors.timeoutSeconds ? 'border-rose-300 focus:border-rose-500 focus:ring-rose-500/20' : 'border-slate-200 focus:border-indigo-500 focus:ring-indigo-500/20'}`}
                        placeholder="跟随全局设置"
                      />
                      </FieldErrorBubble>
                      <p className="mt-1 text-xs leading-5 text-slate-500">留空或 0 跟随全局，正整数覆盖此端点。</p>
                    </div>
                  </div>
                  <p className="mt-3 flex items-start gap-2 border-t border-slate-200/70 pt-3 text-xs leading-5 text-slate-500"><Clock3 size={13} className="mt-1 shrink-0" />此处限制非流式请求的总等待时间；流式响应头超时在「设置 → 请求控制」中调整。</p>
                </section>

                <EndpointToggleTile
                  label="跳过健康检查"
                  description={subscriptionGroup ? '官方订阅不发送定时探测，健康状态由真实请求验证。' : '开启后跳过定时探测；关闭时仍需全局开启，且分组被当前调度方案选用。'}
                  icon={ShieldOff}
                  checked={skipHealthCheck}
                  onChange={setSkipHealthCheck}
                  disabled={loading || subscriptionGroup}
                />
              </div>
            )}
          </div>

          {!embedded && <div className="flex flex-shrink-0 items-center justify-end gap-3 border-t border-slate-100 bg-white px-6 py-4">
            <Button type="button" variant="ghost" onClick={onCancel} disabled={loading}>
              取消
            </Button>
            <Button variant="primary" icon={isEdit ? Pencil : Save} loading={loading} type="submit">
              {initialSetup ? '完成创建' : isEdit ? '保存修改' : '创建端点'}
            </Button>
          </div>}
        </form>
      </div>
    </div>
  );
};

export { EndpointFormModal };
