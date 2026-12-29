import Tooltip from '@/shared/ui/Tooltip.jsx';
import { useId, useRef, useState } from 'react';
import { ArrowDown, ArrowUp, Check, ChevronDown, KeyRound, Layers, Plus, Trash2, X } from 'lucide-react';
import { Button, CustomSelect } from '@/shared/ui/index.js';
import { formatMultiplierDisplayValue } from '@/shared/lib/multiplier.js';
import { moveProfileChannel, profileChannelIds, selectProfileChannels, updateProfileMembers } from './dispatchState.js';
import ChannelPickerDialog from './ChannelPickerDialog.jsx';
import { DragHandle, OrderInput } from './OrderControls.jsx';
import useDragOrder from './useDragOrder.js';
import { positionProfileChannel, positionProfileGroup, profileGroupIds } from './profileEditingState.js';
import './profileMembers.css';

const iconButton = 'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-slate-400 hover:bg-slate-100 hover:text-slate-700 focus-visible:outline-2 focus-visible:outline-indigo-500 disabled:opacity-30';
const upstreamModes = [
  { value: 'native', label: '按原协议转发' },
  { value: 'chat_non_stream', label: 'Chat Completions · 上游非流' },
];

function GroupTile({ account, member, channelName, groupId, index, count, weighted, busy, active, drag, onPosition, onChange }) {
  const selected = Boolean(member?.enabled);
  const missing = groupId > 0 && !account;
  const name = account?.groupName || (groupId === 0 ? '全部凭证分组' : `分组 ${groupId}（资源不存在）`);
  const toggleSelection = () => {
    if (!busy) onChange({ enabled: !selected });
  };
  const handleTileClick = (event) => {
    if (event.target.closest('button, input, label, select, textarea')) return;
    toggleSelection();
  };

  return <article {...drag.rowProps(groupId)} className="profile-group-tile" data-active={active} data-missing={missing} aria-label={`${channelName} / ${name} 参与调度`} onClick={handleTileClick}>
    <div className="profile-group-tile-main">
      <div className="profile-group-rank" aria-label={`${channelName} / ${name} 优先级`}><span>{String(index + 1).padStart(2, '0')}</span><DragHandle label={`拖动凭证 ${channelName} / ${name}`} {...drag.handleProps(groupId)} /></div>
      <label className="profile-group-toggle">
        <input className="profile-group-checkbox" type="checkbox" aria-label={`${channelName} / ${name} 参与调度`} checked={selected} disabled={busy} onChange={(event) => onChange({ enabled: event.target.checked })} />
        <span className="profile-group-check" aria-hidden="true">{selected && <Check size={12} strokeWidth={3} />}</span>
      </label>
      <span className="profile-group-icon"><KeyRound size={14} /></span>
      <span className="profile-group-identity">
        <span className="profile-group-name">{name}</span>
        {groupId > 0 && account && <span className="profile-group-multiplier">倍率 {formatMultiplierDisplayValue(account.costMultiplier)}</span>}
      </span>
      <div className="profile-group-tile-actions">
        {weighted && <label className="profile-group-weight" data-disabled={!selected}>
          <span>权重</span>
          <input aria-label={`${channelName} / ${name} 调度权重`} type="number" min="1" max="10000" value={member?.weight ?? 1} disabled={busy || !selected} onChange={(event) => onChange({ weight: event.target.value })} />
        </label>}
        <Tooltip asChild content="上移凭证"><button type="button" className={iconButton} aria-label={`上移凭证 ${channelName} / ${name}`} disabled={busy || index === 0} onClick={() => onPosition(index - 1)}><ArrowUp size={13} /></button></Tooltip>
        <Tooltip asChild content="下移凭证"><button type="button" className={iconButton} aria-label={`下移凭证 ${channelName} / ${name}`} disabled={busy || index === count - 1} onClick={() => onPosition(index + 1)}><ArrowDown size={13} /></button></Tooltip>
      </div>
    </div>
  </article>;
}

function ChannelGroups({ profile, channelId, channelName, accounts, busy, onChange }) {
  const ids = profileGroupIds(profile, channelId, accounts);
  const positionGroup = (groupId, position) => onChange(positionProfileGroup(profile, channelId, groupId, position, accounts));
  const drag = useDragOrder(ids, (from, to) => positionGroup(from, ids.indexOf(to)), busy);
  return <div className="profile-group-board" aria-label={`${channelName} 的凭证分组`}>
    <div className="profile-group-grid" role="list">{ids.map((groupId, index) => <GroupTile
    key={groupId}
    channelName={channelName}
    groupId={groupId}
    index={index}
    count={ids.length}
    weighted={profile.strategy === 'weighted'}
    busy={busy}
    active={Boolean(profile.members.find(member => member.channelId === channelId && member.groupId === groupId)?.enabled)}
    drag={drag}
    account={accounts.find(account => account.channelId === channelId && account.groupId === groupId)}
    member={profile.members.find(member => member.channelId === channelId && member.groupId === groupId)}
    onPosition={targetIndex => positionGroup(groupId, targetIndex)}
    onChange={patch => onChange(updateProfileMembers(profile, channelId, [groupId], patch))}
  />)}</div>
  </div>;
}

export default function ProfileMembersEditor({ profile, channels, accounts, busy, onChange }) {
  const ids = profileChannelIds(profile);
  const drag = useDragOrder(ids, (from, to) => onChange(positionProfileChannel(profile, from, ids.indexOf(to))), busy);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [collapsedChannels, setCollapsedChannels] = useState({});
  const headingId = useId();
  const addButton = useRef(null);
  const enabledCount = profile.members.filter((member) => member.enabled).length;
  const totalGroupCount = ids.reduce((count, channelId) => count + profileGroupIds(profile, channelId, accounts).length, 0);
  const weighted = profile.strategy === 'weighted';
  const updateChannelTransport = (channelId, groupIds, value) => onChange(updateProfileMembers(profile, channelId, groupIds, { chatCompletionsNonStream: value === 'chat_non_stream' }));
  const confirmChannels = (selectedIds) => {
    onChange(selectProfileChannels(profile, selectedIds, accounts));
    setPickerOpen(false);
  };
  const removeChannel = (channelId) => {
    onChange(selectProfileChannels(profile, ids.filter((id) => id !== channelId), accounts));
    addButton.current?.focus();
  };

  return <section className="profile-members" aria-labelledby={headingId}>
    <div className="profile-members-heading">
      <div className="profile-members-heading-copy"><h3 id={headingId}><Layers size={15} />渠道与凭证编排</h3><span className="profile-members-total">{ids.length} 个渠道 · {enabledCount} / {totalGroupCount} 个凭证参与</span></div>
      <Tooltip asChild content="添加渠道"><button ref={addButton} type="button" className="profile-add-channel" aria-label="添加渠道" aria-haspopup="dialog" disabled={busy} onClick={() => setPickerOpen(true)}><Plus size={15} /></button></Tooltip>
    </div>
    {pickerOpen && <ChannelPickerDialog channels={channels} accounts={accounts} selectedIds={ids} busy={busy} onConfirm={confirmChannels} onClose={() => setPickerOpen(false)} returnFocusRef={addButton} />}
    <div className="profile-members-body">
      <p className="profile-members-hint">勾选凭证分组决定是否参与调度，拖动把手或输入序号调整优先级。{weighted && ' 权重越高，获得的调度份额越多。'}</p>
      {!ids.length && <div className="profile-members-empty"><Layers size={22} /><span>选择渠道，开始编排</span><small>添加后可在渠道下选择凭证分组，并调整每个分组的优先级。</small><Button type="button" size="sm" variant="secondary" icon={Plus} disabled={busy} onClick={() => setPickerOpen(true)}>选择渠道</Button></div>}
      <div className="profile-selected-channels">{ids.map((channelId, index) => {
        const channel = channels.find((item) => item.id === channelId);
        const name = channel?.name || `渠道 ${channelId}（资源不存在）`;
        const members = profile.members.filter((item) => item.channelId === channelId);
        const groupIds = profileGroupIds(profile, channelId, accounts);
        const participating = members.filter((member) => member.enabled).length;
        const usesChatCompletions = members.some((member) => member.chatCompletionsNonStream);
        const allSelected = groupIds.length > 0 && groupIds.every((groupId) => members.some((member) => member.groupId === groupId && member.enabled));
        const groupsCollapsed = Boolean(collapsedChannels[channelId]);
        return <section key={channelId} {...drag.rowProps(channelId)} className="profile-channel-block" aria-label={`编排渠道 ${name}`}>
          <div className="profile-channel-header">
            <div className="profile-channel-header-main">
              <div className="profile-channel-leading"><DragHandle label={`拖动渠道 ${name}`} {...drag.handleProps(channelId)} /><OrderInput label={`${name} 渠道顺序`} value={index + 1} min={1} max={ids.length} disabled={busy} onCommit={position => onChange(positionProfileChannel(profile, channelId, position - 1))} /></div>
              <div className="profile-channel-heading"><span className="profile-channel-kicker">渠道 {String(index + 1).padStart(2, '0')}</span><h4>{name}</h4><span className="profile-channel-count">凭证分组 <strong>{participating}</strong> / {groupIds.length} 个参与</span></div>
              <div className="profile-channel-transport"><span>上游请求方式</span><CustomSelect size="xs" fullWidth className="w-52 max-w-full" ariaLabel={`${name} 上游请求方式`} value={usesChatCompletions ? 'chat_non_stream' : 'native'} options={upstreamModes} onChange={(value) => updateChannelTransport(channelId, groupIds, value)} disabled={busy} /></div>
              <div className="profile-channel-tools"><Tooltip asChild content={allSelected ? '清空凭证选择' : '全选凭证'}><button type="button" className="profile-channel-select-all" disabled={busy || !groupIds.length} aria-label={`${name} 全选凭证`} aria-pressed={allSelected} onClick={() => onChange(updateProfileMembers(profile, channelId, groupIds, { enabled: !allSelected }))}>{allSelected ? <X size={14} /> : <Check size={14} />}</button></Tooltip><Tooltip asChild content={groupsCollapsed ? '展开凭证分组' : '收起凭证分组'}><button type="button" className="profile-channel-groups-toggle" aria-label={`${groupsCollapsed ? '展开' : '收起'} ${name} 凭证分组`} aria-expanded={!groupsCollapsed} onClick={() => setCollapsedChannels(current => ({ ...current, [channelId]: !groupsCollapsed }))}><ChevronDown size={14} /></button></Tooltip></div>
              <div className="profile-channel-actions"><Tooltip asChild content="上移渠道"><button type="button" className={iconButton} aria-label={`上移渠道 ${name}`} disabled={busy || index === 0} onClick={() => onChange(moveProfileChannel(profile, channelId, -1))}><ArrowUp size={13} /></button></Tooltip><Tooltip asChild content="下移渠道"><button type="button" className={iconButton} aria-label={`下移渠道 ${name}`} disabled={busy || index === ids.length - 1} onClick={() => onChange(moveProfileChannel(profile, channelId, 1))}><ArrowDown size={13} /></button></Tooltip><Tooltip asChild content="从方案移除渠道"><button type="button" className={`${iconButton} hover:!bg-rose-50 hover:!text-rose-600`} aria-label={`移除渠道 ${name}`} disabled={busy} onClick={() => removeChannel(channelId)}><Trash2 size={13} /></button></Tooltip></div>
            </div>
          </div>
          {!groupsCollapsed && <div className="profile-channel-members"><ChannelGroups profile={profile} channelId={channelId} channelName={name} accounts={accounts} busy={busy} onChange={onChange} /></div>}
        </section>;
      })}</div>
    </div>
  </section>;
}
