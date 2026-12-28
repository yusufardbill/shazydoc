// Runs before first paint so the stored theme never flashes.
try {
  const t = localStorage.getItem('shazydoc.theme');
  if (t === 'dark' || t === 'light') {
    document.documentElement.dataset.theme = t;
    document.querySelector('meta[name="color-scheme"]')?.setAttribute('content', t);
  }
  // Nobody has used the app here yet: app.css shows the start page's intro
  // right away instead of after app.js, which then takes over (startIntro).
  if (!localStorage.getItem('shazydoc.introSeen')) document.documentElement.classList.add('first-visit');
} catch (_) { /* storage blocked */ }
