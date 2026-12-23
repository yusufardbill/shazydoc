// Bundles web/js/app.js and copies self-hosted fonts into web/dist.
import { build, context } from 'esbuild';
import { mkdirSync, copyFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const out = 'web/dist';
rmSync(out, { recursive: true, force: true });
mkdirSync(join(out, 'fonts'), { recursive: true });
// Keep web/dist non-empty so go:embed works even before the bundle lands.
writeFileSync(join(out, '.gitkeep'), '');

const fonts = {
  '@fontsource-variable/inter': ['inter-latin-wght-normal.woff2', 'inter-latin-ext-wght-normal.woff2'],
  '@fontsource-variable/newsreader': ['newsreader-latin-wght-normal.woff2', 'newsreader-latin-ext-wght-normal.woff2', 'newsreader-latin-wght-italic.woff2'],
  '@fontsource-variable/jetbrains-mono': ['jetbrains-mono-latin-wght-normal.woff2'],
};
for (const [pkg, files] of Object.entries(fonts)) {
  for (const f of files) copyFileSync(join('node_modules', pkg, 'files', f), join(out, 'fonts', f));
}

const opts = {
  entryPoints: ['web/js/app.js', 'web/js/mermaid-frame.js', 'web/js/share.js'],
  bundle: true,
  format: 'esm',
  target: ['es2020'],
  minify: true,
  sourcemap: false,
  legalComments: 'none',
  // Splitting lets mermaid (large) load as separate chunks, only when a note
  // has a ```mermaid block.
  splitting: true,
  outdir: out,
  entryNames: '[name]',
  chunkNames: 'chunks/[name]-[hash]',
  logLevel: 'info',
  // Built-in templates and the starter notes (shared/templates, shared/starter) are bundled as text.
  loader: { '.md': 'text' },
};

if (process.argv.includes('--watch')) {
  const ctx = await context({ ...opts, minify: false });
  await ctx.watch();
} else {
  await build(opts);
}
