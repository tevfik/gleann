import { useState, useEffect, useCallback } from 'react';
import { Settings, Terminal, Activity, Sparkles, Database, AlertCircle } from 'lucide-react';
import { PluginSettings } from './PluginSettings';
import { PluginCard } from './PluginCard';
import { sendAll, taskProgress, type PluginInfo } from './systemModel';
import { SettingsForm } from './SettingsForm';

const whenVisible = (f: () => void) => () => { if (document.visibilityState === 'visible') f(); };

export function System() {
  const [tasks, setTasks] = useState<any[]>([]);
  const [stats, setStats] = useState<any>(null);
  const [logs, setLogs] = useState<string[]>([]);
  const [plugins, setPlugins] = useState<PluginInfo[]>([]);
  const [configuring, setConfiguring] = useState<PluginInfo | null>(null);
  const [serverVersion, setServerVersion] = useState<string>('Unknown');
  const [online, setOnline] = useState<boolean | null>(null);
  const [customUrl, setCustomUrl] = useState('');

  const fetchPlugins = () => {
    fetch('/api/plugins')
      .then(res => res.json())
      .then(data => setPlugins(data.plugins || []))
      .catch(console.error);
  };

  const fetchTasks = useCallback(() => {
    fetch('/api/tasks')
      .then(res => res.json())
      .then(data => setTasks(data.tasks || []))
      .catch(console.error);
  }, []);

  const fetchSystemInfo = useCallback(() => {
    fetchTasks();

    fetch('/api/blocks/stats')
      .then(res => res.json())
      .then(data => setStats(data))
      .catch(console.error);

    fetch('/api/logs')
      .then(res => res.json())
      .then(data => setLogs(data.logs || []))
      .catch(console.error);

    fetchPlugins();

    fetch('/health')
      .then(res => res.json())
      .then(data => { setServerVersion(data.version || 'Unknown'); setOnline(true); })
      .catch(() => setOnline(false));
  }, [fetchTasks]);

  // While the page is visible: everything every 10 seconds, and the tasks every
  // 2 while one runs. When one ends, a plugin may have changed.
  const busy = tasks.some(t => t.status === 'running' || t.status === 'queued' || t.status === 'pending');
  useEffect(() => {
    const refresh = whenVisible(fetchSystemInfo);
    refresh();
    const interval = setInterval(refresh, 10000);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      clearInterval(interval);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [fetchSystemInfo, busy]);
  useEffect(() => {
    if (!busy) return;
    const interval = setInterval(whenVisible(fetchTasks), 2000);
    return () => clearInterval(interval);
  }, [fetchTasks, busy]);

  const handleInstallPlugin = async (name: string) => {
    try {
      const res = await fetch(`/api/plugins/${encodeURIComponent(name)}/install`, { method: 'POST' });
      if (!res.ok) {
        const errData = await res.json().catch(() => null);
        throw new Error(errData?.error || `HTTP ${res.status}`);
      }
      fetchTasks();
    } catch (err: any) {
      console.error(err);
      alert(`Failed to start installation: ${err?.message || err}`);
    }
  };

  const handleDownloadModel = async (url: string, filename: string) => {
    if (!confirm(`Are you sure you want to download ${filename} to the server? This may take a while depending on your network.`)) return;
    try {
      const res = await fetch('/api/models/download', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url, filename })
      });
      if (!res.ok) throw new Error(await res.text());
      alert(`Started downloading ${filename}: see Background Tasks.`);
    } catch (err) {
      alert(`Download failed to start: ${err}`);
    }
  };

  const handleUninstallPlugin = async (name: string) => {
    if (!confirm(`Are you sure you want to uninstall ${name}?`)) return;
    try {
      const res = await fetch(`/api/plugins/${encodeURIComponent(name)}`, { method: 'DELETE' });
      if (!res.ok) {
        const errData = await res.json().catch(() => null);
        throw new Error(errData?.error || `HTTP ${res.status}`);
      }
      alert('Plugin uninstalled successfully.');
      fetchPlugins();
    } catch (err: any) {
      console.error(err);
      alert(`Failed to uninstall plugin: ${err?.message || err}`);
    }
  };

  const handleDeleteAllData = async () => {
    const confirmation = prompt('⚠️ DANGER: This will delete ALL indexes, ALL conversations, and ALL memories. The settings, models and plugins stay. This action CANNOT be undone. Type "DELETE" to confirm:');
    if (confirmation !== 'DELETE') return;

    const failures: string[] = [];
    try {
      const res = await fetch('/api/indexes');
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      failures.push(...await sendAll((data.indexes || []).map((idx: any) => ({
        what: `index "${idx.name}"`, url: `/api/indexes/${encodeURIComponent(idx.name)}`,
      }))));
    } catch (err: any) {
      failures.push(`the list of indexes: ${err?.message || err}`);
    }
    failures.push(...await sendAll([
      { what: 'conversations', url: '/api/conversations' },
      { what: 'memories', url: '/api/blocks' },
    ]));
    if (failures.length > 0) alert(`Not everything was deleted:\n\n${failures.join('\n')}`);
    window.location.reload();
  };

  return (
    <div className="flex-1 max-w-6xl mx-auto w-full px-4 pt-6 pb-24 z-10 relative">
      {configuring && <PluginSettings plugin={configuring} onClose={() => setConfiguring(null)} />}
      <div className="flex items-center justify-between mb-6">
        <h1 className="text-2xl font-bold text-white flex items-center gap-2">
          <Settings className="w-6 h-6 text-gray-400" /> System Management
        </h1>
        <button 
          onClick={handleDeleteAllData}
          className="bg-red-600/20 hover:bg-red-600/40 text-red-400 border border-red-500/30 px-4 py-2 rounded-lg font-medium transition-colors text-sm flex items-center gap-2"
        >
          <AlertCircle className="w-4 h-4" />
          Delete All Data
        </button>
      </div>
      
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-6 mb-6">
        <div className="space-y-6">
          <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-5 shadow-lg">
            <h2 className="text-lg font-semibold text-white flex items-center gap-2 mb-4">
              <Activity className="w-5 h-5 text-green-400" /> Server Status
            </h2>
            <div className="space-y-3">
              <div className="flex justify-between items-center border-b border-white/5 pb-2">
                <span className="text-gray-400 text-sm">Server</span>
                <span className={`font-mono text-sm ${online === false ? 'text-red-400' : 'text-gray-200'}`}>
                  {online === null ? '…' : online ? 'Online' : 'No answer'} ({window.location.host})
                </span>
              </div>
              {stats && (
                <>
                  <div className="flex justify-between items-center border-b border-white/5 pb-2">
                    <span className="text-gray-400 text-sm">Total Memories</span>
                    <span className="text-gray-200 font-mono text-sm">{stats.total_count || 0}</span>
                  </div>
                  <div className="flex justify-between items-center border-b border-white/5 pb-2">
                    <span className="text-gray-400 text-sm">Memory Size</span>
                    <span className="text-gray-200 font-mono text-sm">{((stats.disk_size_bytes || 0) / 1024).toFixed(2)} KB</span>
                  </div>
                </>
              )}
            </div>
          </div>

          <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-5 shadow-lg">
            <h2 className="text-lg font-semibold text-white flex items-center gap-2 mb-4">
              <Sparkles className="w-5 h-5 text-blue-400" /> Background Tasks
            </h2>
            
            {tasks.length === 0 ? (
              <div className="text-center py-6 text-gray-500 text-sm">No background tasks since the server started.</div>
            ) : (
              <div className="space-y-3 max-h-[300px] overflow-y-auto pr-2" style={{ scrollbarWidth: 'thin' }}>
                {tasks.map(task => (
                  <div key={task.id} className="bg-black/30 border border-white/5 rounded-lg p-3 text-sm flex justify-between items-start">
                    <div className="min-w-0">
                      <div className="font-mono text-blue-300 font-semibold">{task.type}{task.index ? ` · ${task.index}` : ''} - {task.id}</div>
                      <div className="text-gray-300 text-xs mt-1 break-words">{taskProgress(task)}</div>
                      {task.error && !String(task.message || '').includes(task.error) && <div className="text-red-400 mt-2 text-xs">{task.error}</div>}
                    </div>
                    <div className={`px-2 py-1 rounded text-[10px] font-bold uppercase ${
                      task.status === 'running' ? 'bg-yellow-500/20 text-yellow-300' :
                      task.status === 'completed' ? 'bg-green-500/20 text-green-300' :
                      task.status === 'failed' ? 'bg-red-500/20 text-red-300' :
                      'bg-gray-500/20 text-gray-300'
                    }`}>
                      {task.status}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>

          <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-5 shadow-lg">
            <div className="flex justify-between items-center mb-4">
              <h2 className="text-lg font-semibold text-white flex items-center gap-2">
                <Sparkles className="w-5 h-5 text-cyan-400" /> Plugins
              </h2>
              <span className="text-xs bg-cyan-500/20 text-cyan-300 px-2 py-1 rounded-md font-medium">{plugins.filter(p => p.status === 'installed').length} of {plugins.length} installed</span>
            </div>
            
            <div className="grid gap-3">
              {plugins.length === 0 ? (
                <div className="text-center py-6 text-gray-500 text-sm italic">No plugins available in the catalog.</div>
              ) : (
                plugins.map(p => (
                  <PluginCard key={p.name} plugin={p}
                    onInstall={() => handleInstallPlugin(p.name)}
                    onConfigure={() => setConfiguring(p)}
                    onUninstall={() => handleUninstallPlugin(p.name)}
                    onTask={fetchTasks} />
                ))
              )}
            </div>
          </div>

          <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-5 shadow-lg flex-1">
            <h2 className="text-lg font-semibold text-white flex items-center gap-2 mb-4">
              <Terminal className="w-5 h-5 text-yellow-400" /> Runtime Logs
            </h2>
            <div className="bg-black/50 border border-white/5 rounded-lg p-3 font-mono text-[10px] text-gray-400 h-64 overflow-y-auto flex flex-col gap-1" style={{ scrollbarWidth: 'thin' }}>
              {logs.length === 0 ? (
                <div className="text-center py-4">No logs available.</div>
              ) : (
                logs.map((log, i) => (
                  <div key={i} className="whitespace-pre-wrap break-all">{log.trim()}</div>
                ))
              )}
            </div>
          </div>

          <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-5 shadow-lg text-sm">
            <h2 className="text-lg font-semibold text-white flex items-center gap-2 mb-4">
              <Activity className="w-5 h-5 text-gray-400" /> About
            </h2>
            <div className="text-gray-400 space-y-2">
              <p><strong>Gleann</strong> {serverVersion}</p>
              <p>Repository: <a href="https://github.com/tevfik/gleann" className="text-blue-400 hover:underline" target="_blank" rel="noreferrer">tevfik/gleann</a></p>
            </div>
          </div>
        </div>

        <div className="space-y-6">
          <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-5 shadow-lg">
            <h2 className="text-lg font-semibold text-white flex items-center gap-2 mb-1">
              <Database className="w-5 h-5 text-blue-400" /> Settings
            </h2>
            <p className="text-[11px] text-gray-500 mb-4">
              The same settings as the terminal (gleann setup → All Settings), saved to ~/.gleann/config.json.
            </p>
            <SettingsForm url="/api/settings" catalogUrl="/api/models/catalog" idPrefix="gleann" />
            <details className="mt-4 border-t border-white/5 pt-3">
              <summary className="text-xs text-gray-400 cursor-pointer">Download another GGUF from a URL</summary>
              <div className="flex gap-2 mt-2">
                <input value={customUrl} onChange={e => setCustomUrl(e.target.value)} placeholder="https://huggingface.co/…/resolve/main/model.gguf"
                  className="flex-1 bg-black/40 border border-white/10 rounded px-3 py-1.5 text-xs text-gray-200 focus:outline-none focus:border-blue-500/50" />
                <button disabled={!customUrl.trim()} onClick={() => handleDownloadModel(customUrl.trim(), customUrl.trim().split('/').pop()?.split('?')[0] || 'model.gguf')}
                  className="bg-white/5 hover:bg-white/10 disabled:opacity-40 text-gray-300 border border-white/10 px-3 py-1.5 rounded text-xs">Download</button>
              </div>
              <p className="text-[11px] text-gray-500 mt-1">Saved to ~/.gleann/models; it then appears in the model lists above.</p>
            </details>
          </div>
        </div>
      </div>
    </div>
  );
}


