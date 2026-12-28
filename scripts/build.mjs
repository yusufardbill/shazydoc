// Bundles web/js/app.js and copies self-hosted fonts into web/dist.
import { build, context } from 'esbuild';
import { mkdirSync, copyFileSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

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

// Mermaid has no hook for <b>/<i> in SVG text labels, so its label parser is
// pointed at web/js/mermaid-labels.js. The build fails if a Mermaid upgrade
// changes the line this replaces.
const mermaidLabels = {
  name: 'mermaid-labels',
  setup(b) {
    const from = 'markdown ? markdownToLines(sanitizeBR.replace("<br>", "<br/>"), config) : nonMarkdownToLines(sanitizeBR)';
    const to = 'markdown ? markdownToLines(tagsToMarkdown(sanitizeBR), config) : labelLines(sanitizeBR)';
    const helper = JSON.stringify(resolve('web/js/mermaid-labels.js'));
    let patched = false;
    b.onStart(() => { patched = false; });
    b.onLoad({ filter: /[\\/]mermaid[\\/]dist[\\/].*\.mjs$/ }, ({ path }) => {
      const src = readFileSync(path, 'utf8');
      if (!src.includes(from)) return undefined;
      patched = true;
      return { contents: `import { labelLines, tagsToMarkdown } from ${helper};\n${src.replace(from, to)}`, loader: 'js' };
    });
    b.onEnd(() => (patched ? undefined : { errors: [{ text: 'mermaid-labels: label code not found in mermaid; update scripts/build.mjs' }] }));
  },
};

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
  plugins: [mermaidLabels],
};

if (process.argv.includes('--watch')) {
  const ctx = await context({ ...opts, minify: false });
  await ctx.watch();
} else {
  await build(opts);
}
