import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { AlertCircle, CheckCircle2, Hash, Save, Settings2, X } from 'lucide-react';
import { Button, ConfirmDialog, Tooltip } from '@/shared/ui/index.js';
import { renderModalPortal } from '@/shared/ui/modalPortal.js';
import { batchUpdateSettings, getSettingsByScope, resetSettingsByScope } from '@/services/wails/settings.js';
import { getChannels } from '@/services/wails/claude-channels.js';
import { getErrorMessage } from '@/shared/lib/errorMessage.js';
import { runtimeSettingSections, settingsForRuntimeSection } from '@/shared/lib/settingsSections.js';
import { SettingItem, SettingsSection } from '@/features/settings/components/index.js';
import { buildSettingsUpdates } from '@/features/settings/settingsUpdates.js';

const settingKey = setting => `global.${setting.category}.${setting.key}`;

function trapDialogFocus(event) {
  if (event.key !== 'Tab') return;
  const controls = [...event.currentTarget.querySelectorAll('button:not(:disabled), input:not(:disabled)')]
    .filter(element => element.getClientRects().length > 0);
  const first = controls[0];
  const last = controls.at(-1);
  if (!controls.length) {
    event.preventDefault();
  } else if (event.shiftKey && document.activeElement === first || !event.shiftKey && document.activeElement === last) {
    event.preventDefault();
    (event.shiftKey ? last : first).focus();
  }
}

function ChannelOverrideRow({ channel, override, globalEnabled, globalRatio, disabled, onToggleOverride, onOpenDetails }) {
  const detailsButtonRef = useRef(null);
  const hasOverride = Boolean(override);
  const enabled = hasOverride ? Boolean(override.enabled) : globalEnabled;
  const ratio = hasOverride ? override.estimation_ratio ?? globalRatio : globalRatio;
  const switchLabel = (hasOverride ? enabled : !globalEnabled) ? '单独开启' : '单独关闭';

  return <article aria-label={`渠道 ${channel.name}`} className={`flex min-h-20 min-w-0 items-center justify-between gap-3 rounded-xl border px-3 py-3 transition-colors ${hasOverride ? 'border-indigo-200 bg-indigo-50/40' : 'border-slate-200 bg-white'}`} onDoubleClick={event => {
    if (hasOverride && !disabled && !event.target.closest('button, label, input')) onOpenDetails(channel, detailsButtonRef.current);
  }}>
    <div className="min-w-0 flex-1">
      <div className="flex min-w-0 items-start gap-1.5">
        <p className="min-w-0 wrap-anywhere text-xs font-semibold text-slate-800">{channel.name}</p>
        {hasOverride && <span className="shrink-0 rounded border border-indigo-100 bg-indigo-50 px-1 py-0.5 text-[9px] font-medium leading-3 text-indigo-600">独立</span>}
      </div>
      <p className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px]">
        <span className={`inline-flex items-center gap-1.5 font-medium ${enabled ? 'text-emerald-700' : 'text-slate-500'}`}>
          <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${enabled ? 'bg-emerald-500' : 'bg-slate-300'}`} />
          上游{enabled ? '已启用' : '已停用'}
        </span>
        <span className="text-slate-400">{hasOverride ? `估算比例 ${ratio}` : '跟随全局'}</span>
      </p>
    </div>
    <div className="flex shrink-0 items-center gap-1">
      <Tooltip asChild content="详细配置" disabled={disabled || !hasOverride}>
        <button ref={detailsButtonRef} type="button" aria-label={`${channel.name}详细配置`} disabled={disabled || !hasOverride} onClick={event => onOpenDetails(channel, event.currentTarget)} className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-slate-400 hover:bg-indigo-100/60 hover:text-indigo-600 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-indigo-300 disabled:cursor-not-allowed disabled:opacity-30"><Settings2 size={15} /></button>
      </Tooltip>
      <label className={`relative inline-flex min-h-8 shrink-0 items-center gap-2 rounded-lg px-1 text-[11px] font-medium text-slate-600 ${disabled ? 'cursor-not-allowed' : 'cursor-pointer hover:bg-slate-100/70'}`}>
        <span>{switchLabel}</span>
        <input type="checkbox" aria-label={`${channel.name}${switchLabel}`} checked={hasOverride} disabled={disabled} onChange={event => onToggleOverride(channel, event.target.checked)} className="sr-only peer" />
        <span aria-hidden="true" className={`relative h-5 w-9 rounded-full bg-slate-200 transition-colors peer-checked:bg-indigo-600 peer-focus-visible:outline peer-focus-visible:outline-2 peer-focus-visible:outline-offset-2 peer-focus-visible:outline-indigo-300 after:absolute after:left-0.5 after:top-0.5 after:h-4 after:w-4 after:rounded-full after:bg-white after:shadow-sm after:transition-transform peer-checked:after:translate-x-full ${disabled ? 'opacity-50' : ''}`} />
      </label>
    </div>
  </article>;
}

function ChannelOverrideDetailsDialog({ channel, override, globalRatio, disabled, onApply, onClose }) {
  const titleId = useId();
  const ratioId = useId();
  const ratioHintId = useId();
  const closeRef = useRef(null);
  const [enabled, setEnabled] = useState(Boolean(override.enabled));
  const [ratio, setRatio] = useState(String(override.estimation_ratio ?? globalRatio));
  const invalidRatio = !ratio.trim() || !Number.isFinite(Number(ratio)) || Number(ratio) <= 0;

  useLayoutEffect(() => { closeRef.current?.focus(); }, []);

  const handleKeyDown = event => {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      if (!disabled) onClose();
      return;
    }
    trapDialogFocus(event);
  };

  return renderModalPortal(<div className="fixed inset-0 z-[10010] flex items-center justify-center bg-slate-900/40 p-3 backdrop-blur-sm sm:p-4" onClick={event => { if (event.target === event.currentTarget && !disabled) onClose(); }}>
    <section role="dialog" aria-modal="true" aria-labelledby={titleId} onKeyDown={handleKeyDown} className="flex max-h-[calc(100dvh-2rem)] w-full max-w-md flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
      <header className="flex min-w-0 shrink-0 items-center gap-3 border-b border-slate-100 px-4 py-3">
        <div className="min-w-0 flex-1"><h3 id={titleId} className="wrap-anywhere text-sm font-semibold text-slate-900">{channel.name}</h3><p className="mt-1 text-xs text-slate-500">Token 预估独立配置</p></div>
        <button ref={closeRef} type="button" aria-label="关闭渠道详细配置" disabled={disabled} onClick={onClose} className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-slate-500 hover:bg-slate-100 hover:text-slate-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-indigo-300 focus-visible:ring-offset-2"><X size={18} /></button>
      </header>
      <form className="flex min-h-0 flex-1 flex-col" onSubmit={event => {
        event.preventDefault();
        if (!disabled && !invalidRatio) onApply(channel.id, { ...override, enabled, estimation_ratio: Number(ratio) });
      }}>
        <div className="scrollbar-visible min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain p-4">
          <label className={`flex min-w-0 items-center justify-between gap-3 ${disabled ? 'cursor-not-allowed' : 'cursor-pointer'}`}>
            <span className="min-w-0"><span className="block text-xs font-medium text-slate-700">转发上游 Token 预估</span><span className="mt-1 block text-[11px] leading-4 text-slate-500">关闭后，此渠道使用本地估算。</span></span>
            <span className="relative inline-flex min-h-8 shrink-0 items-center gap-2">
              <span className="text-[11px] text-slate-500">{enabled ? '已启用' : '已停用'}</span>
              <input type="checkbox" aria-label={`${channel.name}转发 Token 预估`} checked={enabled} disabled={disabled} onChange={event => setEnabled(event.target.checked)} className="sr-only peer" />
              <span aria-hidden="true" className="relative h-5 w-9 rounded-full bg-slate-200 transition-colors peer-checked:bg-indigo-600 peer-focus-visible:outline peer-focus-visible:outline-2 peer-focus-visible:outline-offset-2 peer-focus-visible:outline-indigo-300 after:absolute after:left-0.5 after:top-0.5 after:h-4 after:w-4 after:rounded-full after:bg-white after:shadow-sm after:transition-transform peer-checked:after:translate-x-full peer-disabled:opacity-50" />
            </span>
          </label>
          <div className="space-y-2 border-t border-slate-100 pt-4">
            <div className="flex min-w-0 items-center justify-between gap-3">
              <label htmlFor={ratioId} className="text-xs font-medium text-slate-700">本地估算比例</label>
              <input id={ratioId} type="number" inputMode="decimal" min="0" step="any" aria-label={`${channel.name}本地估算比例`} aria-describedby={ratioHintId} aria-invalid={invalidRatio} value={ratio} disabled={disabled} onChange={event => setRatio(event.target.value)} className="h-8 w-24 shrink-0 rounded-lg border border-slate-300 bg-slate-50 px-2 text-right font-mono text-xs text-slate-700 outline-none focus:border-indigo-400 focus:bg-white focus:ring-2 focus:ring-indigo-100 aria-invalid:border-rose-400 disabled:bg-slate-100" />
            </div>
            <p id={ratioHintId} className={`text-[11px] leading-4 ${invalidRatio ? 'text-rose-600' : 'text-slate-500'}`}>{invalidRatio ? '估算比例必须是大于 0 的数字。' : '本地估算时，每个 Token 对应的平均字符数。'}</p>
          </div>
        </div>
        <footer className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-slate-100 bg-slate-50 px-4 py-3">
          <p className="min-w-0 flex-1 text-[11px] leading-4 text-slate-500">应用后返回上层保存生效。</p>
          <div className="flex shrink-0 items-center gap-2"><Button type="button" size="sm" variant="secondary" disabled={disabled} onClick={onClose}>取消</Button><Button type="submit" size="sm" icon={CheckCircle2} disabled={disabled || invalidRatio}>应用</Button></div>
        </footer>
      </form>
    </section>
  </div>, { root: true });
}

function ChannelOverridesDialog({ channels, channelOverrides, globalEnabled, globalRatio, disabled, error, pendingChanges, onToggleOverride, onUpdateOverride, onSave, onClose, triggerRef }) {
  const titleId = useId();
  const closeRef = useRef(null);
  const detailTriggerRef = useRef(null);
  const [detailChannelId, setDetailChannelId] = useState(null);
  const detailChannel = channels.find(channel => channel.id === detailChannelId && channelOverrides[String(channel.id)]);
  const overrideCount = channels.reduce((count, channel) => count + Number(Boolean(channelOverrides[String(channel.id)])), 0);

  useLayoutEffect(() => {
    const previousOverflow = document.body.style.overflow;
    const trigger = triggerRef.current;
    document.body.style.overflow = 'hidden';
    closeRef.current?.focus();
    return () => {
      document.body.style.overflow = previousOverflow;
      trigger?.focus({ preventScroll: true });
    };
  }, [triggerRef]);

  useLayoutEffect(() => {
    if (!detailChannelId) detailTriggerRef.current?.focus({ preventScroll: true });
  }, [detailChannelId]);

  const handleKeyDown = event => {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      if (!disabled) onClose();
      return;
    }
    trapDialogFocus(event);
  };

  const openDetails = (channel, trigger) => {
    detailTriggerRef.current = trigger;
    setDetailChannelId(channel.id);
  };

  const saveAndClose = async () => {
    if (!pendingChanges) {
      onClose();
      return;
    }
    if (await onSave()) onClose();
  };

  return <>{renderModalPortal(<div inert={Boolean(detailChannel)} className="fixed inset-0 z-[10000] flex items-center justify-center bg-slate-900/40 p-3 backdrop-blur-sm sm:p-4" onClick={event => { if (event.target === event.currentTarget && !disabled) onClose(); }}>
    <section role="dialog" aria-modal={detailChannel ? undefined : true} aria-labelledby={titleId} onKeyDown={handleKeyDown} className="flex max-h-[calc(100dvh-2rem)] w-full max-w-4xl flex-col overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-2xl">
      <header className="flex min-w-0 shrink-0 items-center gap-3 border-b border-slate-100 px-4 py-3">
        <span className="shrink-0 rounded-lg bg-indigo-50 p-2 text-indigo-600"><Settings2 size={18} /></span>
        <div className="min-w-0 flex-1"><h2 id={titleId} className="text-sm font-semibold text-slate-900">按渠道单独配置</h2><p className="mt-1 wrap-anywhere text-xs text-slate-500">{globalEnabled ? '打开开关可单独关闭此渠道，关闭开关则跟随全局。' : '打开开关可单独开启此渠道，关闭开关则跟随全局。'}双击独立配置卡片可调整详细参数。</p></div>
        <span className="hidden shrink-0 rounded-full bg-slate-100 px-2.5 py-1 text-[11px] font-medium text-slate-600 sm:inline-flex">{overrideCount} / {channels.length} 个独立配置</span>
        <button ref={closeRef} type="button" aria-label="关闭按渠道单独配置" className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-slate-500 hover:bg-slate-100 hover:text-slate-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-indigo-300 focus-visible:ring-offset-2" disabled={disabled} onClick={onClose}><X size={18} /></button>
      </header>
      <div className="scrollbar-visible min-h-0 flex-1 space-y-3 overflow-y-auto overscroll-contain p-4">
        {error && <p role="alert" className="flex min-w-0 items-start gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700"><AlertCircle size={14} className="mt-0.5 shrink-0" /><span className="min-w-0 wrap-anywhere">{error}</span></p>}
        <div className={`flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs ${globalEnabled ? 'border-emerald-200 bg-emerald-50 text-emerald-800' : 'border-slate-200 bg-slate-50 text-slate-600'}`}>
          <span className="flex items-center gap-2"><span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${globalEnabled ? 'bg-emerald-500' : 'bg-slate-400'}`} />全局上游转发{globalEnabled ? '已启用' : '已停用'}</span>
          <span className="font-mono">全局估算比例 {globalRatio}</span>
        </div>
        {channels.length === 0
          ? <p className="rounded-lg border border-dashed border-slate-200 px-4 py-8 text-center text-xs text-slate-400">尚未创建 Claude 渠道。</p>
          : <div className="grid min-w-0 grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">{channels.map(channel => <ChannelOverrideRow
            key={channel.id}
            channel={channel}
            override={channelOverrides[String(channel.id)]}
            globalEnabled={globalEnabled}
            globalRatio={globalRatio}
            disabled={disabled}
            onToggleOverride={onToggleOverride}
            onOpenDetails={openDetails}
          />)}</div>}
      </div>
      <footer className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-slate-100 bg-slate-50 px-4 py-3">
        <p className="min-w-0 flex-1 text-[11px] leading-4 text-slate-500">保存时会一并应用本页其他待修改项。</p>
        <div className="flex shrink-0 items-center gap-2"><Button type="button" size="sm" variant="secondary" disabled={disabled} onClick={onClose}>关闭</Button><Button type="button" size="sm" icon={pendingChanges ? Save : CheckCircle2} loading={disabled} disabled={disabled} onClick={saveAndClose}>{pendingChanges ? '保存并关闭' : '完成'}</Button></div>
      </footer>
    </section>
  </div>, { root: true })}
    {detailChannel && <ChannelOverrideDetailsDialog
      channel={detailChannel}
      override={channelOverrides[String(detailChannel.id)]}
      globalRatio={globalRatio}
      disabled={disabled}
      onApply={(channelId, override) => { onUpdateOverride(channelId, override); setDetailChannelId(null); }}
      onClose={() => setDetailChannelId(null)}
    />}
  </>;
}

export default function RuntimeSettings({ provider, refreshToken, onBusyChange, onApplied }) {
  const sections = useMemo(() => runtimeSettingSections(provider), [provider]);
  const [settings, setSettings] = useState([]);
  const [channels, setChannels] = useState([]);
  const [changes, setChanges] = useState({});
  const loadKey = `${provider}:${refreshToken ?? ''}`;
  const [loadedKey, setLoadedKey] = useState(null);
  const loading = loadedKey !== loadKey;
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const noticeTimer = useRef(null);
  const noticeSequence = useRef(0);
  const [resetSection, setResetSection] = useState(null);
  const [channelDialogOpen, setChannelDialogOpen] = useState(false);
  const channelDialogTrigger = useRef(null);
  const generation = useRef(0);
  const busy = loading || saving;
  const changeCount = Object.keys(changes).length;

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
      setSettings(batches.flat()); setChannels(nextChannels); setChanges({}); setError(''); clearNotice();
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
  const channelOverrideCount = channels.reduce((count, channel) => count + Number(Boolean(channelOverrides[String(channel.id)])), 0);
  const revert = (category, key) => {
    clearNotice(); setError('');
    setChanges(previous => {
      const next = { ...previous }; delete next[`global.${category}.${key}`]; return next;
    });
  };
  const toggleChannelOverride = (channel, enabled) => {
    updateChannelOverride(channel.id, enabled ? { enabled: !globalEnabled, estimation_ratio: Number(globalRatio) || 4 } : null);
  };
  const openChannelDialog = event => {
    channelDialogTrigger.current = event.currentTarget;
    setChannelDialogOpen(true);
  };
  const closeChannelDialog = useCallback(() => setChannelDialogOpen(false), []);
  const save = async () => {
    if (busy) return false;
    if (!changeCount) return true;
    const request = generation.current;
    const updates = buildSettingsUpdates(changes);
    setSaving(true); setError(''); clearNotice();
    try {
      await batchUpdateSettings({ settings: updates });
      if (request !== generation.current) return false;
      setSettings(previous => previous.map(setting => ({ ...setting, value: changes[settingKey(setting)] ?? setting.value })));
      setChanges({});
      await onApplied?.();
      if (request === generation.current) showNotice('Token 预估设置已保存并生效');
      return true;
    } catch (error) {
      if (request === generation.current) setError(getErrorMessage(error, '保存 Token 预估设置失败'));
      return false;
    } finally {
      if (request === generation.current) setSaving(false);
    }
  };
  const reset = async () => {
    const section = resetSection, request = generation.current;
    if (!section || busy) return;
    setResetSection(null); setSaving(true); setError(''); clearNotice();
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
      <div className="flex shrink-0 items-center gap-2">{changeCount > 0 && <Button type="button" size="sm" variant="ghost" icon={X} disabled={busy} onClick={() => { setChanges({}); clearNotice(); setError(''); }}>撤销修改</Button>}<Button type="button" size="sm" icon={Save} loading={saving} disabled={busy || !changeCount} onClick={save}>{changeCount ? `保存 (${changeCount})` : '保存'}</Button></div>
    </header>
    {error && <p role="alert" className="flex min-w-0 items-start gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700"><AlertCircle size={14} className="mt-0.5 shrink-0" /><span className="min-w-0 wrap-anywhere">{error}</span></p>}
    {notice && <><style>{`@keyframes runtime-settings-countdown { from { stroke-dashoffset: 0; } to { stroke-dashoffset: 50.27; } } @media (prefers-reduced-motion: reduce) { .runtime-settings-countdown { animation: none; } }`}</style><p key={notice.id} role="status" className="flex min-w-0 items-center gap-2 rounded-lg border border-emerald-200 bg-emerald-50 px-3 py-2 text-xs text-emerald-700"><CheckCircle2 size={14} className="shrink-0" /><span className="min-w-0 flex-1">{notice.message}</span><svg aria-hidden="true" className="h-5 w-5 shrink-0 -rotate-90" viewBox="0 0 20 20"><circle cx="10" cy="10" r="8" stroke="currentColor" strokeWidth="2" fill="none" opacity="0.2" /><circle className="runtime-settings-countdown" cx="10" cy="10" r="8" stroke="#10b981" strokeWidth="2" fill="none" strokeLinecap="round" strokeDasharray="50.27" strokeDashoffset="0" style={{ animation: 'runtime-settings-countdown 3000ms linear forwards' }} /></svg></p></>}
    <div className="min-w-0 space-y-3">{sections.map(renderSection)}
      <section aria-label="Claude 渠道 Token 预估" className="min-w-0">
        <SettingsSection compact title="按渠道单独配置" icon={Hash} description="未单独配置的渠道沿用上方全局开关和估算比例。">
        {channels.length === 0
          ? <p className="py-3 text-xs text-slate-400">尚未创建 Claude 渠道。</p>
          : <div className="flex min-w-0 flex-wrap items-center justify-between gap-3 py-2">
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              {channelOverrideCount > 0
                ? <span className="inline-flex items-center gap-1.5 rounded-full border border-indigo-100 bg-indigo-50 px-2.5 py-1 text-[11px] font-medium text-indigo-700"><span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-indigo-500" />独立配置 {channelOverrideCount}</span>
                : <span className="text-xs text-slate-500">全部跟随全局设置</span>}
              <span className="text-xs text-slate-400">共 {channels.length} 个渠道</span>
            </div>
            <Button type="button" size="sm" variant="secondary" icon={Settings2} disabled={busy} onClick={openChannelDialog}>配置渠道</Button>
          </div>}
        </SettingsSection>
      </section>
    </div>
    {channelDialogOpen && <ChannelOverridesDialog
      channels={channels}
      channelOverrides={channelOverrides}
      globalEnabled={globalEnabled}
      globalRatio={globalRatio}
      disabled={busy}
      error={error}
      pendingChanges={Boolean(changeCount)}
      onToggleOverride={toggleChannelOverride}
      onUpdateOverride={updateChannelOverride}
      onSave={save}
      onClose={closeChannelDialog}
      triggerRef={channelDialogTrigger}
    />}
    <ConfirmDialog isOpen={Boolean(resetSection)} title="重置 Token 预估设置" message={resetSection ? `将「${resetSection.title}」恢复为默认值？仅影响 Claude。` : ''} confirmText="重置" onConfirm={reset} onCancel={() => setResetSection(null)} />
  </section>;
}
