import { useState } from 'react';
import { Pencil, Plus, XCircle } from 'lucide-react';
import { Button, Input, Tooltip } from '@/shared/ui/index.js';
import { renderModalPortal } from '@/shared/ui/modalPortal.js';
import { isWailsEnvironment } from '@/services/wails/index.js';
import { buildInitialChannelForm } from '../model.js';
import FieldErrorBubble from '@/features/providers/shared/FieldErrorBubble.jsx';

// ============================================================================
// 渠道编辑弹窗（凭证分组在渠道卡片中独立维护）
// ============================================================================
const ChannelFormModal = ({ mode, channel, channelFailoverEnabled, loading, serverError, onCancel, onSave, embedded = false, formId, existingChannels = [] }) => {
  const [formData, setFormData] = useState(() => buildInitialChannelForm(channel));
  const [nameError, setNameError] = useState('');
  const [errorAttempt, setErrorAttempt] = useState(0);
  const isWails = isWailsEnvironment();
  const isEdit = mode === 'edit';
  const modalTopPadding = isWails ? 48 : 16;
  const modalBottomPadding = 16;
  const modalMaxHeight = `calc(100vh - ${modalTopPadding + modalBottomPadding}px)`;

  const updateField = (key, value) => {
    setFormData((prev) => ({ ...prev, [key]: value }));
    if (key === 'name' && !embedded) setNameError('');
  };

  const handleSubmit = async (event) => {
    event.preventDefault();

    const name = formData.name.trim();
    if (!name) {
      setNameError('请填写渠道名');
      setErrorAttempt((attempt) => attempt + 1);
      return;
    }
    if (!isEdit && existingChannels.some((item) => item.name === name)) {
      setNameError('渠道名称已存在');
      setErrorAttempt((attempt) => attempt + 1);
      return;
    }
    setNameError('');

    const payload = {
      name,
      apiKey: '',
      website: formData.website.trim(),
      model: formData.model.trim(),
      // Saving basic channel fields must preserve stored model mappings.
      modelMapping: isEdit ? { ...(channel?.modelMapping || {}) } : {},
      // Keep legacy resource order out of the channel form.
      priority: isEdit ? (channel?.priority ?? 0) : -1,
      failoverEnabled: formData.failoverEnabled,
    };

    await onSave?.(payload);
  };

  return (embedded ? content => content : renderModalPortal)(
    <div
      className={embedded ? 'contents' : 'fixed inset-0 z-[100] flex items-center justify-center overflow-hidden bg-slate-900/30 p-4 backdrop-blur-sm animate-fade-in'}
    >
      <div
        className={embedded ? 'channel-setup-embedded' : 'flex max-h-[calc(100vh-2rem)] w-full max-w-2xl flex-col overflow-hidden rounded-2xl bg-white shadow-xl'}
        style={embedded ? undefined : { maxHeight: modalMaxHeight }}
      >
        {!embedded && <div className="flex items-start justify-between gap-4 border-b border-slate-100 px-6 py-4">
          <div className="flex items-start gap-3">
            <div className="rounded-xl bg-slate-900 p-2 text-white shadow-sm">
              {isEdit ? <Pencil size={18} /> : <Plus size={18} />}
            </div>
            <div>
              <h2 className="text-lg font-semibold text-slate-900">{isEdit ? '编辑渠道' : '添加渠道 · 1/3'}</h2>
              <p className="mt-0.5 text-xs text-slate-500">{isEdit ? '渠道保存基础信息；凭证在分组中维护，调度方式在方案中设置' : '填写渠道信息，完成凭证和端点配置后统一创建；中途退出不保存'}</p>
            </div>
          </div>
          <Tooltip content="关闭">
            <button
              type="button"
              onClick={onCancel}
              className="rounded-lg p-2 text-slate-400 transition-colors hover:bg-slate-100 hover:text-slate-700"
              disabled={loading}
              aria-label="关闭"
            >
              <XCircle size={18} />
            </button>
          </Tooltip>
        </div>}

        <form id={formId} className="flex min-h-0 flex-1 flex-col overflow-hidden" onSubmit={handleSubmit} autoComplete="off">
          <div className={`space-y-3.5 overflow-y-auto px-6 py-5 ${embedded ? 'channel-setup-fields' : ''}`}>
            {((!embedded && nameError) || serverError) && (
              <div role="alert" className="rounded-lg border border-rose-200 bg-rose-50 px-4 py-3 text-sm text-rose-700">
                {serverError || nameError}
              </div>
            )}

            <div className="grid grid-cols-2 gap-4">
              <div>
                <FieldErrorBubble error={embedded ? nameError : undefined} attempt={errorAttempt}>
                  <Input
                    label="渠道名"
                    aria-label="渠道名"
                    value={formData.name}
                    onChange={(event) => updateField('name', event.target.value)}
                    placeholder="例如：主渠道"
                    autoFocus
                    aria-invalid={nameError ? 'true' : undefined}
                    className={nameError ? 'border-rose-300 focus:border-rose-500 focus:ring-rose-500/20' : ''}
                  />
                </FieldErrorBubble>
                {!embedded && nameError && <p role="alert" className="mt-1 text-xs text-rose-500">{nameError}</p>}
              </div>
              <Input
                label="官网地址（可选）"
                aria-label="官网地址"
                value={formData.website}
                onChange={(event) => updateField('website', event.target.value)}
                placeholder="https://platform.openai.com"
              />
            </div>

            {channelFailoverEnabled && isEdit && (
              <div className="block">
                <span className="mb-1.5 block text-sm font-medium text-slate-700">参与渠道间故障转移</span>
                <div className="flex h-[42px] min-w-0 items-center justify-between gap-4 rounded-lg border border-slate-200 px-3">
                  <span className="truncate text-xs text-slate-400">
                    {channel?.isActive ? '活跃渠道请在卡片中暂停' : '关闭后自动转移会跳过此渠道'}
                  </span>
                  <button
                    type="button"
                    role="switch"
                    aria-checked={formData.failoverEnabled}
                    onClick={() => updateField('failoverEnabled', !formData.failoverEnabled)}
                    disabled={Boolean(channel?.isActive)}
                    className={`relative inline-flex h-6 w-11 flex-shrink-0 rounded-full transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${formData.failoverEnabled ? 'bg-indigo-600' : 'bg-slate-200'}`}
                  >
                    <span className={`absolute left-0.5 top-0.5 h-5 w-5 rounded-full bg-white shadow-sm transition-transform ${formData.failoverEnabled ? 'translate-x-5' : 'translate-x-0'}`} />
                  </button>
                </div>
              </div>
            )}

            <div>
              <label className="mb-1.5 block text-sm font-medium text-slate-700">模型（可选）</label>
              <input
                type="text"
                value={formData.model}
                onChange={(event) => updateField('model', event.target.value)}
                placeholder="留空 = 使用 Codex 全局配置中的默认模型"
                className="w-full rounded-lg border border-slate-200 px-3 py-2 text-sm focus:border-indigo-500 focus:outline-none focus:ring-2 focus:ring-indigo-500"
              />
              <p className="mt-1 text-xs text-slate-400">
                填入后该渠道将覆盖全局 model；不同渠道支持的模型可能不同
              </p>
            </div>

          </div>

          {!embedded && <div className="flex flex-shrink-0 items-center justify-end gap-2 border-t border-slate-100 bg-slate-50/40 px-6 py-3">
            <Button variant="secondary" onClick={onCancel} disabled={loading}>
              取消
            </Button>
            <Button variant="primary" icon={isEdit ? Pencil : undefined} loading={loading} type="submit">
              {isEdit ? '保存修改' : '下一步'}
            </Button>
          </div>}
        </form>
      </div>
    </div>
  );
};

export { ChannelFormModal };
