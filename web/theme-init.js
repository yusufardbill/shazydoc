// Runs before first paint so the stored theme never flashes.
try {
  const t = localStorage.getItem('shazydoc.theme');
  if (t === 'dark' || t === 'light') document.documentElement.dataset.theme = t;
} catch (_) { /* storage blocked */ }
