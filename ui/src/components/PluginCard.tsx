import { useState } from 'react';
import { pluginBadge, versionText, type PluginInfo } from './systemModel';

const button = 'px-3 py-1 rounded text-xs font-medium transition-colors border disabled:opacity-50';
const plain = `${button} bg-white/5 hover:bg-white/10 text-gray-300 border-white/10`;
const primary = `${button} bg-blue-600/20 hover:bg-blue-600/40 text-blue-300 border-blue-500/30`;

// One plugin of the System page: what it is, whether it runs, and what can be
// done with it. Installing and updating run as background tasks on the server.
export function PluginCard({ plugin: p, onInstall, onConfigure, onUninstall, onTask }: {
  plugin: PluginInfo;
  onInstall: () => void;
  onConfigure: () => void;
  onUninstall: () => void;
  onTask: () => void; // a background task was started
}) {
  const [checking, setChecking] = useState(false);
  const [update, setUpdate] = useState<{ latest: string; newer: boolean } | null>(null);
  const [note, setNote] = useState<{ text: string; bad?: boolean } | null>(null);
  const installed = p.status === 'installed';
  const badge = pluginBadge(p);
  const url = `/api/plugins/${encodeURIComponent(p.name)}/update`;

  const request = async (method: 'GET' | 'POST') => {
    setChecking(true);
    setNote(null);
    try {
      const res = await fetch(url, { method });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(body.error || `HTTP ${res.status}`);
      if (method === 'GET') {
        setUpdate(body);
        if (!body.newer) setNote({ text: `Up to date (latest release ${body.latest})` });
      } else {
        setUpdate(null);
        setNote({ text: 'Updating: see Background Tasks.' });
        onTask();
      }
    } catch (e: any) {
      setNote({ text: String(e.message || e), bad: true });
    } finally {
      setChecking(false);
    }
  };

  return (
    <div data-plugin={p.name} className="bg-black/30 border border-white/5 rounded-xl p-4 flex flex-col hover:border-white/10 transition-colors">
      <div className="flex justify-between items-start gap-2 mb-2">
        <div className="flex items-center gap-3 min-w-0">
          <span className="text-2xl keep-colors">{p.icon || '🧩'}</span>
          <div className="min-w-0">
            <h3 className="text-sm font-bold text-gray-200 break-words">{p.name}</h3>
            <div className="text-[10px] text-gray-500 font-mono mt-0.5 break-all">{[versionText(p.installed_version), p.language].filter(Boolean).join(' • ')}</div>
          </div>
        </div>
        <span title={badge === 'Installed' ? 'Not running; gleann starts it when it needs it' : undefined}
          className={`shrink-0 text-[10px] uppercase font-bold px-2 py-1 rounded-md border ${
            badge === 'Running' ? 'bg-green-500/10 text-green-400 border-green-500/20'
            : badge === 'Not ready' ? 'bg-amber-500/10 text-amber-300 border-amber-500/20'
            : badge === 'Installed' ? 'bg-blue-500/10 text-blue-300 border-blue-500/20'
            : 'bg-gray-500/10 text-gray-400 border-gray-500/20'}`}>
          {badge}
        </span>
      </div>
      <p className="text-xs text-gray-400 mb-3 leading-relaxed">{p.description}</p>
      {note && <p role="status" className={`text-[11px] mb-3 ${note.bad ? 'text-red-300' : 'text-emerald-300'}`}>{note.text}</p>}
      <div className="flex flex-wrap justify-between items-center gap-2 mt-auto border-t border-white/5 pt-3">
        {p.repo_url
          ? <a href={p.repo_url} target="_blank" rel="noreferrer" className="text-[10px] text-blue-400 hover:text-blue-300 hover:underline">View Repository</a>
          : <span />}
        {installed ? (
          <div className="flex flex-wrap gap-2">
            {p.has_settings && <button onClick={onConfigure} className={plain}>Configure</button>}
            {p.in_catalog && (update?.newer
              ? <button onClick={() => request('POST')} disabled={checking} className={primary}>Update to {update.latest}</button>
              : <button onClick={() => request('GET')} disabled={checking} className={plain}>{checking ? 'Checking…' : 'Check for update'}</button>)}
            <button onClick={onUninstall} className={`${button} bg-red-500/10 hover:bg-red-500/20 text-red-400 border-red-500/20`}>Uninstall</button>
          </div>
        ) : <button onClick={onInstall} className={primary}>Install</button>}
      </div>
    </div>
  );
}
