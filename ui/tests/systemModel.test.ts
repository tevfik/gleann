import { test } from 'node:test';
import assert from 'node:assert/strict';
import { pluginBadge, sendAll, taskProgress, versionText, type PluginInfo } from '../src/components/systemModel.ts';

const plugin = (p: Partial<PluginInfo>): PluginInfo => ({ name: 'p', status: 'installed', in_catalog: true, ...p });

test('a plugin says whether it runs', () => {
  assert.equal(pluginBadge(plugin({ status: 'not_installed' })), 'Available');
  assert.equal(pluginBadge(plugin({ state: 'ready' })), 'Running');
  assert.equal(pluginBadge(plugin({ state: 'not_ready' })), 'Not ready');
  assert.equal(pluginBadge(plugin({ state: 'stopped' })), 'Installed');
  assert.equal(versionText('1.2.3'), 'v1.2.3');
  assert.equal(versionText('v1.2.3'), 'v1.2.3');
  assert.equal(versionText(undefined), '');
});

test('a running task shows how far it is', () => {
  assert.equal(taskProgress({ status: 'running', progress: 0.5, message: 'Downloading' }), '50% · Downloading');
  assert.equal(taskProgress({ status: 'running', progress: 0.5, message: '51% of 3 MB' }), '51% of 3 MB');
  assert.equal(taskProgress({ status: 'completed', progress: 1, message: 'Done' }), 'Done');
});

test('a refused or lost request is reported, and the rest is still sent', async () => {
  const sent: string[] = [];
  const send = (async (url: string) => {
    sent.push(url);
    if (url === '/a') return new Response(JSON.stringify({ error: 'busy' }), { status: 409 });
    if (url === '/b') throw new Error('no connection');
    return new Response('{}', { status: 200 });
  }) as typeof fetch;
  const failures = await sendAll([{ what: 'A', url: '/a' }, { what: 'B', url: '/b' }, { what: 'C', url: '/c' }], 'DELETE', send);
  assert.deepEqual(failures, ['A: busy', 'B: no connection']);
  assert.deepEqual(sent, ['/a', '/b', '/c']);
});
