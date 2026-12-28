import { useState } from 'react';
import { createRoot } from 'react-dom/client';
import CodexChannelSetupWizard from '@/features/providers/codex/components/ChannelSetupWizard.jsx';
import ClaudeChannelSetupWizard from '@/features/providers/claude/components/ChannelSetupWizard.jsx';
import CredentialGroupStrip from '@/features/providers/shared/credentials/CredentialGroupStrip.jsx';
import { buildCredentialGroupStats } from '@/features/providers/shared/credentials/credentialGroupStats.js';
import '@/app/index.css';

// Only the persistence boundary is replaced. Forms, validation, navigation,
// shared controls, portals and CSS come from the production components.
export default function BrowserFixture() {
  const query = new URLSearchParams(window.location.search);
  const provider = query.get('provider') === 'claude' ? 'claude' : 'codex';
  const Wizard = provider === 'claude' ? ClaudeChannelSetupWizard : CodexChannelSetupWizard;
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [attempts, setAttempts] = useState(0);
  const [saved, setSaved] = useState(null);
  const [selected, setSelected] = useState(1);
  const [opened, setOpened] = useState([]);
  const [actions, setActions] = useState([]);
  const groups = [
    { id: 1, name: '默认分组', isDefault: true, apiKeyMasked: 'sk-****' },
    { id: 2, name: '第二分组-完整长名称-不能被裁掉', apiKeyMasked: 'sk-****' },
    { id: 3, name: '备用分组', apiKeyMasked: 'sk-****' },
  ];
  const recordAction = (action) => setActions(current => [...current, action]);
  const save = async (payload) => {
    const attempt = attempts + 1;
    setAttempts(attempt);
    setLoading(true);
    try {
      await new Promise(resolve => setTimeout(resolve, 100));
      if (query.get('save') === 'retry' && attempt === 1) throw new Error('回归用例模拟保存失败，请重试');
      setSaved(payload);
      setOpen(false);
    } finally {
      setLoading(false);
    }
  };

  return <main className="min-h-screen bg-slate-50 p-6 text-slate-800">
    <h1 className="mb-4 text-lg font-semibold">Vane 组件交互回归</h1>
    {query.get('case') === 'strip' ? <section aria-label="凭证分组组件" className="max-w-full rounded-xl border border-slate-200 bg-white p-3" style={{ width: Number(query.get('width') || 520) }}>
      <CredentialGroupStrip
        groups={groups}
        stats={buildCredentialGroupStats(groups, [{ id: 11, credentialGroupId: 1, enabled: true }, { id: 12, credentialGroupId: 2, enabled: true }])}
        selectedId={selected}
        onSelect={setSelected}
        onOpen={group => setOpened(current => [...current, group.id])}
        onAdd={() => recordAction('add')}
        onEdit={() => recordAction('edit')}
        onDelete={() => recordAction('delete')}
        onSetDefault={() => recordAction('default')}
      />
      <output hidden aria-label="分组交互结果">{JSON.stringify({ selected, opened, actions })}</output>
    </section> : <>
      <button type="button" onClick={() => setOpen(true)} className="rounded-lg border border-slate-300 bg-white px-3 py-2">打开{provider}渠道向导</button>
      <output hidden aria-label="保存结果">{JSON.stringify({ attempts, saved })}</output>
      {open && <Wizard channels={[]} loading={loading} onCancel={() => setOpen(false)} onSave={save} />}
    </>}
  </main>;
}

createRoot(document.getElementById('root')).render(<BrowserFixture />);
