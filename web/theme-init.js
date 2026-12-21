// Runs before first paint so the stored theme never flashes.
try {
  const t = localStorage.getItem('shazydoc.theme');
  if (t === 'dark' || t === 'light') {
    document.documentElement.dataset.theme = t;
    document.querySelector('meta[name="color-scheme"]')?.setAttribute('content', t);
  }
} catch (_) { /* storage blocked */ }
