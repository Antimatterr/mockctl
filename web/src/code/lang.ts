// Which language a body is in, for highlighting and formatting. Small and
// dependency-free: it is part of the main bundle, unlike the editor itself.

export type Lang = 'json' | 'html' | 'xml' | 'css' | 'js' | 'text';

export const LANGS: [Lang, string][] = [
  ['json', 'JSON'],
  ['html', 'HTML'],
  ['xml', 'XML'],
  ['css', 'CSS'],
  ['js', 'JavaScript'],
  ['text', 'Plain text'],
];

export const langName = (l: Lang) => LANGS.find(([k]) => k === l)?.[1] ?? l;

/** The language of a Content-Type, or null if it doesn't say. */
export function langOfType(contentType: string | null | undefined): Lang | null {
  const t = (contentType ?? '').split(';')[0].trim().toLowerCase();
  if (!t) return null;
  if (t === 'application/json' || t.endsWith('+json') || t.endsWith('/json') || t === 'text/x-json') return 'json';
  if (t === 'text/html' || t === 'application/xhtml+xml') return 'html';
  if (t.endsWith('/xml') || t.endsWith('+xml')) return 'xml';
  if (t === 'text/css') return 'css';
  if (t.includes('javascript') || t.includes('ecmascript')) return 'js';
  return null;
}

/** Guesses from the start of the body. Reads at most a few hundred characters, so it is cheap on any size. */
export function sniffLang(body: string): Lang {
  let i = 0;
  while (i < body.length && i < 4096 && /\s/.test(body[i])) i++;
  const head = body.slice(i, i + 200).toLowerCase();
  if (head.startsWith('{') || head.startsWith('[')) return 'json';
  if (head.startsWith('<?xml')) return 'xml';
  if (head.startsWith('<!doctype html') || head.startsWith('<html') || head.startsWith('<')) return 'html';
  return 'text';
}

/** The body's language: from its Content-Type when that says, else from the body. */
export function detectLang(contentType: string | null | undefined, body: string): Lang {
  return langOfType(contentType) ?? sniffLang(body);
}

/** The Content-Type in "Key: Value" header lines, if any (ignores lines that don't parse). */
export function contentTypeIn(headerLines: string): string | undefined {
  for (const line of headerLines.split('\n')) {
    const i = line.indexOf(':');
    if (i > 0 && line.slice(0, i).trim().toLowerCase() === 'content-type') return line.slice(i + 1).trim();
  }
  return undefined;
}
