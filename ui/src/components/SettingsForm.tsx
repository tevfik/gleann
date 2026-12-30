import { useEffect, useState, type ReactNode } from 'react';
import { AlertCircle, CheckCircle2, RotateCw } from 'lucide-react';

// Renders any settings form of the github.com/tevfik/gleann/modules/settings
// contract (GET/PUT {url}): gleann's own settings (/api/settings, the same
// fields the TUI settings screen edits) and every plugin's
// (/api/plugins/{name}/settings). The server describes the fields, so this
// component knows nothing about what it configures.
import { ModelCatalog } from './ModelCatalog';
import { changedValues, currentValue, isVisible, notSaved, type Edits, type SettingField, type SettingsForm as Form } from './pluginSettingsModel';

const CUSTOM = '__custom__'; // the select value of the "Custom…" entry
const PROTECTED_KEYS = new Set(['auth', 'allowed_roots', 'cors_origins', 'index_dir']);
const inputCls = 'w-full bg-black/40 border border-white/10 rounded px-3 py-2 text-sm text-gray-200 focus:outline-none focus:border-blue-500/50 disabled:opacity-50 disabled:cursor-not-allowed';

export function SettingsForm({ url, catalogUrl, idPrefix, notFound, footer, bodyClass }: {
  url: string;
  catalogUrl?: string;      // the model catalog to offer under "Models" (when the form names one)
  idPrefix: string;         // makes input ids unique on the page
  notFound?: string;        // message for a 501 (no settings form)
  footer?: (save: ReactNode) => ReactNode; // where the Save button and notice go (modal footer)
  bodyClass?: string;       // e.g. a scroll container in a modal
}) {
  const [form, setForm] = useState<Form | null>(null);
  const [edits, setEdits] = useState<Edits>({});
  const [loadError, setLoadError] = useState<string | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [conflict, setConflict] = useState<string | null>(null);
  const [reloads, setReloads] = useState(0);
  // Selects with allow_custom whose "Custom…" entry is chosen.
  const [custom, setCustom] = useState<Record<string, boolean>>({});

  useEffect(() => {
    let alive = true;
    fetch(url)
      .then(async res => {
        const body = await res.json().catch(() => ({}));
        if (!res.ok) throw new Error(res.status === 501 && notFound ? notFound : body.error || `HTTP ${res.status}`);
        return body as Form;
      })
      .then(f => {
        if (!alive) return;
        setForm(f);
        setEdits({});
        setConflict(null);
        setLoadError(null);
        setSaveError(null);
      })
      .catch(e => alive && setLoadError(String(e.message || e)));
    return () => { alive = false; };
  }, [url, notFound, reloads]);

  // Fields hidden by visible_if follow the edits, so they are grouped on every render.
  const groups: Record<string, SettingField[]> = {};
  for (const f of form?.fields ?? []) {
    if (isVisible(f, form!.fields, edits)) (groups[f.group || 'General'] ||= []).push(f);
  }

  const valueOf = (f: SettingField) => currentValue(f, edits);

  // After a download the server lists the new model among a field's options:
  // re-read the form but keep what the user is editing.
  const refreshForm = async () => {
    const res = await fetch(url);
    if (res.ok) setForm(await res.json());
  };
  const pending = form ? changedValues(form.fields, edits) : {};
  const dirty = Object.keys(pending).length > 0;

  const save = async () => {
    setSaving(true);
    setFieldErrors({});
    setNotice(null);
    setSaveError(null);
    try {
      const res = await fetch(url, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ values: pending, revision: form?.revision }),
      });
      const body = await res.json().catch(() => ({}));
      if (res.status === 422 && body.errors) {
        setFieldErrors(body.errors);
        setSaveError(notSaved(form!.fields, body.errors));
        return;
      }
      if (res.status === 409) {
        setConflict(body.error || 'The settings were changed elsewhere. Reload to see them.');
        setSaveError('Not saved: the settings were changed elsewhere.');
        return;
      }
      if (!res.ok) throw new Error(body.error || `HTTP ${res.status}`);
      setEdits({});
      const saved = body.restart_required ? (form?.restart_note || 'Saved. Restart to apply.') : 'Saved.';
      // notices: things the save did that the request did not ask for (e.g. a dropped key).
      const extra = Array.isArray(body.notices) ? body.notices.map((n: { message?: string }) => n.message).filter(Boolean) : [];
      setNotice([saved, ...extra].join(' '));
      // Re-read: options and placeholders can depend on what was saved
      // (another provider lists other models).
      await refreshForm();
    } catch (e: any) {
      setSaveError(`Not saved: ${e.message || e}`);
    } finally {
      setSaving(false);
    }
  };

  const saveBar = (
    <div className="flex items-center justify-between gap-3">
      <p role="status" className={`text-[11px] flex items-center gap-1.5 min-h-4 ${saveError ? 'text-red-300' : 'text-emerald-300'}`}>
        {saveError
          ? <><AlertCircle className="w-3.5 h-3.5 shrink-0" /> {saveError}</>
          : notice && <><CheckCircle2 className="w-3.5 h-3.5 shrink-0" /> {notice}</>}
      </p>
      <div className="flex gap-2 shrink-0">
        {dirty && <button onClick={() => { setEdits({}); setFieldErrors({}); setSaveError(null); }} className="bg-white/5 hover:bg-white/10 text-gray-300 border border-white/10 px-3 py-1.5 rounded text-xs">Discard</button>}
        <button
          onClick={save}
          disabled={!dirty || saving || !form}
          className="bg-blue-600/30 hover:bg-blue-600/50 disabled:opacity-40 disabled:cursor-not-allowed text-blue-200 border border-blue-500/30 px-3 py-1.5 rounded text-xs font-medium"
        >
          {saving ? 'Saving…' : 'Save'}
        </button>
      </div>
    </div>
  );

  const body = (
    <div className={`space-y-5 ${bodyClass ?? ''}`}>
      {!form && !loadError && <p className="text-sm text-gray-400">Loading…</p>}
      {loadError && (
        <p className="flex gap-2 text-sm text-red-300 bg-red-500/10 border border-red-500/20 rounded p-3">
          <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" /> {loadError}
        </p>
      )}
      {conflict && (
        <p className="flex items-center gap-2 text-sm text-amber-300 bg-amber-500/10 border border-amber-500/20 rounded p-3">
          <AlertCircle className="w-4 h-4 shrink-0" /> <span className="flex-1">{conflict}</span>
          <button onClick={() => setReloads(n => n + 1)} className="flex items-center gap-1 text-xs bg-white/5 hover:bg-white/10 border border-white/10 rounded px-2 py-1">
            <RotateCw className="w-3 h-3" /> Reload
          </button>
        </p>
      )}
      
      {Object.entries(groups).map(([group, fields]) => (
        <fieldset key={group} className="space-y-3">
          <legend className="text-[11px] uppercase tracking-wider text-gray-500 mb-1">{group}</legend>
          {fields.map(f => {
            const id = `${idPrefix}-${f.key}`;
            const v = valueOf(f);
            const isProtected = url === '/api/settings' && PROTECTED_KEYS.has(f.key);
            const known = f.options?.some(o => o.value === String(v));
            const showCustom = f.type === 'select' && f.allow_custom && (custom[f.key] || (!known && v !== ''));
            return (
              <div key={f.key}>
                {f.type !== 'bool' && (
                  <label htmlFor={id} className="block text-xs text-gray-300 mb-1">
                    {f.label}
                    {isProtected && <span className="ml-2 text-[10px] text-gray-400">(edit via config.json or CLI)</span>}
                    {!isProtected && f.apply === 'restart' && <span className="ml-2 text-[10px] text-amber-400/70">restart to apply</span>}
                  </label>
                )}
                {f.type === 'bool' ? (
                  <label htmlFor={id} className={`flex items-center gap-2 text-xs text-gray-300 ${isProtected ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer'}`}>
                    <input id={id} type="checkbox" className="accent-blue-500" disabled={isProtected} checked={v === true || v === 'true'}
                      onChange={e => setEdits({ ...edits, [f.key]: e.target.checked })} />
                    {f.label}
                    {isProtected && <span className="ml-1 text-[10px] text-gray-400">(edit via config.json or CLI)</span>}
                  </label>
                ) : f.type === 'select' && !f.allow_custom ? (
                  <select id={id} className={inputCls} disabled={isProtected} value={String(v)} onChange={e => setEdits({ ...edits, [f.key]: e.target.value })}>
                    {!known && <option value={String(v)}>{String(v) || '(unset)'}</option>}
                    {f.options?.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
                  </select>
                ) : f.type === 'select' ? (
                  // allow_custom: the choices, then "Custom…" which opens a text field.
                  <>
                    <select id={id} className={inputCls} value={showCustom ? CUSTOM : String(v)}
                      onChange={e => {
                        const pick = e.target.value;
                        setCustom({ ...custom, [f.key]: pick === CUSTOM });
                        if (pick !== CUSTOM) setEdits({ ...edits, [f.key]: pick });
                      }}>
                      {v === '' && <option value="">{f.placeholder ? `auto: ${f.placeholder}` : '(not set)'}</option>}
                      {f.options?.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
                      <option value={CUSTOM}>Custom…</option>
                    </select>
                    {showCustom && (
                      <input id={`${id}-custom`} className={`${inputCls} mt-2`} value={String(v)} autoFocus={custom[f.key] /* just chosen; else the page would open scrolled to here */}
                        placeholder="type a value" onChange={e => setEdits({ ...edits, [f.key]: e.target.value })} />
                    )}
                  </>
                ) : (
                  <>
                    <input
                      id={id}
                      className={inputCls}
                      type={f.type === 'number' ? 'number' : f.type === 'secret' ? 'password' : 'text'}
                      step={f.type === 'number' ? (f.step ?? 'any') : undefined}
                      min={f.min}
                      max={f.max}
                      autoComplete={f.type === 'secret' ? 'new-password' : undefined}
                      list={f.options?.length ? `${id}-opts` : undefined}
                      value={String(v)}
                      disabled={isProtected}
                      placeholder={f.type === 'secret'
                        ? (f.is_set ? '•••••• (set — type to replace)' : '(not set)')
                        : f.placeholder ? `auto: ${f.placeholder}` : f.default !== undefined ? String(f.default) : undefined}
                      onChange={e => setEdits({ ...edits, [f.key]: e.target.value })}
                    />
                    {f.options?.length ? (
                      <datalist id={`${id}-opts`}>{f.options.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}</datalist>
                    ) : null}
                  </>
                )}
                {f.options_error && <p className="text-[11px] text-amber-400 mt-1">Could not list the choices ({f.options_error}); pick a suggestion or type a value.</p>}
                {f.help && <p className="text-[11px] text-gray-500 mt-1">{f.help}</p>}
                {fieldErrors[f.key] && <p className="text-[11px] text-red-400 mt-1">{fieldErrors[f.key]}</p>}
              </div>
            );
          })}
        </fieldset>
      ))}
      {form?.models && catalogUrl && (
        <fieldset className="space-y-2">
          <legend className="text-[11px] uppercase tracking-wider text-gray-500 mb-1">Models</legend>
          <p className="text-[11px] text-gray-500">Downloads run on the server and continue if you leave this page.</p>
          {/* keyed by revision: a saved setting (e.g. a license) can unlock a model */}
          <ModelCatalog key={form.revision} url={catalogUrl} onInstalled={refreshForm} />
        </fieldset>
      )}
    </div>
  );

  // Without a footer of its own the bar sticks to the bottom of the screen: the
  // form is several screens long.
  return footer ? <>{body}{footer(saveBar)}</> : <>{body}<div className="sticky bottom-0 bg-[#1a1b23] py-3 mt-4 border-t border-white/10">{saveBar}</div></>;
}
