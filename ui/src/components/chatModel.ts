// The parts of the chat page that need no browser, so that they can be tested.

// isLocalImage reports whether an image of an answer may be loaded: one inside
// the page itself or from this server. An address elsewhere would tell that
// server what is in the answer, and a document can make the model write one.
export function isLocalImage(src: string | undefined, origin: string): boolean {
  if (!src) return false;
  if (/^(data:image\/|blob:)/i.test(src)) return true;
  try {
    return new URL(src, origin).origin === origin;
  } catch {
    return false;
  }
}

// uploadIndexName names the index an uploaded file gets for itself.
export function uploadIndexName(index: string, file: string, now: number): string {
  const slug = file.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 24) || 'doc';
  return `${index}-upload-${slug}-${now.toString(36).slice(-4)}`;
}

// copiesNote names the other files with the same text as a source, or is ''.
export function copiesNote(src: { also_in?: string[]; copies?: number }): string {
  const files = src.also_in ?? [];
  if (files.length === 0) return '';
  return `Also in: ${files.join(', ')}${(src.copies ?? 0) > files.length ? ', ...' : ''}`;
}

// SearchDates are the dates and the order chosen for a search, '' for none.
export type SearchDates = { from: string; to: string; order: '' | 'newest' | 'oldest' };

// dateOptions are the fields of a search request for them, only those that are set.
export function dateOptions(d: SearchDates): { date_from?: string; date_to?: string; order?: string } {
  return {
    ...(d.from && { date_from: d.from }),
    ...(d.to && { date_to: d.to }),
    ...(d.order && { order: d.order }),
  };
}

// sourceDate is when the document of a source is from, or ''. The date of source code
// is only that of its file and says nothing.
export function sourceDate(src: { metadata?: { date?: unknown; kind?: unknown } }): string {
  const { date, kind } = src.metadata ?? {};
  return typeof date === 'string' && kind !== 'code' ? date.replace('T', ' ') : '';
}
