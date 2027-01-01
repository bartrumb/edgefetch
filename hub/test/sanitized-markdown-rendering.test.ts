// Clean Markdown must stay clean after a Markdown renderer has read it. Go decides what a code span is
// (`internal/extract`); here three renderers that pass raw HTML through read what Go returned, for whole documents and
// for pages of them, and nothing but the elements of Markdown itself may come out. The three differ where it counts:
// commonmark follows the specification, markdown-it looks for tables before code fences, and marked takes a defined
// `[label]` whole.
import assert from 'node:assert/strict';
import test from 'node:test';

import * as commonmark from 'commonmark';
import MarkdownIt from 'markdown-it';
import { marked, type Token } from 'marked';

import { cleanPage } from '../src/markdown-checks.ts';
import { cleanDocument } from './support/markdown-checks.ts';

const commonmarkParser = new commonmark.Parser();
const commonmarkWriter = new commonmark.HtmlRenderer();
const markdownIt = new MarkdownIt({ html: true, linkify: true });

/** The attributes each renderer writes by itself. Any other tag or attribute came from the text. */
const ownAttributes: Record<string, readonly string[]> = {
  a: ['href', 'title'],
  img: ['src', 'alt', 'title'],
  code: ['class'],
  ol: ['start'],
  th: ['style', 'align'],
  td: ['style', 'align'],
};
const ownTags = new Set([
  ...Object.keys(ownAttributes),
  ...['p', 'pre', 'em', 'strong', 'ul', 'li', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'blockquote', 'hr', 'br'],
  ...['table', 'thead', 'tbody', 'tr', 'del', 's'],
]);

/** What in `html` a renderer did not write by itself. Renderers escape `<` in text, so each one left starts a tag. */
function foreignMarkup(html: string): string[] {
  const found: string[] = [];
  for (const m of html.matchAll(/<(\/?)([A-Za-z][A-Za-z0-9-]*)?([^<>]*)>?/g)) {
    const [whole, , name = '', rest = ''] = m;
    const tag = name.toLowerCase();
    if (!ownTags.has(tag) || !whole.endsWith('>')) {
      found.push(whole.slice(0, 80));
      continue;
    }
    for (const attr of rest.matchAll(/([^\s"'=/]+)\s*(?:=\s*("[^"]*"|'[^']*'|[^\s"']*))?/g)) {
      const attrName = attr[1]!.toLowerCase();
      const value = (attr[2] ?? '').replace(/^["']|["']$/g, '');
      const isOwn = ownAttributes[tag]?.includes(attrName) ?? false;
      if (!isOwn || /^\s*(?:javascript|vbscript|data):/i.test(value)) found.push(`${tag}[${attrName}=${value.slice(0, 40)}]`);
    }
  }
  return found;
}

interface MarkdownItToken {
  type: string;
  content: string;
  children: MarkdownItToken[] | null;
}

/** Raw HTML that each renderer found in `markdown`, and what is foreign in the HTML it wrote. */
function renderedMarkup(markdown: string): string[] {
  const found: string[] = [];
  const tree = commonmarkParser.parse(markdown);
  const walker = tree.walker();
  for (let step = walker.next(); step; step = walker.next()) {
    if (step.entering && (step.node.type === 'html_inline' || step.node.type === 'html_block')) {
      found.push(`commonmark ${step.node.type}: ${String(step.node.literal).slice(0, 80)}`);
    }
  }
  found.push(...foreignMarkup(commonmarkWriter.render(tree)).map((f) => `commonmark html: ${f}`));

  const visit = (tokens: MarkdownItToken[]) => {
    for (const token of tokens) {
      if (token.type === 'html_inline' || token.type === 'html_block') found.push(`markdown-it ${token.type}: ${token.content.slice(0, 80)}`);
      if (token.children) visit(token.children);
    }
  };
  visit(markdownIt.parse(markdown, {}) as MarkdownItToken[]);
  found.push(...foreignMarkup(markdownIt.render(markdown)).map((f) => `markdown-it html: ${f}`));

  const tokens = marked.lexer(markdown, { gfm: true });
  marked.walkTokens(tokens, (token: Token) => {
    if (token.type === 'html') found.push(`marked html token: ${token.raw.slice(0, 80)}`);
  });
  found.push(...foreignMarkup(marked.parser(tokens, { gfm: true })).map((f) => `marked html: ${f}`));
  return found;
}

const payloads = [
  '<input autofocus onfocus=alert(1)>',
  '<script>alert(1)</script>',
  '<img src=x onerror=alert(1)>',
  '<svg onload=alert(1)>',
  '<video src=x onerror=alert(1)>',
  '<foo-bar onclick=alert(1)>x</foo-bar>',
  '<a href="javascript:alert(1)">x</a>',
  '<!-- c -->',
  '<?x y?>',
  '<![CDATA[x]]>',
];

/** Texts in which a renderer pairs the backticks otherwise than a scan of the paragraph from left to right. */
const shells: Record<string, (payload: string) => string> = {
  'list items': (p) => `- a \`\n- b \` c \` ${p} \` d`,
  'ordered list items': (p) => `1. a \`\n2. b \` c \` ${p} \` d`,
  'paragraph then list': (p) => `a \`\n- b \` c \` ${p} \` d`,
  'atx heading': (p) => `# Title \`\nb \` c \` ${p} \` d`,
  'setext heading': (p) => `Title \`\n=====\nb \` c \` ${p} \` d`,
  'thematic break': (p) => `a \`\n***\nb \` c \` ${p} \` d`,
  'link reference definition': (p) => `[x]: /u "\`"\na \` b \` ${p} \` c`,
  'definition label': (p) => `[x\`y]: /u\na \` b \` ${p} \` c`,
  'definition on three lines': (p) => `[x]:\n/u\n"t\`"\na \` b \` ${p} \` c`,
  'indented code': (p) => `p\n\n    code \`\nb \` c \` ${p} \` d`,
  'link title, double quotes': (p) => `[a](/u "t\`") d \` e \` ${p} \` f`,
  'link title, single quotes': (p) => `[a](/u 't\`') d \` e \` ${p} \` f`,
  'link title, parentheses': (p) => `[a](/u (t\`)) d \` e \` ${p} \` f`,
  'link title on the next line': (p) => `[a](/u "t\n\`") d \` e \` ${p} \` f`,
  'link destination in angle brackets': (p) => `[a](</u\`>) d \` e \` ${p} \` f`,
  'image title': (p) => `![a](https://example.com/i.png "t\`") d \` e \` ${p} \` f`,
  'reference link label': (p) => `[a][x\`y] d \` e \` ${p} \` f\n\n[x\`y]: /u`,
  'shortcut reference label': (p) => `[a\`b] \` \`${p}\`\n\n[a\`b]: /u`,
  'collapsed reference label': (p) => `[a\`b][] \` \`${p}\`\n\n[a\`b]: /u`,
  'image reference label': (p) => `![a\`b] \` \`${p}\`\n\n[a\`b]: /u`,
  'reference label over two lines': (p) => `[a\n\`b] \` \`${p}\`\n\n[a\n\`b]: /u`,
  'reference label in a list item': (p) => `- [a\`b] \` \`${p}\`\n\n[a\`b]: /u`,
  'footnote label': (p) => `[^a\`b] \` \`${p}\`\n\n[^a\`b]: note`,
  'reference label that starts in a span': (p) => `_y \`a[\` b] \`x_ ${p}\`\n\n[\` b]: /u`,
  'reference label after an escaped bracket': (p) => `[a \\] \`b] \` c \`${p}\`\n\n[a \\] \`b]: /u`,
  'table cells': (p) => `| h1 | h2 |\n| --- | --- |\n| \` | \` c \` ${p} \` |`,
  'table cells with text': (p) => `| h1 | h2 |\n| --- | --- |\n| key \` | press \` then \`${p}\` ok |`,
  'table without outer pipes': (p) => `h1 | h2\n--- | ---\n\`a | ${p}\` b`,
  'table header without outer pipes': (p) => `\`h | ${p}\` | Value\n--- | ---\na | b`,
  'backslash before two backticks': (p) => `\\\`\` a \` ${p} \` b`,
  'backslash before three backticks': (p) => `\\\`\`\` a \`\` ${p} \`\` b`,
  'backslash before the closing backtick': (p) => `\` a \\\` ${p} \` b \``,
  'bare CR line ending': (p) => `a \`\rb \` c \` ${p} \` d`,
  'bare address before a backtick': (p) => `https://example.com/a\` b \` c \` ${p} \` d`,
  'www address before a backtick': (p) => `www.example.com/a\` b \` c \` ${p} \` d`,
  'span over two lines': (p) => `a \` b\nc \` ${p} \` d \``,
  'runs of unequal length': (p) => `\`\` a \` ${p} \` b`,
  blockquote: (p) => `> a \`\nb \` c \` ${p} \` d`,
  'lazy blockquote line': (p) => `> a \` b\nc \` ${p} \` d \` e`,
  'html block start': (p) => `<div>\`\nb \` c \` ${p} \` d`,
  'comment around a backtick': (p) => `a <!-- \` --> b \` c \` ${p} \` d`,
  'autolink around a backtick': (p) => `<https://example.com/\`> b \` c \` ${p} \` d`,
  'emphasis around a backtick': (p) => `*a \`* ${p} \`*`,
  'fence line that reads as a table header': (p) => `\`\`\` a | b\n--- | ---\n${p}\n\`\`\``,
  'tilde fence line that reads as a table header': (p) => `~~~ a | b\n--- | ---\n${p}\n~~~`,
  'plain span': (p) => `a \`${p}\` b`,
  'no span': (p) => `a ${p} b`,
};

test('no renderer finds markup in a clean document', () => {
  let checked = 0;
  for (const [shell, build] of Object.entries(shells)) {
    for (const payload of payloads) {
      const markdown = build(payload);
      const clean = cleanDocument(markdown);
      assert.deepEqual(renderedMarkup(clean), [], `${shell}\n in: ${JSON.stringify(markdown)}\nout: ${JSON.stringify(clean)}`);
      const page = cleanPage({ text: markdown, checkpoints: [] }, 0, markdown);
      assert.deepEqual(renderedMarkup(page), [], `${shell}, as a page\n in: ${JSON.stringify(markdown)}\nout: ${JSON.stringify(page)}`);
      checked += 2;
    }
  }
  assert.equal(checked, Object.keys(shells).length * payloads.length * 2);
});

test('no renderer finds markup in a page that a clean document does not show', () => {
  // Each document is one code span, or several, as a whole. A page that starts or ends inside a span reads the rest of
  // it as Markdown.
  const documents = [
    'see `` [a](/u "t`") d ` e ` <input autofocus onfocus=alert(1)> ` f `` end',
    'Intro with `Vec<T>`.\n\nsee `` a ` b ` <input autofocus onfocus=alert(1)> ` c `` end\n\nLast `Map<K, V>` one.',
    '- one `` ` <img src=x onerror=alert(1)> ` ``\n- two `<script>alert(1)</script>` end',
    '| a | b |\n| --- | --- |\n| `` ` <svg onload=alert(1)> ` `` | `<b>` |',
  ];
  for (const markdown of documents) {
    const text = cleanDocument(markdown);
    assert.deepEqual(renderedMarkup(text), [], `document: ${JSON.stringify(text)}`);
    for (let start = 0; start < text.length; start++) {
      for (const end of new Set([text.length, Math.min(text.length, start + 24), start + 1])) {
        const page = cleanPage({ text, checkpoints: [] }, start, text.slice(start, end));
        assert.deepEqual(renderedMarkup(page), [], `page [${start}, ${end}) of ${JSON.stringify(text)}\nout: ${JSON.stringify(page)}`);
      }
    }
    for (let end = 1; end <= text.length; end++) {
      const page = cleanPage({ text, checkpoints: [] }, 0, text.slice(0, end));
      assert.deepEqual(renderedMarkup(page), [], `page [0, ${end}) of ${JSON.stringify(text)}\nout: ${JSON.stringify(page)}`);
    }
  }
});

test('code that holds < stays readable where every renderer reads the same span', () => {
  const readable: Record<string, string[]> = {
    'A `Vec<T>` holds values.': ['<code>Vec&lt;T&gt;</code>'],
    'Returns `Promise<void>` later.': ['<code>Promise&lt;void&gt;</code>'],
    'Wrap it in `<SomeContext>` first.': ['<code>&lt;SomeContext&gt;</code>'],
    '- `Vec<T>` one\n- `Option<T>` two': ['<code>Vec&lt;T&gt;</code>', '<code>Option&lt;T&gt;</code>'],
    '| Type | Use |\n| --- | --- |\n| `Vec<T>` | a list |': ['<code>Vec&lt;T&gt;</code>'],
    'See [the docs](https://example.com/docs) for `Vec<T>`.': ['<code>Vec&lt;T&gt;</code>'],
    '[`Vec<T>`](https://example.com/vec) holds `Map<K, V[]>` values.': ['<code>Vec&lt;T&gt;</code>', '<code>Map&lt;K, V[]&gt;</code>'],
  };
  for (const [markdown, wants] of Object.entries(readable)) {
    const clean = cleanDocument(markdown);
    assert.equal(clean, markdown);
    assert.deepEqual(renderedMarkup(clean), []);
    const page = cleanPage({ text: clean, checkpoints: [] }, 0, clean);
    assert.equal(page, markdown, 'a page that is the whole document');
    const rendered = [
      commonmarkWriter.render(commonmarkParser.parse(clean)),
      markdownIt.render(clean),
      marked.parse(clean, { gfm: true, async: false }),
    ];
    for (const html of rendered) {
      for (const want of wants) assert.ok(html.includes(want), `${want} in ${html}`);
    }
  }
});
