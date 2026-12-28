import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

// Everything app.js pulls in with a plain import is downloaded before the
// notes show, which phones feel. These load after the first screen, through
// import() in app.js; a plain import anywhere on the way brings them back.
const LATER = ['dompurify', 'markdown-it', 'fflate', 'mermaid', './exports.js', './exporter.js', './templates.js', './starter.js', './packui.js', './account.js', './planui.js', './siteui.js', './teamui.js'];

test('the first load leaves out what the first screen does not need', () => {
  const from = new Map(); // module -> who imports it
  const walk = (file) => {
    const src = readFileSync(new URL(file, import.meta.url), 'utf8');
    for (const [, name] of src.matchAll(/^(?:import|export)\s(?:[^'"]*?\sfrom\s)?['"]([^'"]+)['"]/gm)) {
      if (from.has(name)) continue;
      from.set(name, file);
      if (name.startsWith('./') && name.endsWith('.js')) walk(name);
    }
  };
  walk('./app.js');
  assert.ok(from.has('./editor.js') && from.has('@codemirror/view'), 'the walk follows imports');
  for (const name of LATER) assert.ok(!from.has(name), `${name} is imported by ${from.get(name)}`);
});
