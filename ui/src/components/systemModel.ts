// Pure parts of the System page, kept apart so they can be tested.

// A plugin as GET /api/plugins lists it.
export interface PluginInfo {
  name: string;
  icon?: string;
  description?: string;
  repo_url?: string;
  language?: string;
  has_settings?: boolean;
  settings_cmd?: string[];
  status: 'installed' | 'not_installed';
  in_catalog: boolean;
  state?: 'ready' | 'not_ready' | 'stopped';
  installed_version?: string;
}

// What the badge of a plugin says.
export const pluginBadge = (p: PluginInfo): string => {
  if (p.status !== 'installed') return 'Available';
  if (p.state === 'ready') return 'Running';
  if (p.state === 'not_ready') return 'Not ready';
  return 'Installed';
};

export const versionText = (v?: string): string => (!v ? '' : /^\d/.test(v) ? `v${v}` : v);

// The message of a task, with the percentage while it runs.
export const taskProgress = (task: { status: string; progress?: number; message?: string }): string => {
  const pct = Math.round((task.progress ?? 0) * 100);
  const text = task.message ?? '';
  return task.status === 'running' && pct > 0 && pct < 100 && !text.includes('%') ? `${pct}% · ${text}` : text;
};

// Sends the requests one after the other and returns a line for each that failed.
export const sendAll = async (
  requests: { what: string; url: string }[],
  method = 'DELETE',
  send: typeof fetch = fetch,
): Promise<string[]> => {
  const failures: string[] = [];
  for (const { what, url } of requests) {
    try {
      const res = await send(url, { method });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        failures.push(`${what}: ${body.error || `HTTP ${res.status}`}`);
      }
    } catch (err: any) {
      failures.push(`${what}: ${err?.message || err}`);
    }
  }
  return failures;
};
