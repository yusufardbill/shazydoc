import { test } from 'node:test';
import assert from 'node:assert/strict';
import { labelLines, tagsToMarkdown } from './mermaid-labels.js';

const n = (content) => ({ content, type: 'normal' });
const b = (content) => ({ content, type: 'strong' });
const i = (content) => ({ content, type: 'em' });

test('bold and italic tags style their words and are not printed', () => {
  assert.deepEqual(labelLines('<b>Toolbox app</b><br/><i>Flask, Gunicorn</i><br>Shop'), [
    [b('Toolbox'), b('app')], [i('Flask,'), i('Gunicorn')], [n('Shop')],
  ]);
  assert.deepEqual(labelLines('<STRONG>a</STRONG> <em>b</em>'), [[b('a'), i('b')]]);
});

test('a style carries over a line break', () => {
  assert.deepEqual(labelLines('<b>a<br/>b</b> c'), [[b('a')], [b('b'), n('c')]]);
});

test('text that touches a tag stays in one word', () => {
  assert.deepEqual(labelLines('<b>Name</b>: x'), [[b('Name:'), n('x')]]);
  assert.deepEqual(labelLines('H<sub>2</sub>O'), [[n('H2O')]]);
});

test('other angle brackets stay as text', () => {
  assert.deepEqual(labelLines('List<String> a < b'), [[n('List<String>'), n('a'), n('<'), n('b')]]);
});

test('plain and empty labels', () => {
  assert.deepEqual(labelLines('one two\\nthree'), [[n('one'), n('two')], [n('three')]]);
  assert.deepEqual(labelLines(''), [[]]);
});

test('markdown labels get markdown marks', () => {
  assert.equal(tagsToMarkdown('<b>Core</b> <i>v2</i><br/>x'), '**Core** *v2*<br/>x');
});
