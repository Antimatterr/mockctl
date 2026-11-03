// "Format" for bodies. JSON and XML are formatted here; HTML, CSS and JS by
// Prettier, which is large and so loaded only the first time it is needed.
import type { Lang } from './lang';

/**
 * Re-indents JSON without parsing its values, so numbers keep every digit
 * (JSON.parse would round 12345678901234567890) and strings keep their escapes.
 * Throws a SyntaxError for invalid JSON.
 */
export function formatJSON(src: string, indent = '  '): string {
  JSON.parse(src); // validate, with the browser's error message
  const out: string[] = [];
  let depth = 0;
  const newline = () => out.push('\n', indent.repeat(depth));
  const n = src.length;
  for (let i = 0; i < n; ) {
    const c = src[i];
    switch (c) {
      case ' ':
      case '\t':
      case '\n':
      case '\r':
        i++;
        break;
      case '"': {
        let j = i + 1;
        while (src[j] !== '"') j += src[j] === '\\' ? 2 : 1;
        out.push(src.slice(i, j + 1));
        i = j + 1;
        break;
      }
      case '{':
      case '[': {
        let j = i + 1;
        while (j < n && ' \t\n\r'.includes(src[j])) j++;
        if (src[j] === (c === '{' ? '}' : ']')) {
          out.push(c, src[j]); // empty: {} or []
          i = j + 1;
          break;
        }
        depth++;
        out.push(c);
        newline();
        i++;
        break;
      }
      case '}':
      case ']':
        depth--;
        newline();
        out.push(c);
        i++;
        break;
      case ',':
        out.push(',');
        newline();
        i++;
        break;
      case ':':
        out.push(': ');
        i++;
        break;
      default: {
        // a number, true, false or null
        let j = i;
        while (j < n && !',:]} \t\n\r'.includes(src[j])) j++;
        out.push(src.slice(i, j));
        i = j;
      }
    }
  }
  return out.join('');
}

const ELEMENT = 1, TEXT = 3, CDATA = 4, PI = 7, COMMENT = 8, DOCTYPE = 10;

const escText = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const escAttr = (s: string) =>
  s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;').replace(/\n/g, '&#10;').replace(/\r/g, '&#13;').replace(/\t/g, '&#9;');

function startTag(el: Element): string {
  let s = '<' + el.tagName;
  for (const a of Array.from(el.attributes)) s += ` ${a.name}="${escAttr(a.value)}"`;
  return s;
}

/** Writes a node on one line, exactly (used inside mixed content, where whitespace matters). */
function inline(node: Node): string {
  switch (node.nodeType) {
    case ELEMENT: {
      const el = node as Element;
      if (!el.childNodes.length) return startTag(el) + '/>';
      return startTag(el) + '>' + Array.from(el.childNodes, inline).join('') + `</${el.tagName}>`;
    }
    case TEXT:
      return escText(node.nodeValue ?? '');
    default:
      return other(node);
  }
}

function other(node: Node): string {
  switch (node.nodeType) {
    case CDATA:
      return `<![CDATA[${node.nodeValue}]]>`;
    case COMMENT:
      return `<!--${node.nodeValue}-->`;
    case PI: {
      const p = node as ProcessingInstruction;
      return `<?${p.target}${p.data ? ' ' + p.data : ''}?>`;
    }
    case DOCTYPE:
      return new XMLSerializer().serializeToString(node);
  }
  return '';
}

function block(node: Node, depth: number, out: string[]) {
  const pad = '  '.repeat(depth);
  if (node.nodeType !== ELEMENT) {
    if (node.nodeType === TEXT) {
      const t = node.nodeValue?.trim();
      if (t) out.push(pad + escText(t));
    } else out.push(pad + other(node));
    return;
  }
  const el = node as Element;
  const kids = Array.from(el.childNodes);
  const mixed = kids.some((k) => k.nodeType === TEXT && k.nodeValue?.trim()) && kids.some((k) => k.nodeType !== TEXT);
  const onlyText = kids.length > 0 && kids.every((k) => k.nodeType === TEXT);
  if (mixed || onlyText) {
    out.push(pad + inline(el)); // text is content: keep it exactly
    return;
  }
  const children = kids.filter((k) => !(k.nodeType === TEXT && !k.nodeValue?.trim()));
  if (!children.length) {
    out.push(pad + startTag(el) + '/>');
    return;
  }
  out.push(pad + startTag(el) + '>');
  for (const k of children) block(k, depth + 1, out);
  out.push(`${pad}</${el.tagName}>`);
}

/** Pretty-prints XML. Throws if it isn't well-formed. */
export function formatXML(src: string): string {
  const doc = new DOMParser().parseFromString(src, 'application/xml');
  const error = doc.getElementsByTagName('parsererror')[0];
  if (error) {
    const why = (error.textContent ?? '').trim().split('\n').find((l) => l.trim() && !/^This page contains|^Below is a rendering/.test(l));
    throw new Error(`Not well-formed XML${why ? `: ${why.trim()}` : ''}`);
  }
  const out: string[] = [];
  const decl = /^\s*(<\?xml[^?]*\?>)/.exec(src)?.[1]; // the declaration is not a node
  if (decl) out.push(decl);
  for (const n of Array.from(doc.childNodes)) block(n, 0, out);
  return out.join('\n');
}

// ---------- Prettier (loaded on first use) ----------
type Prettier = { format: (src: string, opts: object) => Promise<string>; plugins: object[] };
let prettier: Promise<Prettier> | undefined;

function loadPrettier(): Promise<Prettier> {
  prettier ??= Promise.all([
    import('prettier/standalone'),
    import('prettier/plugins/html'),
    import('prettier/plugins/postcss'),
    import('prettier/plugins/babel'),
    import('prettier/plugins/estree'),
  ]).then(([p, ...plugins]) => ({ format: p.format, plugins }));
  prettier.catch(() => (prettier = undefined)); // let a later click retry
  return prettier;
}

const PARSER: Partial<Record<Lang, string>> = { html: 'html', css: 'css', js: 'babel' };

/** Formats src as lang. Throws (with a readable message) if it can't be parsed. */
export async function formatCode(lang: Lang, src: string): Promise<string> {
  switch (lang) {
    case 'json':
      try {
        return formatJSON(src);
      } catch (e) {
        throw new Error(`Not valid JSON: ${(e as Error).message}`);
      }
    case 'xml':
      return formatXML(src);
    case 'text':
      return src;
  }
  const p = await loadPrettier();
  try {
    const out = await p.format(src, { parser: PARSER[lang], plugins: p.plugins, printWidth: 120 });
    return out.replace(/\n$/, '');
  } catch (e) {
    throw new Error(`Could not format as ${lang.toUpperCase()}: ${String((e as Error).message).split('\n')[0]}`);
  }
}
