import { describe, expect, it } from 'vitest';
import { formatCode, formatJSON, formatXML } from './format';
import { contentTypeIn, detectLang, langOfType, sniffLang } from './lang';

describe('formatJSON', () => {
  it('indents, and keeps numbers and strings exactly as written', () => {
    const src = '{"id":12345678901234567890,"price":1.10,"s":"a\\"b\\u00e9,:{}[]","list":[1,{"x":null}],"e":{},"f":[ ]}';
    expect(formatJSON(src)).toBe(
      [
        '{',
        '  "id": 12345678901234567890,',
        '  "price": 1.10,',
        '  "s": "a\\"b\\u00e9,:{}[]",',
        '  "list": [',
        '    1,',
        '    {',
        '      "x": null',
        '    }',
        '  ],',
        '  "e": {},',
        '  "f": []',
        '}',
      ].join('\n'),
    );
  });

  it('is idempotent and leaves only whitespace changed', () => {
    const once = formatJSON('[true,false,"x y"]');
    expect(formatJSON(once)).toBe(once);
    expect(once.replace(/\s+(?=(?:[^"]*"[^"]*")*[^"]*$)/g, '')).toBe('[true,false,"x y"]');
  });

  it('rejects invalid JSON', () => {
    expect(() => formatJSON('{"a":}')).toThrow(SyntaxError);
  });
});

describe('formatXML', () => {
  it('indents elements and keeps the declaration, comments, CDATA and text', () => {
    const src = '<?xml version="1.0" encoding="UTF-8"?><r a="1 &amp; &quot;2&quot;"><!-- c --><item id="x"><name>A &lt; B</name><empty/></item><d><![CDATA[<raw>]]></d></r>';
    expect(formatXML(src)).toBe(
      [
        '<?xml version="1.0" encoding="UTF-8"?>',
        '<r a="1 &amp; &quot;2&quot;">',
        '  <!-- c -->',
        '  <item id="x">',
        '    <name>A &lt; B</name>',
        '    <empty/>',
        '  </item>',
        '  <d>',
        '    <![CDATA[<raw>]]>',
        '  </d>',
        '</r>',
      ].join('\n'),
    );
  });

  it('keeps mixed content on one line, whitespace and all', () => {
    expect(formatXML('<p>Hello <b>big</b>  world</p>')).toBe('<p>Hello <b>big</b>  world</p>');
  });

  it('rejects XML that is not well-formed', () => {
    expect(() => formatXML('<a><b></a>')).toThrow(/Not well-formed XML/);
  });
});

describe('formatCode', () => {
  it('formats HTML with Prettier, loaded on demand', async () => {
    const out = await formatCode('html', '<div><p>Hi</p><ul><li>a</li><li>b</li></ul></div>');
    expect(out.split('\n').length).toBeGreaterThan(3);
    expect(out).toContain('<li>a</li>');
  });

  it('explains what failed', async () => {
    await expect(formatCode('json', '{nope')).rejects.toThrow(/^Not valid JSON/);
    await expect(formatCode('css', 'a { color: red')).rejects.toThrow(/^Could not format as CSS/);
  });

  it('leaves plain text alone', async () => {
    expect(await formatCode('text', ' a  b ')).toBe(' a  b ');
  });
});

describe('language detection', () => {
  it('follows the Content-Type', () => {
    expect(langOfType('application/json; charset=utf-8')).toBe('json');
    expect(langOfType('application/problem+json')).toBe('json');
    expect(langOfType('text/html')).toBe('html');
    expect(langOfType('application/soap+xml')).toBe('xml');
    expect(langOfType('text/xml')).toBe('xml');
    expect(langOfType('image/svg+xml')).toBe('xml');
    expect(langOfType('text/css')).toBe('css');
    expect(langOfType('application/javascript')).toBe('js');
    expect(langOfType('text/plain')).toBeNull();
    expect(langOfType('')).toBeNull();
  });

  it('looks at the body when the type does not say', () => {
    expect(sniffLang('  \n {"a":1}')).toBe('json');
    expect(sniffLang('[1]')).toBe('json');
    expect(sniffLang('<?xml version="1.0"?><a/>')).toBe('xml');
    expect(sniffLang('<!DOCTYPE html><html></html>')).toBe('html');
    expect(sniffLang('hello')).toBe('text');
    expect(detectLang('text/plain', '{"a":1}')).toBe('json');
    expect(detectLang('application/xml', '{"a":1}')).toBe('xml');
  });

  it('finds the Content-Type in header lines', () => {
    expect(contentTypeIn('X-A: 1\ncontent-type: text/html; charset=utf-8\n')).toBe('text/html; charset=utf-8');
    expect(contentTypeIn('X-A: 1')).toBeUndefined();
  });
});
