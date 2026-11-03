// The body editor and viewer: CodeMirror 6. This module is loaded on demand
// (see CodeEditor.tsx), so the dashboard starts without it.
//
// Performance: CodeMirror draws only the lines in view, and parses in the
// background, so a large body costs little. Colours come from the dashboard's
// stylesheet (the tok-* classes), so they follow its light and dark themes.
import { Compartment, EditorState, type Extension } from '@codemirror/state';
import {
  drawSelection,
  EditorView,
  highlightActiveLine,
  highlightActiveLineGutter,
  highlightSpecialChars,
  keymap,
  lineNumbers,
  placeholder,
} from '@codemirror/view';
import { bracketMatching, foldGutter, foldKeymap, indentOnInput, syntaxHighlighting } from '@codemirror/language';
import { defaultKeymap, history, historyKeymap, indentWithTab, isolateHistory } from '@codemirror/commands';
import { highlightSelectionMatches, search, searchKeymap } from '@codemirror/search';
import { tagHighlighter, tags as t } from '@lezer/highlight';
import { json } from '@codemirror/lang-json';
import { html } from '@codemirror/lang-html';
import { xml } from '@codemirror/lang-xml';
import { css } from '@codemirror/lang-css';
import { javascript } from '@codemirror/lang-javascript';
import type { Lang } from './lang';

// CodeMirror adds its layout styles in <style> elements. The page's
// Content-Security-Policy allows those only with this per-page nonce, which the
// server puts in a <meta> tag (none in `vite` dev, which sets no policy).
const nonce = document.querySelector<HTMLMetaElement>('meta[name="csp-nonce"]')?.content;

function language(l: Lang): Extension {
  switch (l) {
    case 'json':
      return json();
    case 'html':
      return html();
    case 'xml':
      return xml();
    case 'css':
      return css();
    case 'js':
      return javascript();
    default:
      return [];
  }
}

// Syntax token → CSS class (coloured in styles.css, light and dark). The most
// specific rule wins, so e.g. JSON's null (a kind of keyword) is a constant.
const highlighter = tagHighlighter([
  { tag: [t.propertyName, t.attributeName], class: 'tok-key' },
  { tag: [t.string, t.special(t.string), t.attributeValue, t.regexp], class: 'tok-str' },
  { tag: [t.number, t.bool, t.null, t.atom, t.unit, t.color, t.escape], class: 'tok-const' },
  { tag: t.tagName, class: 'tok-tag' },
  { tag: [t.keyword, t.operatorKeyword, t.controlKeyword, t.definitionKeyword, t.moduleKeyword], class: 'tok-kw' },
  { tag: [t.typeName, t.className, t.namespace, t.macroName, t.function(t.variableName), t.function(t.propertyName)], class: 'tok-type' },
  { tag: [t.meta, t.documentMeta, t.processingInstruction], class: 'tok-meta' },
  { tag: t.comment, class: 'tok-comment' },
  { tag: [t.punctuation, t.separator, t.bracket, t.angleBracket], class: 'tok-punct' },
  { tag: t.invalid, class: 'tok-invalid' },
  { tag: [t.link, t.url], class: 'tok-link' },
  { tag: [t.heading, t.strong], class: 'tok-strong' },
]);

// Typing over a selection: Chrome's own editing would wrap the new text in a
// <span style="color:…"> to keep the old token's colour, which the page's CSP
// blocks (a console error each time). Make the replacement here instead.
const typeOverSelection = EditorView.domEventHandlers({
  beforeinput(e, view) {
    if (e.inputType !== 'insertText' || !e.data || e.isComposing || view.composing || view.state.selection.main.empty) return false;
    e.preventDefault();
    view.dispatch(view.state.replaceSelection(e.data), { userEvent: 'input.type', scrollIntoView: true });
    return true;
  },
});

const theme = EditorView.theme({
  '&': { fontSize: '12px', color: 'var(--fg)', backgroundColor: 'var(--code)', border: '1px solid var(--line)', borderRadius: '6px' },
  '&.cm-focused': { outline: '2px solid var(--blue)', outlineOffset: '-1px' },
  '.cm-scroller': { fontFamily: 'var(--mono)', lineHeight: '1.45' },
  '.cm-content': { caretColor: 'var(--fg)' },
  '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--fg)' },
  '.cm-gutters': { backgroundColor: 'var(--code)', color: 'var(--muted)', borderRight: '1px solid var(--line)', borderRadius: '6px 0 0 6px' },
  '.cm-activeLine': { backgroundColor: 'color-mix(in srgb, var(--hover) 60%, transparent)' },
  '.cm-activeLineGutter': { backgroundColor: 'var(--hover)' },
  '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection': {
    backgroundColor: 'var(--sel) !important',
  },
  '.cm-selectionMatch': { backgroundColor: 'color-mix(in srgb, var(--amber) 22%, transparent)' },
  '&.cm-focused .cm-matchingBracket': { backgroundColor: 'color-mix(in srgb, var(--green) 25%, transparent)', outline: 'none' },
  '.cm-searchMatch': { backgroundColor: 'color-mix(in srgb, var(--amber) 35%, transparent)', outline: '1px solid var(--amber)' },
  '.cm-searchMatch.cm-searchMatch-selected': { backgroundColor: 'color-mix(in srgb, var(--orange) 45%, transparent)' },
  '.cm-panels': { backgroundColor: 'var(--panel)', color: 'var(--fg)' },
  '.cm-panels.cm-panels-top': { borderBottom: '1px solid var(--line)' },
  // The search panel's fields and buttons. CodeMirror's own rules for them assume
  // its light theme (white field, light gradient buttons) and are more specific
  // than a theme rule, hence the longer selectors: they use the dashboard's colours.
  '&.cm-editor .cm-panels .cm-textfield': {
    color: 'var(--fg)',
    backgroundColor: 'var(--bg)',
    border: '1px solid var(--line)',
    borderRadius: '6px',
    padding: '2px 6px',
    fontSize: '12px',
  },
  '&.cm-editor .cm-panels .cm-textfield::placeholder': { color: 'var(--muted)' },
  '&.cm-editor .cm-panels .cm-button': {
    color: 'var(--fg)',
    backgroundColor: 'var(--panel)',
    backgroundImage: 'none',
    border: '1px solid var(--line)',
    borderRadius: '6px',
    padding: '1px 8px',
    fontSize: '12px',
  },
  '&.cm-editor .cm-panels .cm-button:hover': { backgroundColor: 'var(--hover)' },
  '&.cm-editor .cm-panels .cm-button:active': { backgroundImage: 'none', backgroundColor: 'var(--sel)' },
  '&.cm-editor .cm-panels label': { color: 'var(--fg)', fontSize: '12px' },
  '&.cm-editor .cm-panels [name=close]': { color: 'var(--muted)', fontSize: '16px' },
  '.cm-placeholder': { color: 'var(--muted)' },
  '.cm-foldPlaceholder': { backgroundColor: 'var(--hover)', border: '1px solid var(--line)', color: 'var(--muted)', padding: '0 4px' },
  '.cm-foldGutter .cm-gutterElement': { cursor: 'pointer', padding: '0 2px' },
  '.cm-tooltip': { backgroundColor: 'var(--panel)', border: '1px solid var(--line)' },
});

export interface Editor {
  /** The current text. */
  doc(): string;
  /** Replaces the text without reporting it as a change (it came from outside). */
  setDoc(text: string): void;
  /** Replaces the text as one undoable edit, reported like typing. */
  replaceAll(text: string): void;
  setLang(l: Lang): void;
  setEditable(on: boolean): void;
  destroy(): void;
}

export interface EditorOptions {
  doc: string;
  lang: Lang;
  /** A viewer: text can be selected, searched and copied, not changed. */
  readOnly: boolean;
  /** An editor that is switched off for now (e.g. "Replace the body" unticked). */
  disabled?: boolean;
  label: string;
  placeholder?: string;
  onChange?: (text: string) => void;
}

export function createEditor(parent: HTMLElement, o: EditorOptions): Editor {
  const langSlot = new Compartment();
  const editSlot = new Compartment();
  const editable = (on: boolean) => [EditorView.editable.of(on), EditorState.readOnly.of(!on)];
  let quiet = false; // set while applying text that came from outside

  const view = new EditorView({
    parent,
    state: EditorState.create({
      doc: o.doc,
      extensions: [
        nonce ? EditorView.cspNonce.of(nonce) : [],
        lineNumbers(),
        foldGutter(),
        highlightSpecialChars(),
        drawSelection(),
        bracketMatching(),
        highlightSelectionMatches(),
        o.readOnly ? [] : [history(), indentOnInput(), highlightActiveLine(), highlightActiveLineGutter(), typeOverSelection],
        search({ top: true }),
        keymap.of([...(o.readOnly ? [] : [indentWithTab]), ...defaultKeymap, ...historyKeymap, ...searchKeymap, ...foldKeymap]),
        syntaxHighlighting(highlighter),
        EditorView.lineWrapping,
        theme,
        langSlot.of(language(o.lang)),
        o.readOnly ? EditorState.readOnly.of(true) : editSlot.of(editable(!o.disabled)),
        EditorView.contentAttributes.of({ 'aria-label': o.label }),
        o.placeholder ? placeholder(o.placeholder) : [],
        EditorView.updateListener.of((u) => {
          if (u.docChanged && !quiet) o.onChange?.(u.state.doc.toString());
        }),
      ],
    }),
  });

  // A whole-text replacement (Format, or text from outside) is an undo step of its own:
  // never merged with the typing just before or after it.
  const replace = (text: string) =>
    view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text }, annotations: isolateHistory.of('full') });
  return {
    doc: () => view.state.doc.toString(),
    setDoc(text) {
      quiet = true;
      try {
        replace(text);
      } finally {
        quiet = false;
      }
    },
    replaceAll: replace,
    setLang: (l) => view.dispatch({ effects: langSlot.reconfigure(language(l)) }),
    setEditable: (on) => !o.readOnly && view.dispatch({ effects: editSlot.reconfigure(editable(on)) }),
    destroy: () => view.destroy(),
  };
}
