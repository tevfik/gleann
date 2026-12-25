import { test } from 'node:test';
import assert from 'node:assert/strict';
import { copiesNote, isLocalImage, uploadIndexName } from '../src/components/chatModel.ts';

test('images of an answer load only from this server or the page itself', () => {
  const origin = 'http://localhost:8080';
  for (const src of ['data:image/png;base64,AA', 'blob:http://localhost:8080/1', '/assets/a.png', 'a.png', 'http://localhost:8080/x.png']) {
    assert.equal(isLocalImage(src, origin), true, src);
  }
  for (const src of [undefined, '', 'https://example.com/?q=secret', '//example.com/a.png', 'http://localhost:9999/a.png', 'data:text/html,x', 'http://[']) {
    assert.equal(isLocalImage(src, origin), false, String(src));
  }
});

test('an uploaded file gets a valid index name of its own', () => {
  assert.match(uploadIndexName('docs', 'Çok Uzun Dosya Adı (son) v2.PDF', 1e12), /^docs-upload-[a-z0-9-]+-[a-z0-9]{4}$/);
  assert.match(uploadIndexName('docs', '???', 1e12), /^docs-upload-doc-[a-z0-9]{4}$/);
});

test('a source names the other files with its text', () => {
  assert.equal(copiesNote({}), '');
  assert.equal(copiesNote({ also_in: ['a.md', 'b.md'], copies: 2 }), 'Also in: a.md, b.md');
  assert.equal(copiesNote({ also_in: ['a.md'], copies: 4 }), 'Also in: a.md, ...');
});
