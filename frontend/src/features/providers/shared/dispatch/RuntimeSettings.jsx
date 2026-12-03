import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AlertCircle, CheckCircle2, Hash, Save, X } from 'lucide-react';
import { Button, ConfirmDialog } from '@/shared/ui/index.js';
import { batchUpdateSettings, getSettingsByScope, resetSettingsByScope } from '@/services/wails/settings.js';
import { getChannels } from '@/services/wails/claude-channels.js';
import { getErrorMessage } from '@/shared/lib/errorMessage.js';
import { runtimeSettingSections, settingsForRuntimeSection } from '@/shared/lib/settingsSections.js';
import { SettingItem, SettingsSection } from '@/features/settings/components/index.js';
import { buildSettingsUpdates } from '@/features/settings/settingsUpdates.js';

const settingKey = setting => `global.${setting.category}.${setting.key}`;

function ChannelOverrideRow({ channel, override, ratioDraft, disabled, onToggleOverride, onUpdateOverride, onRatioChange, onRatioBlur }) {
  const ratioValue = ratioDraft ?? String(override?.estimation_ratio ?? 4);
  const invalidRatio = ratioDraft !== undefined && (!ratioDraft.trim() || !Number.isFinite(Number(ratioDraft)) || Number(ratioDraft) <= 0);

  return <div className="flex min-w-0 flex-wrap items-center gap-3 py-2.5">
    <div className="min-w-0 flex-1">
      <p className="wrap-anywhere text-xs font-medium text-slate-700">{channel.name}</p>
      <p className="mt-0.5 text-[11px] text-slate-400">{override ? '使用此渠道的独立设置' : '跟随全局设置'}</p>
    </div>
    <label className="flex shrink-0 items-center gap-2 text-[11px] text-slate-600">
      <input type="checkbox" aria-label={`${channel.name}单独设置`} checked={Boolean(override)} disabled={disabled} onChange={event => onToggleOverride(channel, event.target.checked)} className="accent-indigo-600" />
      单独设置
    </label>
    {override && <div className="flex min-w-0 flex-wrap items-center justify-end gap-3">
      <label className="flex shrink-0 items-center gap-2 text-[11px] text-slate-600">
        <input type="checkbox" aria-label={`${channel.name}转发 Token 预估`} checked={Boolean(override.enabled)} disabled={disabled} onChange={event => onUpdateOverride(channel.id, { ...override, enabled: event.target.checked })} className="accent-indigo-600" />
        转发上游
      </label>
      <label className="flex items-center gap-2 text-[11px] text-slate-600">
        <span>估算比例</span>
        <input
          type="number"
          min="0.1"
          step="0.1"
          aria-label={`${channel.name}本地估算比例`}
          aria-invalid={invalidRatio}
          value={ratioValue}
          disabled={disabled}
          onChange={event => onRatioChange(channel, override, event.target.value)}
          onBlur={() => onRatioBlur(channel.id)}
          className="h-8 w-20 rounded-lg border border-slate-300 bg-white px-2 text-xs text-slate-700 outline-none focus:border-indigo-400 focus:ring-2 focus:ring-indigo-100 aria-invalid:border-rose-400 disabled:bg-slate-50"
        />
      </label>
    </div>}
  </div>;
}

export default function RuntimeSettings({ provider, refreshToken, onBusyChange, onApplied }) {
  const sections = useMemo(() => runtimeSettingSections(provider), [provider]);
  const [settings, setSettings] = useState([]);
  const [channels, setChannels] = useState([]);
  const [changes, setChanges] = useState({});
  const [ratioDrafts, setRatioDrafts] = useState({});
  const loadKey = `${provider}:${refreshToken ?? ''}`;
  const [loadedKey, setLoadedKey] = useState(null);
  const loading = loadedKey !== loadKey;
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const noticeTimer = useRef(null);
  const noticeSequence = useRef(0);
  const [resetSection, setResetSection] = useState(null);
  const generation = useRef(0);
  const busy = loading || saving;
  const overridesKey = 'global.token_counting.channel_overrides';
  const changeCount = Object.keys(changes).length + (changes[overridesKey] === undefined ? Object.keys(ratioDrafts).length : 0);
  const invalidRatioDraft = Object.values(ratioDrafts).some(value => !value.trim() || !Number.isFinite(Number(value)) || Number(value) <= 0);

  const clearNotice = useCallback(() => {
    if (noticeTimer.current) window.clearTimeout(noticeTimer.current);
    noticeTimer.current = null;
    setNotice(null);
  }, []);

  const showNotice = useCallback((message) => {
    if (noticeTimer.current) window.clearTimeout(noticeTimer.current);
    const id = ++noticeSequence.current;
    setNotice({ id, message });
    noticeTimer.current = window.setTimeout(() => {
      if (noticeSequence.current === id) {
        setNotice(current => current?.id === id ? null : current);
        noticeTimer.current = null;
      }
    }, 3000);
  }, []);

  const load = useCallback(() => {
    const request = ++generation.current;
    return Promise.all([
      Promise.all(sections.map(section => getSettingsByScope('global', section.category))),
      getChannels()
    ]).then(([batches, nextChannels]) => {
      if (request !== generation.current) return;
      setSettings(batches.flat()); setChannels(nextChannels); setChanges({}); setRatioDrafts({}); setError(''); clearNotice();
    }).catch((error) => {
      if (request === generation.current) setError(getErrorMessage(error, '读取 Token 预估设置或渠道列表失败，请刷新重试'));
    }).finally(() => {
      if (request === generation.current) setLoadedKey(loadKey);
    });
  }, [sections, loadKey, clearNotice]);
  useEffect(() => {
    const pending = generation;
    load();
    return () => { pending.current++; };
  }, [load, refreshToken]);
  useEffect(() => { onBusyChange?.(busy); return () => onBusyChange?.(false); }, [busy, onBusyChange]);

  const currentValue = setting => setting ? changes[settingKey(setting)] ?? setting.value : '';
  const change = (category, key, value) => {
    clearNotice(); setError('');
    setChanges(previous => {
      const next = { ...previous }, id = `global.${category}.${key}`;
      const original = settings.find(setting => settingKey(setting) === id);
      if (String(value) === String(original?.value)) delete next[id];
      else next[id] = value;
      return next;
    });
  };

  const overridesSetting = settings.find(setting => setting.key === 'channel_overrides');
  let channelOverrides = {};
  try {
    const parsed = JSON.parse(currentValue(overridesSetting) || '{}');
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) channelOverrides = parsed;
  } catch {
    channelOverrides = {};
  }
  const updateChannelOverride = (channelId, nextOverride) => {
    const next = { ...channelOverrides };
    if (nextOverride) next[channelId] = nextOverride;
    else delete next[channelId];
    change('token_counting', 'channel_overrides', JSON.stringify(next));
  };
  const globalEnabled = currentValue(settings.find(setting => setting.key === 'enabled')) === 'true';
  const globalRatio = currentValue(settings.find(setting => setting.key === 'estimation_ratio')) || '4.0';
  const revert = (category, key) => {
    clearNotice(); setError('');
    setChanges(previous => {
      const next = { ...previous }; delete next[`global.${category}.${key}`]; return next;
    });
  };
  const clearChannelRatioDraft = channelId => setRatioDrafts(previous => {
    const next = { ...previous };
    delete next[channelId];
    return next;
  });
  const toggleChannelOverride = (channel, enabled) => {
    clearChannelRatioDraft(channel.id);
    updateChannelOverride(channel.id, enabled ? { enabled: globalEnabled, estimation_ratio: Number(globalRatio) || 4 } : null);
  };
  const changeChannelRatio = (channel, override, value) => {
    setRatioDrafts(previous => ({ ...previous, [channel.id]: value }));
    const ratio = Number(value);
    if (value.trim() && Number.isFinite(ratio) && ratio > 0) {
      updateChannelOverride(channel.id, { ...override, estimation_ratio: ratio });
    }
  };
  const save = async () => {
    if (busy || !changeCount) return;
    if (invalidRatioDraft) { setError('每个渠道的本地估算比例都必须大于 0'); return; }
    const request = generation.current;
    const updates = buildSettingsUpdates(changes);
    setSaving(true); setError(''); clearNotice();
    try {
      await batchUpdateSettings({ settings: updates });
      if (request !== generation.current) return;
      setSettings(previous => previous.map(setting => ({ ...setting, value: changes[settingKey(setting)] ?? setting.value })));
      setChanges({});
      setRatioDrafts({});
      await onApplied?.();
      if (request === generation.current) showNotice('Token 预估设置已保存并生效');
    } catch (error) {
      if (request === generation.current) setError(getErrorMessage(error, '保存 Token 预估设置失败'));
    } finally {
      if (request === generation.current) setSaving(false);
    }
  };
  const reset = async () => {
    const section = resetSection, request = generation.current;
    if (!section || busy) return;
    setResetSection(null); setSaving(true); setError(''); clearNotice(); setRatioDrafts({});
    let applied = false;
    try {
      await resetSettingsByScope('global', section.category);
      applied = true;
      const next = await getSettingsByScope('global', section.category);
      if (request !== generation.current) return;
      setSettings(previous => [...previous.filter(setting => setting.category !== section.category), ...next]);
      setChanges(previous => Object.fromEntries(Object.entries(previous).filter(([key]) => !key.startsWith(`global.${section.category}.`))));
      await onApplied?.();
      if (request === generation.current) showNotice(`${section.title}已恢复默认值`);
    } catch (error) {
      if (request === generation.current) setError(`${applied ? '已重置，但刷新设置失败：' : ''}${getErrorMessage(error, '重置 Token 预估设置失败')}`);
    } finally {
      if (request === generation.current) setSaving(false);
    }
  };

  useEffect(() => () => {
    if (noticeTimer.current) window.clearTimeout(noticeTimer.current);
  }, []);

  const renderSection = section => {
    const items = settingsForRuntimeSection(settings, section).filter(setting => setting.key !== 'channel_overrides');
    const renderItem = setting => <SettingItem key={settingKey(setting)} setting={setting} value={currentValue(setting)} onChange={change} onRevert={revert} hasChange={Object.hasOwn(changes, settingKey(setting))} disabled={busy} />;
    return <section key={section.category} className="min-w-0" aria-label={section.title}>
      <SettingsSection compact title={section.title} icon={Hash} description={`仅 Claude · ${section.description}`} onReset={items.length ? () => setResetSection(section) : undefined} resetDisabled={busy}>
        {items.map(renderItem)}
        {!items.length && <p className="py-3 text-xs text-slate-400">{loading ? '正在读取…' : '未读取到可用配置，请刷新重试。'}</p>}
      </SettingsSection>
    </section>;
  };

  return <section className="min-w-0 space-y-3" aria-label="Claude Token 预估设置">
    <header className="sticky top-0 z-10 flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-xl border border-slate-200 bg-white px-3 py-2">
      <div className="min-w-0"><h2 className="flex items-center gap-1.5 text-sm font-semibold text-slate-800"><Hash size={14} className="text-indigo-500" />Token 预估</h2><p className="mt-0.5 text-[11px] leading-4 text-slate-500">仅用于 Claude 的 Token 预估请求。请求控制、健康检查与调度保护统一在顶部「设置」中配置。</p></div>
      <div className="flex shrink-0 items-center gap-2">{changeCount > 0 && <Button type="button" size="sm" variant="ghost" icon={X} disabled={busy} onClick={() => { setChanges({}); setRatioDrafts({}); clearNotice(); setError(''); }}>撤销修改</Button>}<Button type="button" size="sm" icon={Save} loading={saving} disabled={busy || !changeCount || invalidRatioDraft} onClick={save}>{changeCount ? `保存 (${changeCount})` : '保存'}</Button></div>
    </header>
    {error && <p role="alert" className="flex min-w-0 items-start gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700"><AlertCircle size={14} className="mt-0.5 shrink-0" /><span className="min-w-0 wrap-anywhere">{error}</span></p>}
    {notice && <><style>{`@keyframes runtime-settings-countdown { from { stroke-dashoffset: 0; } to { stroke-dashoffset: 50.27; } } @media (prefers-reduced-motion: reduce) { .runtime-settings-countdown { animation: none; } }`}</style><p key={notice.id} role="status" className="flex min-w-0 items-center gap-2 rounded-lg border border-emerald-200 bg-emerald-50 px-3 py-2 text-xs text-emerald-700"><CheckCircle2 size={14} className="shrink-0" /><span className="min-w-0 flex-1">{notice.message}</span><svg aria-hidden="true" className="h-5 w-5 shrink-0 -rotate-90" viewBox="0 0 20 20"><circle cx="10" cy="10" r="8" stroke="currentColor" strokeWidth="2" fill="none" opacity="0.2" /><circle className="runtime-settings-countdown" cx="10" cy="10" r="8" stroke="#10b981" strokeWidth="2" fill="none" strokeLinecap="round" strokeDasharray="50.27" strokeDashoffset="0" style={{ animation: 'runtime-settings-countdown 3000ms linear forwards' }} /></svg></p></>}
    <div className="min-w-0 space-y-3">{sections.map(renderSection)}
      <section aria-label="Claude 渠道 Token 预估" className="min-w-0">
        <SettingsSection compact title="按渠道单独配置" icon={Hash} description="未单独配置的渠道沿用上方全局开关和估算比例。">
        {channels.length === 0
          ? <p className="py-3 text-xs text-slate-400">尚未创建 Claude 渠道。</p>
          : <div className="divide-y divide-slate-100">{channels.map(channel => <ChannelOverrideRow
            key={channel.id}
            channel={channel}
            override={channelOverrides[String(channel.id)]}
            ratioDraft={ratioDrafts[channel.id]}
            disabled={busy}
            onToggleOverride={toggleChannelOverride}
            onUpdateOverride={updateChannelOverride}
            onRatioChange={changeChannelRatio}
            onRatioBlur={clearChannelRatioDraft}
          />)}</div>}
        </SettingsSection>
      </section>
    </div>
    <ConfirmDialog isOpen={Boolean(resetSection)} title="重置 Token 预估设置" message={resetSection ? `将「${resetSection.title}」恢复为默认值？仅影响 Claude。` : ''} confirmText="重置" onConfirm={reset} onCancel={() => setResetSection(null)} />
  </section>;
}
