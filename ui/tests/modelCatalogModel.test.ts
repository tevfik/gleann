import { test } from 'node:test';
import assert from 'node:assert/strict';
import { matching, type CatalogModel } from '../src/components/modelCatalogModel.ts';

const model = (id: string, name: string, group: string): CatalogModel => ({ id, name, group, installed: false, state: 'available' });

test('the filter finds models by name and group, in any order of the words', () => {
  const models = [model('1', '[TinyASR] Turkish, Azerbaijani', 'TinyASR'), model('2', '[TinyASR] Greek', 'TinyASR'), model('3', 'small', 'Whisper')];
  assert.deepEqual(matching(models, '').map(m => m.id), ['1', '2', '3']);
  assert.deepEqual(matching(models, 'turkish TINY').map(m => m.id), ['1']);
  assert.deepEqual(matching(models, 'whisper').map(m => m.id), ['3']);
  assert.deepEqual(matching(models, 'klingon'), []);
});
