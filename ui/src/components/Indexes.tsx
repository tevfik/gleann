import { useState, useEffect, useRef } from 'react';
import { 
  Database, Trash2, AlertTriangle, Shield, ShieldOff, Tag, Edit3, 
  Plus, Check, X, FolderOpen 
} from 'lucide-react';
import type { IndexInfo } from '../types';
import { Modal } from './Modal';

// What the server accepts as the name of a new index (gleann.ValidateName).
const INDEX_NAME = '[A-Za-z0-9][A-Za-z0-9._\\-]*';
const INDEX_NAME_RULE = "Letters (a-z), digits, '.', '_' and '-', starting with a letter or digit";

export function Indexes() {
  const [indexes, setIndexes] = useState<IndexInfo[]>([]);
  const [currentModel, setCurrentModel] = useState<string>('');
  const [activeModels, setActiveModels] = useState<string[]>([]);
  const [tagFilter, setTagFilter] = useState<string>('all');
  // Vector storage per index (GET /api/indexes "storage"); switched with
  // POST /api/indexes/{name}/storage, like the TUI Index Manager's "s".
  const [storage, setStorage] = useState<Record<string, { mode: string; index_bytes: number; full_bytes: number; convertible: boolean; note?: string }>>({});
  const [switching, setSwitching] = useState<string | null>(null);

  // Form: Create New Index
  const [newIndexName, setNewIndexName] = useState('');
  const [newIndexDesc, setNewIndexDesc] = useState('');
  const [newIndexTags, setNewIndexTags] = useState('');
  const [newIndexMCP, setNewIndexMCP] = useState(true);

  // Form: Index a Directory
  const [targetIndex, setTargetIndex] = useState('');
  const [isCustomTarget, setIsCustomTarget] = useState(false);
  const [customIndexName, setCustomIndexName] = useState('');
  const [indexPath, setIndexPath] = useState('');
  const [dirTags, setDirTags] = useState('');
  const [dirDesc, setDirDesc] = useState('');
  const [autoWatch, setAutoWatch] = useState(false);
  const [dirCodeModel, setDirCodeModel] = useState('');
  const [dirDocModel, setDirDocModel] = useState('');
  const [localModels, setLocalModels] = useState<string[]>([]);

  // Inline Table Editors
  const [editingTagFor, setEditingTagFor] = useState<string | null>(null);
  const [inlineTagInput, setInlineTagInput] = useState('');
  const [editingDescFor, setEditingDescFor] = useState<string | null>(null);
  const [inlineDescInput, setInlineDescInput] = useState('');
  const [editingBulkTagsFor, setEditingBulkTagsFor] = useState<string | null>(null);
  const [bulkTagsInput, setBulkTagsInput] = useState('');

  const handleSaveBulkTags = async (indexName: string) => {
    const parsedTags = bulkTagsInput
      .split(',')
      .map(t => t.trim().replace(/^@/, ''))
      .filter(t => t.length > 0);

    // Optimistic update
    setIndexes(prev => prev.map(idx => idx.name === indexName ? { ...idx, tags: parsedTags } : idx));
    setEditingBulkTagsFor(null);
    setBulkTagsInput('');

    try {
      const res = await fetch(`/api/indexes/${encodeURIComponent(indexName)}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ tags: parsedTags })
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || `HTTP ${res.status}`);
      }
    } catch (err: any) {
      console.error(err);
      alert(`Could not update tags: ${err?.message || err}`);
      loadIndexes();
    }
  };

  // An index only needs a rebuild when none of the active models (general,
  // code, docs) match it. Paths are compared by file name, like the searcher.
  const baseName = (m: string) => m.split(/[\\/]/).pop() || m;
  const needsRebuild = (idxModel?: string) => {
    if (!idxModel || (!currentModel && activeModels.length === 0)) return false;
    const candidates = activeModels.length > 0 ? activeModels : [currentModel];
    return !candidates.some(m => baseName(m) === baseName(idxModel));
  };

  const loadIndexes = () => {
    fetch('/api/indexes')
      .then(res => res.json())
      .then(data => {
        const idxs: IndexInfo[] = data.indexes || [];
        setIndexes(idxs);
        setStorage(data.storage || {});
        setCurrentModel(data.current_embedding_model || '');
        setActiveModels(data.current_embedding_models || []);
        if (idxs.length > 0 && !targetIndex) {
          setTargetIndex(idxs[0].name);
        }
      })
      .catch(console.error);
  };

  useEffect(() => {
    loadIndexes();
    fetch('/api/models/local')
      .then(res => res.json())
      .then(data => setLocalModels(data.models || []))
      .catch(console.error);
  }, []);

  // Follows the running task of an index and shows the result in the table.
  const [building, setBuilding] = useState<Record<string, string>>({});
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);

  const followTask = async (name: string, known: Set<string>, first = 'Indexing…') => {
    const show = (text?: string) => setBuilding(prev => {
      const next = { ...prev };
      if (text) next[name] = text; else delete next[name];
      return next;
    });
    show(first);
    for (let waits = 0; alive.current && waits < 10;) {
      await new Promise(r => setTimeout(r, 1500));
      try {
        const res = await fetch('/api/tasks');
        if (!res.ok) break;
        const tasks: any[] = (await res.json()).tasks || [];
        const task = tasks.find(t => t.index === name && !known.has(t.id));
        if (!task || task.status === 'pending' || task.status === 'queued' || task.status === 'running') {
          if (!task) { waits++; continue; } // e.g. already queued
          show(task.message || first);
          continue;
        }
        loadIndexes();
        if (task.status !== 'completed') {
          show(`Failed: ${task.error || task.message || task.status}`);
          return;
        }
        break;
      } catch (err) {
        console.error(err);
        break;
      }
    }
    if (alive.current) show();
  };

  const taskIds = async () => {
    const res = await fetch('/api/tasks').catch(() => null);
    const data = res?.ok ? await res.json() : {};
    return new Set<string>((data.tasks || []).map((t: any) => t.id));
  };

  const handleToggleWatch = async (idxName: string, enable: boolean, dir?: string) => {
    try {
      const response = await fetch(`/api/indexes/${encodeURIComponent(idxName)}/watch`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enable, dir: dir || '' })
      });
      if (response.ok) {
        loadIndexes();
      } else {
        const body = await response.json().catch(() => ({}));
        alert(`Could not change auto-sync: ${body.error || `HTTP ${response.status}`}`);
      }
    } catch (err) {
      console.error(err);
      alert('Error toggling auto-sync.');
    }
  };

  const handleToggleMCP = async (name: string, currentExposed: boolean = true) => {
    const nextVal = !currentExposed;
    // Optimistic UI update
    setIndexes(prev => prev.map(idx => idx.name === name ? { ...idx, mcp_exposed: nextVal } : idx));
    try {
      const response = await fetch(`/api/indexes/${encodeURIComponent(name)}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mcp_exposed: nextVal })
      });
      if (!response.ok) {
        const body = await response.json().catch(() => ({}));
        loadIndexes();
        alert(`Could not change the MCP access: ${body.error || `HTTP ${response.status}`}`);
      }
    } catch (err) {
      console.error(err);
      loadIndexes();
    }
  };

  const handleAddTagInline = async (indexName: string) => {
    const cleaned = inlineTagInput.trim().replace(/^@/, '');
    if (!cleaned) {
      setEditingTagFor(null);
      return;
    }
    const target = indexes.find(i => i.name === indexName);
    const existing = target?.tags || [];
    if (existing.map(t => t.toLowerCase()).includes(cleaned.toLowerCase())) {
      setEditingTagFor(null);
      setInlineTagInput('');
      return;
    }
    const updatedTags = [...existing, cleaned];
    // Optimistic update
    setIndexes(prev => prev.map(idx => idx.name === indexName ? { ...idx, tags: updatedTags } : idx));
    setEditingTagFor(null);
    setInlineTagInput('');

    try {
      const res = await fetch(`/api/indexes/${encodeURIComponent(indexName)}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ tags: updatedTags })
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || `HTTP ${res.status}`);
      }
    } catch (err: any) {
      console.error(err);
      alert(`Could not update tags: ${err?.message || err}`);
      loadIndexes();
    }
  };

  const handleRemoveTag = async (indexName: string, tagToRemove: string) => {
    const target = indexes.find(i => i.name === indexName);
    const updatedTags = (target?.tags || []).filter(t => t.toLowerCase() !== tagToRemove.toLowerCase());
    // Optimistic update
    setIndexes(prev => prev.map(idx => idx.name === indexName ? { ...idx, tags: updatedTags } : idx));

    try {
      const res = await fetch(`/api/indexes/${encodeURIComponent(indexName)}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ tags: updatedTags })
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || `HTTP ${res.status}`);
      }
    } catch (err: any) {
      console.error(err);
      alert(`Could not remove tag: ${err?.message || err}`);
      loadIndexes();
    }
  };

  const handleSaveDescInline = async (indexName: string) => {
    const newDesc = inlineDescInput.trim();
    // Optimistic update
    setIndexes(prev => prev.map(idx => idx.name === indexName ? { ...idx, description: newDesc } : idx));
    setEditingDescFor(null);

    try {
      const res = await fetch(`/api/indexes/${encodeURIComponent(indexName)}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ description: newDesc })
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || `HTTP ${res.status}`);
      }
    } catch (err: any) {
      console.error(err);
      alert(`Could not update description: ${err?.message || err}`);
      loadIndexes();
    }
  };

  const handleSwitchStorage = async (name: string, target: string) => {
    const msg = target === 'store'
      ? `Store the vectors of "${name}"? Searches become fast (only the query is embedded); the index file grows.`
      : `Prune the vectors of "${name}"? The index file shrinks, but every search embeds passages again (up to seconds per query).`;
    if (!confirm(`${msg}\n\nThe index is rebuilt from its stored passages in the background; the old files are restored if it fails.`)) return;
    setSwitching(name);
    try {
      const known = await taskIds();
      const res = await fetch(`/api/indexes/${encodeURIComponent(name)}/storage`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mode: target }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(body.error || `HTTP ${res.status}`);
      if (!body.unchanged) await followTask(name, known, `Switching to ${target} storage…`);
    } catch (e: any) {
      alert(`Could not switch storage: ${e.message || e}`);
    } finally {
      setSwitching(null);
      loadIndexes();
    }
  };

  const handleDelete = async (name: string) => {
    if (!confirm(`Are you sure you want to delete index "${name}"?`)) return;
    try {
      const res = await fetch(`/api/indexes/${encodeURIComponent(name)}`, { method: 'DELETE' });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || `HTTP ${res.status}`);
      }
      loadIndexes();
    } catch (err: any) {
      console.error(err);
      alert(`Could not delete index "${name}": ${err?.message || err}`);
    }
  };

  const handleCreateIndex = async (e: React.FormEvent) => {
    e.preventDefault();
    const name = newIndexName.trim();
    if (!name) return;

    const parsedTags = newIndexTags
      .split(',')
      .map(t => t.trim().replace(/^@/, ''))
      .filter(t => t.length > 0);

    try {
      const response = await fetch(`/api/indexes/${encodeURIComponent(name)}/build`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ 
          texts: ["initialized"], 
          metadata: { source: "init" },
          tags: parsedTags,
          description: newIndexDesc.trim(),
          mcp_exposed: newIndexMCP
        })
      });
      if (response.ok) {
        setNewIndexName('');
        setNewIndexDesc('');
        setNewIndexTags('');
        setNewIndexMCP(true);
        loadIndexes();
      } else {
        const err = await response.json().catch(() => ({}));
        alert(`Failed to create index: ${err.error || 'Unknown error'}`);
      }
    } catch (err) {
      console.error(err);
      alert('Error creating index.');
    }
  };

  const handleIndexDir = async (e: React.FormEvent) => {
    e.preventDefault();
    const finalIndexName = isCustomTarget ? customIndexName.trim() : targetIndex;
    if (!finalIndexName || !indexPath.trim()) {
      alert('Please provide an index name and directory path.');
      return;
    }

    const parsedTags = dirTags
      .split(',')
      .map(t => t.trim().replace(/^@/, ''))
      .filter(t => t.length > 0);

    try {
      const known = await taskIds();
      const response = await fetch(`/api/indexes/${encodeURIComponent(finalIndexName)}/index-path`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ 
          path: indexPath.trim(),
          tags: parsedTags.length > 0 ? parsedTags : undefined,
          description: dirDesc.trim() || undefined,
          code_model: dirCodeModel.trim() || undefined,
          doc_model: dirDocModel.trim() || undefined,
          auto_watch: autoWatch || undefined
        })
      });
      if (response.ok) {
        void followTask(finalIndexName, known);
        setIndexPath('');
        setDirTags('');
        setDirDesc('');
        setDirCodeModel('');
        setDirDocModel('');
        loadIndexes();
      } else {
        const errData = await response.json().catch(() => ({}));
        alert(errData.error || 'Failed to start indexing.');
      }
    } catch (err) {
      console.error(err);
      alert('Error indexing directory.');
    }
  };

  // Collect unique tags for filter tabs
  const allTags = Array.from(
    new Set(indexes.flatMap(idx => idx.tags || []))
  ).sort();

  const filteredIndexes = indexes.filter(idx => {
    if (tagFilter === 'all') return true;
    if (tagFilter === '__mcp__') return idx.mcp_exposed !== false;
    if (tagFilter === '__private__') return idx.mcp_exposed === false;
    return (idx.tags || []).map(t => t.toLowerCase()).includes(tagFilter.toLowerCase());
  });

  return (
    <div className="flex-1 max-w-5xl mx-auto w-full px-4 pt-6 pb-24 z-10 relative">
      <div className="flex items-center justify-between mb-6">
        <div>
          <h1 className="text-2xl font-bold text-white flex items-center gap-2">
            <Database className="w-6 h-6 text-blue-400" /> Index Governance & Scoping
          </h1>
          <p className="text-xs text-gray-400 mt-1">
            Manage tags, descriptions, and MCP visibility for your AI assistants and coding agents.
          </p>
        </div>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-2 gap-6 mb-8">
        {/* Create New Index Card */}
        <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-5 shadow-lg flex flex-col justify-between">
          <div>
            <h2 className="text-base font-semibold text-gray-200 mb-3 flex items-center gap-2">
              <Plus className="w-4 h-4 text-blue-400" /> Create New Index
            </h2>
            <form onSubmit={handleCreateIndex} className="flex flex-col gap-3">
              <div>
                <label className="text-xs text-gray-400 block mb-1">Index Name *</label>
                <input 
                  type="text" 
                  value={newIndexName} 
                  onChange={e => setNewIndexName(e.target.value)}
                  placeholder="e.g. backend-api" 
                  pattern={INDEX_NAME} title={INDEX_NAME_RULE}
                  className="w-full px-3 py-2 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-blue-500 text-sm"
                  required
                />
              </div>

              <div>
                <label className="text-xs text-gray-400 block mb-1">Description</label>
                <input 
                  type="text" 
                  value={newIndexDesc} 
                  onChange={e => setNewIndexDesc(e.target.value)}
                  placeholder="e.g. Core microservice and auth backend" 
                  className="w-full px-3 py-2 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-blue-500 text-sm"
                />
              </div>

              <div>
                <label className="text-xs text-gray-400 block mb-1">Tags (comma-separated)</label>
                <input 
                  type="text" 
                  value={newIndexTags} 
                  onChange={e => setNewIndexTags(e.target.value)}
                  placeholder="e.g. work, backend, golang" 
                  className="w-full px-3 py-2 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-blue-500 text-sm"
                />
                {newIndexTags.trim() && (
                  <div className="flex flex-wrap gap-1 mt-1.5">
                    {newIndexTags.split(',').map(t => t.trim().replace(/^@/, '')).filter(Boolean).map(tag => (
                      <span key={tag} className="px-2 py-0.5 rounded text-[11px] font-medium bg-purple-500/20 text-purple-300 border border-purple-500/30">
                        @{tag}
                      </span>
                    ))}
                  </div>
                )}
              </div>

              <div className="flex items-center justify-between pt-1">
                <label className="flex items-center gap-2 cursor-pointer">
                  <input 
                    type="checkbox" 
                    checked={newIndexMCP} 
                    onChange={e => setNewIndexMCP(e.target.checked)} 
                    className="rounded bg-black/40 border-white/10 text-emerald-500 focus:ring-emerald-500/50" 
                  />
                  <span className="text-xs text-gray-300">Expose to MCP AI Agents</span>
                </label>
                <button 
                  type="submit" 
                  className="bg-blue-600 hover:bg-blue-500 text-white px-5 py-2 rounded-lg font-medium transition-colors text-sm"
                >
                  Create Index
                </button>
              </div>
            </form>
          </div>
        </div>

        {/* Index a Directory Card */}
        <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-5 shadow-lg flex flex-col justify-between">
          <div>
            <h2 className="text-base font-semibold text-gray-200 mb-3 flex items-center gap-2">
              <FolderOpen className="w-4 h-4 text-emerald-400" /> Index a Directory
            </h2>
            <form onSubmit={handleIndexDir} className="flex flex-col gap-3">
              <div>
                <div className="flex items-center justify-between mb-1">
                  <label className="text-xs text-gray-400">Target Index *</label>
                  <button 
                    type="button" 
                    onClick={() => setIsCustomTarget(!isCustomTarget)}
                    className="text-[11px] text-blue-400 hover:text-blue-300"
                  >
                    {isCustomTarget ? "← Choose existing" : "+ Create new target"}
                  </button>
                </div>
                {isCustomTarget ? (
                  <input 
                    type="text" 
                    value={customIndexName} 
                    onChange={e => setCustomIndexName(e.target.value)}
                    placeholder="New index name (e.g. project-docs)" 
                    pattern={INDEX_NAME} title={INDEX_NAME_RULE}
                    className="w-full px-3 py-2 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-blue-500 text-sm"
                    required
                  />
                ) : (
                  <select
                    value={targetIndex}
                    onChange={(e) => setTargetIndex(e.target.value)}
                    className="w-full px-3 py-2 bg-black/40 border border-white/10 rounded-lg text-white focus:outline-none focus:border-blue-500 text-sm"
                  >
                    <option value="" disabled>Select Target Index</option>
                    {indexes.map((idx) => {
                      const mismatched = needsRebuild(idx.embedding_model);
                      return (
                        <option key={idx.name} value={idx.name} disabled={!!mismatched}>
                          {idx.name} {mismatched ? `(Mismatch: ${idx.embedding_model})` : ''}
                        </option>
                      );
                    })}
                  </select>
                )}
              </div>

              <div>
                <label className="text-xs text-gray-400 block mb-1">Directory Path *</label>
                <input 
                  type="text" 
                  value={indexPath} 
                  onChange={e => setIndexPath(e.target.value)}
                  placeholder="Absolute path e.g. /home/user/workspace/src" 
                  className="w-full px-3 py-2 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-blue-500 text-sm font-mono"
                  required
                />
              </div>

              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="text-xs text-gray-400 block mb-1">Tags (optional)</label>
                  <input 
                    type="text" 
                    value={dirTags} 
                    onChange={e => setDirTags(e.target.value)}
                    placeholder="work, docs" 
                    className="w-full px-3 py-1.5 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-blue-500 text-xs"
                  />
                </div>
                <div>
                  <label className="text-xs text-gray-400 block mb-1">Description (optional)</label>
                  <input 
                    type="text" 
                    value={dirDesc} 
                    onChange={e => setDirDesc(e.target.value)}
                    placeholder="Brief summary" 
                    className="w-full px-3 py-1.5 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-blue-500 text-xs"
                  />
                </div>
              </div>

              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="text-xs text-blue-400 block mb-1"><span className="keep-colors">💻</span> Code Model (optional)</label>
                  <input 
                    type="text" 
                    list="index_local_models"
                    value={dirCodeModel} 
                    onChange={e => setDirCodeModel(e.target.value)}
                    placeholder="e.g. granite-30m or inherit default" 
                    className="w-full px-3 py-1.5 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-blue-500 text-xs font-mono"
                  />
                </div>
                <div>
                  <label className="text-xs text-emerald-400 block mb-1"><span className="keep-colors">📄</span> Docs Model (optional)</label>
                  <input 
                    type="text" 
                    list="index_local_models"
                    value={dirDocModel} 
                    onChange={e => setDirDocModel(e.target.value)}
                    placeholder="e.g. bge-small or inherit default" 
                    className="w-full px-3 py-1.5 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-emerald-500 text-xs font-mono"
                  />
                </div>
                {localModels.length > 0 && (
                  <datalist id="index_local_models">
                    {localModels.map(m => <option key={m} value={m} />)}
                  </datalist>
                )}
              </div>

              <div className="flex items-center justify-between pt-1">
                <label className="flex items-center gap-2 cursor-pointer">
                  <input 
                    type="checkbox" 
                    checked={autoWatch} 
                    onChange={e => setAutoWatch(e.target.checked)} 
                    className="rounded bg-black/40 border-white/10 text-blue-500 focus:ring-blue-500/50" 
                  />
                  <span className="text-xs text-gray-300">Auto-Sync on changes</span>
                </label>
                <button 
                  type="submit" 
                  className="bg-emerald-600 hover:bg-emerald-500 text-white px-5 py-2 rounded-lg font-medium transition-colors text-sm"
                >
                  Start Indexing
                </button>
              </div>
            </form>
          </div>
        </div>
      </div>

      {Object.entries(building).map(([name, text]) => (
        <div key={name} role="status" className={`flex items-center gap-2 mb-4 p-3 rounded-xl border text-sm ${text.startsWith('Failed') ? 'bg-red-500/10 border-red-500/20 text-red-300' : 'bg-blue-500/10 border-blue-500/20 text-blue-200'}`}>
          <strong>{name}</strong> <span className="break-all flex-1">{text}</span>
          {text.startsWith('Failed') && (
            <button aria-label="Dismiss" className="text-red-300 hover:text-white" onClick={() => setBuilding(prev => {
              const next = { ...prev };
              delete next[name];
              return next;
            })}><X className="w-4 h-4" /></button>
          )}
        </div>
      ))}

      {/* Filter Tabs */}
      <div className="flex flex-wrap items-center gap-2 mb-4">
        <span className="text-xs text-gray-400 font-medium mr-1">Filter:</span>
        <button
          onClick={() => setTagFilter('all')}
          className={`px-3 py-1 rounded-full text-xs font-medium transition-colors ${
            tagFilter === 'all'
              ? 'bg-blue-600 text-white'
              : 'bg-white/5 text-gray-400 hover:bg-white/10 hover:text-white'
          }`}
        >
          All ({indexes.length})
        </button>
        <button
          onClick={() => setTagFilter('__mcp__')}
          className={`px-3 py-1 rounded-full text-xs font-medium transition-colors ${
            tagFilter === '__mcp__'
              ? 'bg-emerald-600 text-white'
              : 'bg-white/5 text-gray-400 hover:bg-white/10 hover:text-white'
          }`}
        >
          <span className="keep-colors">🟢</span> MCP Active
        </button>
        <button
          onClick={() => setTagFilter('__private__')}
          className={`px-3 py-1 rounded-full text-xs font-medium transition-colors ${
            tagFilter === '__private__'
              ? 'bg-amber-600 text-white'
              : 'bg-white/5 text-gray-400 hover:bg-white/10 hover:text-white'
          }`}
        >
          <span className="keep-colors">🔒</span> Private
        </button>
        {allTags.map(tag => (
          <button
            key={tag}
            onClick={() => setTagFilter(tag)}
            className={`px-3 py-1 rounded-full text-xs font-medium transition-colors ${
              tagFilter === tag
                ? 'bg-purple-600 text-white'
                : 'bg-white/5 text-purple-300 hover:bg-white/10'
            }`}
          >
            @{tag}
          </button>
        ))}
      </div>

      {/* Main Table */}
      <div className="bg-[#1a1b23] border border-white/10 rounded-xl shadow-lg overflow-x-auto">
        <table className="w-full min-w-[900px] text-left text-sm text-gray-300">
          <thead className="bg-black/40 text-xs uppercase text-gray-500 border-b border-white/10">
            <tr>
              <th className="px-5 py-3">Index & Info</th>
              <th className="px-5 py-3">Tags & Scope</th>
              <th className="px-5 py-3">Access (Public / Private)</th>
              <th className="px-5 py-3">Passages</th>
              <th className="px-5 py-3">Auto-Sync</th>
              <th className="px-5 py-3 text-right">Actions</th>
            </tr>
          </thead>
          <tbody>
            {filteredIndexes.length === 0 ? (
              <tr>
                <td colSpan={6} className="px-6 py-8 text-center text-gray-500">
                  No indexes found matching current filter.
                </td>
              </tr>
            ) : (
              filteredIndexes.map((idx: IndexInfo) => {
                const mismatched = needsRebuild(idx.embedding_model);
                const isExposed = idx.mcp_exposed !== false;
                const isEditingTags = editingTagFor === idx.name;
                const isEditingDesc = editingDescFor === idx.name;

                return (
                <tr key={idx.name} className="border-b border-white/5 hover:bg-white/5 transition-colors">
                  {/* Name and Description */}
                  <td className="px-5 py-4 max-w-[240px]">
                    <div className="font-medium text-white flex items-center">
                      {idx.name}
                      {mismatched && (
                        <span className="ml-2 inline-flex items-center text-xs font-medium text-amber-500" title={`Mismatch: Index uses ${idx.embedding_model}, active is ${currentModel}`}>
                          <AlertTriangle className="w-3 h-3 mr-1" />
                          Mismatch
                        </span>
                      )}
                    </div>

                    {isEditingDesc ? (
                      <div className="flex items-center gap-1 mt-1.5">
                        <input
                          type="text"
                          autoFocus
                          value={inlineDescInput}
                          onChange={e => setInlineDescInput(e.target.value)}
                          onKeyDown={e => {
                            if (e.key === 'Enter') handleSaveDescInline(idx.name);
                            if (e.key === 'Escape') setEditingDescFor(null);
                          }}
                          placeholder="Index description..."
                          className="px-2 py-0.5 text-xs bg-black/60 border border-blue-500 rounded text-white focus:outline-none w-full"
                        />
                        <button 
                          onClick={() => handleSaveDescInline(idx.name)}
                          className="p-1 text-emerald-400 hover:text-emerald-300" 
                          title="Save"
                        >
                          <Check className="w-3.5 h-3.5" />
                        </button>
                        <button 
                          onClick={() => setEditingDescFor(null)}
                          className="p-1 text-gray-500 hover:text-gray-300" 
                          title="Cancel"
                        >
                          <X className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    ) : idx.description ? (
                      <p 
                        onClick={() => {
                          setEditingDescFor(idx.name);
                          setInlineDescInput(idx.description || '');
                        }}
                        className="text-xs text-gray-400 mt-1 flex items-center gap-1 group cursor-pointer hover:text-gray-200"
                        title="Click to edit description"
                      >
                        <span className="truncate">{idx.description}</span>
                        <Edit3 className="w-3 h-3 opacity-0 group-hover:opacity-100 text-gray-500 transition-opacity shrink-0" />
                      </p>
                    ) : (
                      <button 
                        onClick={() => {
                          setEditingDescFor(idx.name);
                          setInlineDescInput('');
                        }}
                        className="text-[11px] text-gray-500 hover:text-gray-300 mt-0.5 inline-flex items-center gap-1 transition-colors"
                      >
                        + Add description
                      </button>
                    )}

                    <span className="text-[11px] text-gray-500 font-mono block mt-0.5">
                      {idx.embedding_model || 'Unknown model'}
                    </span>
                  </td>

                  {/* Interactive Tags */}
                  <td className="px-5 py-4">
                    <div className="flex flex-wrap items-center gap-1.5 max-w-[240px]">
                      {(idx.tags || []).map(tag => (
                        <span 
                          key={tag} 
                          className="group inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium bg-purple-500/20 text-purple-300 border border-purple-500/30"
                        >
                          <span>@{tag}</span>
                          <button
                            onClick={() => handleRemoveTag(idx.name, tag)}
                            className="text-purple-400/60 hover:text-red-400 transition-colors p-0.5 -mr-1"
                            title={`Remove tag @${tag}`}
                          >
                            <X className="w-2.5 h-2.5" />
                          </button>
                        </span>
                      ))}

                      {isEditingTags ? (
                        <div className="inline-flex items-center gap-1 bg-black/60 border border-purple-500 rounded px-1.5 py-0.5">
                          <input
                            type="text"
                            autoFocus
                            value={inlineTagInput}
                            onChange={e => setInlineTagInput(e.target.value)}
                            onKeyDown={e => {
                              if (e.key === 'Enter') handleAddTagInline(idx.name);
                              if (e.key === 'Escape') setEditingTagFor(null);
                            }}
                            placeholder="tag..."
                            className="w-16 text-[11px] bg-transparent text-white focus:outline-none"
                          />
                          <button 
                            onClick={() => handleAddTagInline(idx.name)}
                            className="text-emerald-400 hover:text-emerald-300"
                            title="Add"
                          >
                            <Check className="w-3 h-3" />
                          </button>
                          <button 
                            onClick={() => setEditingTagFor(null)}
                            className="text-gray-500 hover:text-gray-300"
                            title="Cancel"
                          >
                            <X className="w-3 h-3" />
                          </button>
                        </div>
                      ) : (
                        <div className="inline-flex items-center gap-1">
                          <button
                            onClick={() => {
                              setEditingTagFor(idx.name);
                              setInlineTagInput('');
                            }}
                            className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] text-gray-400 hover:text-purple-300 hover:bg-white/5 border border-dashed border-white/10 transition-colors"
                            title="Add a tag"
                          >
                            <Tag className="w-2.5 h-2.5" />
                            <span>+tag</span>
                          </button>
                          <button
                            onClick={() => {
                              setEditingBulkTagsFor(idx.name);
                              setBulkTagsInput((idx.tags || []).join(', '));
                            }}
                            className="p-1 rounded text-gray-500 hover:text-purple-300 hover:bg-white/5 transition-colors"
                            title="Edit all tags"
                          >
                            <Edit3 className="w-3 h-3" />
                          </button>
                        </div>
                      )}
                    </div>
                  </td>

                  {/* Slide Switch for Public (MCP) vs Private */}
                  <td className="px-5 py-4">
                    <div className="flex items-center gap-2.5">
                      <button
                        type="button"
                        role="switch"
                        aria-checked={isExposed}
                        onClick={() => handleToggleMCP(idx.name, isExposed)}
                        className={`relative inline-flex h-6 w-11 shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-none ${
                          isExposed ? 'bg-emerald-500' : 'bg-zinc-700'
                        }`}
                        title={isExposed ? "Public / MCP Enabled (Click to switch to Private)" : "Private / Hidden from MCP (Click to switch to Public)"}
                      >
                        <span
                          className={`pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-md ring-0 transition duration-200 ease-in-out ${
                            isExposed ? 'translate-x-5' : 'translate-x-0'
                          }`}
                        />
                      </button>
                      <span className={`text-xs font-medium select-none inline-flex items-center gap-1.5 ${
                        isExposed ? 'text-emerald-400' : 'text-zinc-400'
                      }`}>
                        {isExposed ? (
                          <>
                            <Shield className="w-3.5 h-3.5" />
                            <span>Public (MCP)</span>
                          </>
                        ) : (
                          <>
                            <ShieldOff className="w-3.5 h-3.5" />
                            <span>Private</span>
                          </>
                        )}
                      </span>
                    </div>
                  </td>

                  <td className="px-5 py-4 font-mono text-xs text-gray-400">
                    {idx.num_passages ?? idx.count ?? 0}
                    {storage[idx.name] && storage[idx.name].mode !== 'none' && (
                      <div className="mt-1.5 font-sans" title={storage[idx.name].note}>
                        <span className={`text-[10px] px-1.5 py-0.5 rounded border ${storage[idx.name].mode === 'recompute'
                          ? 'bg-amber-500/10 text-amber-300 border-amber-500/30' : 'bg-white/5 text-gray-400 border-white/10'}`}>
                          {storage[idx.name].mode}
                        </span>
                        {storage[idx.name].convertible && (storage[idx.name].mode === 'store' || storage[idx.name].mode === 'recompute') && (
                          <button
                            disabled={switching === idx.name}
                            onClick={() => handleSwitchStorage(idx.name, storage[idx.name].mode === 'store' ? 'recompute' : 'store')}
                            className="ml-1.5 text-[10px] text-blue-400 hover:text-blue-300 disabled:opacity-40"
                          >
                            {switching === idx.name ? '…' : storage[idx.name].mode === 'store' ? '→ recompute' : '→ store'}
                          </button>
                        )}
                      </div>
                    )}
                  </td>

                  <td className="px-5 py-4">
                    <label className={`relative inline-flex items-center ${!idx.auto_watch && !idx.source_dir ? 'opacity-40 cursor-not-allowed' : 'cursor-pointer'}`}
                      title={!idx.auto_watch && !idx.source_dir ? 'This index has no directory yet: index one above' : undefined}>
                      <input 
                        type="checkbox" 
                        aria-label={`Auto-sync ${idx.name}`}
                        disabled={!idx.auto_watch && !idx.source_dir}
                        className="sr-only peer" 
                        checked={Boolean(idx.auto_watch)}
                        onChange={(e) => handleToggleWatch(idx.name, e.target.checked, idx.source_dir)}
                      />
                      <div className="w-9 h-5 bg-black/50 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-gray-300 after:border-gray-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-blue-600"></div>
                    </label>
                    {idx.source_dir && (
                      <span className="text-[11px] text-gray-500 truncate block max-w-[120px]" title={idx.source_dir}>
                        {idx.source_dir}
                      </span>
                    )}
                  </td>

                  <td className="px-5 py-4 text-right">
                    <button 
                      onClick={() => handleDelete(idx.name)} 
                      className="text-red-400 hover:text-red-300 p-1.5 rounded hover:bg-red-500/10 transition-colors"
                      title="Delete index"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </td>
                </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>

      {/* Edit All Tags Modal */}
      {editingBulkTagsFor && (
        <Modal label="Edit tags" onClose={() => setEditingBulkTagsFor(null)}>
          <div className="bg-[#1a1b23] border border-white/10 rounded-xl p-6 max-w-md w-full shadow-2xl">
            <h3 className="text-lg font-semibold text-white mb-2 flex items-center gap-2">
              <Tag className="w-5 h-5 text-purple-400" />
              Edit Tags for <span className="text-blue-400 font-mono">{editingBulkTagsFor}</span>
            </h3>
            <p className="text-xs text-gray-400 mb-4">
              Enter comma-separated tags to categorize and scope this index for AI agents (e.g. <code className="text-purple-300">work, backend, docs</code>).
            </p>
            <input
              type="text"
              autoFocus
              value={bulkTagsInput}
              onChange={e => setBulkTagsInput(e.target.value)}
              onKeyDown={e => {
                if (e.key === 'Enter') handleSaveBulkTags(editingBulkTagsFor);
                if (e.key === 'Escape') setEditingBulkTagsFor(null);
              }}
              placeholder="e.g. work, backend, docs"
              className="w-full px-3 py-2 bg-black/40 border border-white/10 rounded-lg text-white placeholder-gray-500 focus:outline-none focus:border-purple-500 text-sm mb-4"
            />
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setEditingBulkTagsFor(null)}
                className="px-4 py-2 rounded-lg text-sm text-gray-400 hover:text-white hover:bg-white/5 transition-colors"
              >
                Cancel
              </button>
              <button
                type="button"
                onClick={() => handleSaveBulkTags(editingBulkTagsFor)}
                className="px-4 py-2 rounded-lg text-sm bg-purple-600 hover:bg-purple-500 text-white font-medium transition-colors"
              >
                Save Tags
              </button>
            </div>
          </div>
        </Modal>
      )}
    </div>
  );
}
