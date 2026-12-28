// Account drawer: sign in with a magic link or Google (M2), see and revoke
// devices, sign out, turn cloud sync on or off for this browser (M3),
// shared workspaces and AI access (M4, in teamui.js), and the plan, share
// links and account data (M5, M6, in planui.js), and sites (siteui.js).
// User strings only ever reach the DOM through text nodes.
import { relativeTime, plural } from './notes.js';
import { icon } from './icons.js';
import { setSession, syncStatus, onSyncStatus, turnOnSync, turnOffSync, syncNow, unsentWorkspaceNotes, refreshSyncStatus } from './sync.js';
import { initTeamUI, loadTeamData, workspacesSection, aiSection, signedOut as teamSignedOut } from './teamui.js';
import { initPlanUI, loadPlanData, resetPlanUI, planCard, sharesSection, dataSection, openPricing } from './planui.js';
import { initSiteUI, loadSites, resetSiteUI, sitesSection } from './siteui.js';

// app.js loads this module after the first screen, and these with it.
export { openPricing, isPricingOpen, canShareNote, openShareDialog } from './planui.js';
export { canPublishNote, openPublishDialog } from './siteui.js';

const $ = (sel) => document.querySelector(sel);

let el;
let toast;
let backupNow; // downloads a ZIP backup of this browser's notes
let localCount; // live personal notes in this browser
let openSpace; // switches the app to a space
let openReview; // opens a workspace's AI review in the main view
let config = { accounts: false, google: false, admin_contact: '' };
let me = { user: null };
let sentTo = null; // email a link was just sent to

async function api(method, path, body) {
  const headers = {};
  if (body) headers['Content-Type'] = 'application/json';
  if (me.csrf_token) headers['X-CSRF-Token'] = me.csrf_token;
  const res = await fetch(path, { method, headers, body: body ? JSON.stringify(body) : undefined, credentials: 'same-origin' });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `Request failed (${res.status}).`);
  return data;
}

async function refresh() {
  me = await api('GET', '/api/me');
  renderButton();
  if (isAccountOpen()) render();
  await setSession(me.user && !me.pending ? { email: me.user.email, csrf: me.csrf_token } : null).catch(() => {});
}

function renderButton() {
  // One button top right of the editor on desktop, one in the list header on
  // phones (the editor header is hidden there until a note is open).
  const problem = syncStatus().on && ['error', 'offline'].includes(syncStatus().state);
  for (const btn of document.querySelectorAll('.account-btn')) {
    btn.hidden = !config.accounts;
    btn.classList.toggle('signed-in', !!me.user);
    btn.classList.toggle('sync-problem', problem);
    btn.title = me.user ? `Account: ${me.user.email}` : 'Account';
  }
}

export function isAccountOpen() { return !$('#account-drawer').hidden; }

export function closeAccount() { $('#account-drawer').hidden = true; }

export function openAccount() {
  render();
  $('#account-drawer .drawer-sub').textContent = location.host;
  $('#account-drawer').hidden = false;
  $('#account-drawer').querySelector('input, button.primary, .account-close')?.focus();
  refresh().then(async () => {
    if (me.user && !me.pending) { await Promise.all([loadTeamData(), loadPlanData(), loadSites()]); if (isAccountOpen()) render(); }
  }).catch(() => {});
  refreshSyncStatus();
}

// Reload the session, e.g. after sync found it was signed out elsewhere.
export function refreshAccount() { return refresh().catch(() => {}); }

export function toggleAccount() { if (isAccountOpen()) closeAccount(); else openAccount(); }

function localCard() {
  return el('div', { class: 'acct-card acct-sync' },
    el('div', { class: 'acct-card-head' },
      el('span', { class: 'acct-card-title' }, el('span', { class: 'dot accent' }), 'Local-first (Free)'),
      me.user ? el('span', { class: 'badge' }, 'Active')
        : el('button', { class: 'text-btn', onclick: () => { closeAccount(); openPricing(); } }, 'See plans')),
    el('p', { class: 'acct-text' }, me.user
      ? 'Your notes are stored in this browser only. Cloud sync isn\'t available for this account yet.'
      : 'Your notes are stored in this browser only and never leave this device. Sign in to sync them across your devices.'),
    el('p', { class: 'acct-text muted' }, 'Anyone who uses this browser profile can read these notes. Don\'t keep private notes on a shared computer.'));
}

const MB = 1024 * 1024;
const mb = (bytes) => (bytes < MB / 10 && bytes > 0 ? '0.1' : (bytes / MB).toFixed(1));

function syncCard() {
  const s = syncStatus();
  const card = personalSyncCard(s);
  // Workspace notes sync even when personal sync is off or read-only.
  if ((!s.on || !s.available) && s.workspaces.length && s.error) {
    const retry = el('button', { class: 'btn', onclick: async () => { retry.disabled = true; await syncNow(); render(); } }, 'Sync now');
    card.append(el('p', { class: 'acct-text acct-warn' }, `Workspace notes: ${s.error}`), el('div', { class: 'acct-row' }, retry));
  }
  return card;
}

function personalSyncCard(s) {
  if (s.on && !s.available) {
    // The plan ended: synced notes stay, nothing new is uploaded.
    return el('div', { class: 'acct-card acct-sync' },
      el('div', { class: 'acct-card-head' },
        el('span', { class: 'acct-card-title' }, el('span', { class: 'dot accent' }), 'Cloud sync'),
        el('span', { class: 'badge muted' }, 'Read-only')),
      el('p', { class: 'acct-text' }, 'Your plan doesn\'t include sync now. Your synced notes stay here and in your account, and you can read and export them. New edits stay in this browser until you renew.'),
      el('div', { class: 'acct-row' }, el('button', { class: 'text-btn', onclick: stopSync }, 'Turn off on this browser')));
  }
  if (!s.available) return localCard();
  if (!s.on) {
    const n = localCount();
    // With notes in this browser, ask about the backup before anything
    // downloads; the download then rides on that second click.
    const turnOn = el('button', { class: 'btn primary wide', onclick: () => {
      if (!n) { startSync(turnOn, false); return; }
      const withBackup = el('button', { class: 'btn primary wide', onclick: () => startSync(withBackup, true) }, 'Download backup, then turn on');
      const without = el('button', { class: 'btn wide', onclick: () => startSync(without, false) }, 'Turn on without a backup');
      const ask = el('div', { class: 'acct-form' },
        el('p', { class: 'acct-text' }, `Download a backup (.zip) of the ${plural(n, 'note')} in this browser first? It's a copy for safekeeping; sync works either way.`),
        withBackup, without,
        el('button', { class: 'text-btn', onclick: () => render() }, 'Cancel'));
      turnOn.replaceWith(ask);
      withBackup.focus();
    } }, 'Turn on sync');
    const card = el('div', { class: 'acct-card acct-sync' },
      el('div', { class: 'acct-card-head' },
        el('span', { class: 'acct-card-title' }, el('span', { class: 'dot' }), 'Cloud sync'),
        el('span', { class: 'badge muted' }, 'Off')),
      el('p', { class: 'acct-text' }, n
        ? `Keep your notes in sync across your devices. The ${plural(n, 'note')} in this browser ${n === 1 ? 'is' : 'are'} copied to your account.`
        : 'Keep your notes in sync across your devices. Notes already in your account will download here.'));
    if (s.linkedTo && s.linkedTo !== me.user.email) {
      card.append(el('p', { class: 'acct-text' }, 'This browser was synced with ', el('b', {}, s.linkedTo),
        ' before. Its notes will also be copied into this account.'));
    }
    if (s.limits && s.limits.notes < 1000) {
      card.append(el('p', { class: 'acct-text muted' },
        `Your plan syncs up to ${plural(s.limits.notes, 'note')} or ${Math.round(s.limits.total_bytes / MB)} MB. Notes over that stay in this browser.`));
    }
    card.append(turnOn);
    return card;
  }
  const labels = { idle: 'On', syncing: 'Syncing…', offline: 'Offline', error: 'Problem', off: 'Off' };
  const problem = !!s.error || s.state === 'offline' || s.state === 'error';
  const line = s.state === 'syncing' ? 'Syncing…'
    : s.error ? s.error
      : s.lastSync ? `Last synced ${relativeTime(new Date(s.lastSync).toISOString(), new Date())}.` : 'Waiting to sync.';
  const card = el('div', { class: 'acct-card acct-sync' },
    el('div', { class: 'acct-card-head' },
      el('span', { class: 'acct-card-title' }, el('span', { class: `dot ${problem ? 'accent' : 'ok'}` }), 'Cloud sync'),
      el('span', { class: `badge ${problem ? '' : 'ok'}` }, labels[s.state] || 'On')),
    el('p', { class: `acct-text${s.error ? ' acct-warn' : ''}` }, line));
  if (s.usage && s.limits) {
    const full = s.overLimit > 0 || s.usage.notes >= s.limits.notes || s.usage.bytes >= s.limits.total_bytes;
    card.append(el('p', { class: 'acct-text muted' },
      `${s.usage.notes} of ${s.limits.notes.toLocaleString('en')} notes · ${mb(s.usage.bytes)} MB of ${Math.round(s.limits.total_bytes / MB)} MB`
      + (s.limits.image_bytes ? ` · images ${mb(s.usage.image_bytes || 0)} MB of ${Math.round(s.limits.image_bytes / MB)} MB` : '')));
    if (full) {
      card.append(el('p', { class: 'acct-text acct-warn' },
        s.overLimit
          ? `${plural(s.overLimit, 'note')} ${s.overLimit === 1 ? 'is' : 'are'} kept only in this browser: your plan's sync limit is reached. Synced notes stay safe and you can still edit or delete them. Upgrade or make room, then press Sync now.`
          : 'Your plan\'s sync limit is reached. Synced notes stay safe and you can still edit or delete them; new notes stay in this browser until you upgrade or make room.'));
    }
  }
  const now = el('button', { class: 'btn', onclick: async () => { now.disabled = true; await syncNow(); render(); } }, 'Sync now');
  card.append(el('div', { class: 'acct-row' }, now,
    el('button', { class: 'text-btn', onclick: stopSync }, 'Turn off on this browser')));
  return card;
}

async function startSync(btn, backup) {
  btn.disabled = true;
  // The backup comes first, while the click still counts as the user's action
  // (browsers may block a later download). If it fails, sync stays off.
  const backedUp = backup && localCount() > 0;
  try {
    if (backedUp) await backupNow();
    await turnOnSync();
    toast(backedUp ? 'Backup downloaded. Cloud sync is on.' : 'Cloud sync is on.', 4000);
  } catch (err) {
    toast(err.message, 6000);
  }
  render();
}

async function stopSync() {
  if (!confirm('Turn off cloud sync on this browser? Your notes stay here and in your account.')) return;
  await turnOffSync();
  toast('Cloud sync is off on this browser.');
  render();
}

let formTouched = false; // something was typed or picked since the last full redraw

function render() {
  formTouched = false;
  const body = $('#account-body');
  body.replaceChildren(...(me.user ? (me.pending ? pendingView() : signedInView()) : signedOutView()).filter(Boolean));
}

function signedOutView() {
  if (sentTo) {
    return [localCard(), el('div', { class: 'acct-section' },
      el('p', { class: 'acct-strong' }, 'Check your inbox'),
      el('p', { class: 'acct-text' }, 'We sent a sign-in link to ', el('b', {}, sentTo), '. It works once and expires in 15 minutes.'),
      el('button', { class: 'text-btn', onclick: () => { sentTo = null; render(); } }, 'Use a different email'))];
  }
  const input = el('input', { class: 'field', type: 'email', name: 'email', placeholder: 'you@example.com', autocomplete: 'email', required: true, 'aria-label': 'Email address' });
  const submit = el('button', { class: 'btn primary', type: 'submit' }, 'Email me a sign-in link');
  const form = el('form', { class: 'acct-form', novalidate: true, onsubmit: async (e) => {
    e.preventDefault();
    const email = input.value.trim();
    if (!email) { input.focus(); return; }
    submit.disabled = true;
    try {
      await api('POST', '/api/auth/magic-link', { email });
      sentTo = email;
      render();
    } catch (err) {
      toast(err.message, 5000);
      submit.disabled = false;
    }
  } }, input, submit);
  const section = el('div', { class: 'acct-section' },
    el('p', { class: 'acct-strong' }, 'Sign in'),
    el('p', { class: 'acct-text' }, 'Sign in to manage your devices. No password needed.'),
    form);
  if (config.google) {
    section.append(el('div', { class: 'acct-or' }, 'or'),
      el('a', { class: 'btn wide', href: '/auth/google/start' }, 'Continue with Google'));
  }
  section.append(el('p', { class: 'acct-text acct-legal' }, 'By signing in, you agree to the ',
    el('a', { href: '/terms', target: '_blank', rel: 'noopener' }, 'Terms'), ' and ',
    el('a', { href: '/privacy', target: '_blank', rel: 'noopener' }, 'Privacy Policy'), '.'));
  return [localCard(), section];
}

function deviceRow(d, { current }) {
  const revoke = el('button', { class: 'text-btn danger', onclick: () => revokeDevice(d, revoke) }, current ? 'Sign out' : 'Remove');
  return el('li', { class: 'device' },
    el('div', { class: 'device-main' },
      el('span', { class: 'device-name' }, d.name),
      el('span', { class: 'device-meta' }, current ? 'This device' : `Active ${relativeTime(d.last_seen_at, new Date())}`)),
    revoke);
}

function devicesList() {
  return el('ul', { class: 'devices' }, me.devices.map((d) => deviceRow(d, { current: d.id === me.device_id })));
}

function signedInView() {
  return [
    el('div', { class: 'acct-section' },
      el('p', { class: 'acct-label' }, 'Signed in as'),
      el('p', { class: 'acct-strong acct-email' }, me.user.email)),
    el('div', { class: 'acct-section' },
      el('p', { class: 'acct-label' }, `Devices · ${me.devices.length} of ${me.max_devices}`),
      devicesList(),
      el('p', { class: 'acct-text muted' }, 'Removing a device signs it out right away.')),
    planCard(),
    syncCard(),
    sharesSection(),
    sitesSection(),
    workspacesSection(),
    aiSection(),
    dataSection(),
    el('div', { class: 'acct-foot' }, el('button', { class: 'btn', onclick: signOut }, 'Sign out')),
  ];
}

function pendingView() {
  return [
    el('div', { class: 'acct-section' },
      el('p', { class: 'acct-strong' }, 'Device limit reached'),
      el('p', { class: 'acct-text' }, me.max_devices === 1
        ? `${me.user.email} is signed in on another device, and your plan includes 1. Remove it to sign in on this browser, or upgrade for up to 3.`
        : `${me.user.email} is signed in on ${me.max_devices} devices, the maximum. Remove one to sign in on this browser.`),
      devicesList()),
    el('div', { class: 'acct-foot' }, el('button', { class: 'text-btn', onclick: signOut }, 'Cancel sign-in')),
  ];
}

async function revokeDevice(d, btn) {
  btn.disabled = true;
  try {
    if (d.id === me.device_id && !(await okToSignOut())) { btn.disabled = false; return; }
    await api('DELETE', `/api/devices/${encodeURIComponent(d.id)}`);
    if (d.id === me.device_id) {
      me = { user: null };
      await setSession(null);
      await teamSignedOut();
      toast('Signed out.');
    } else if (me.pending) {
      await api('POST', '/api/devices/activate');
      toast(`Removed ${d.name}. You're signed in on this browser.`);
    } else {
      toast(`Removed ${d.name}.`);
    }
    await refresh();
    render();
  } catch (err) {
    toast(err.message, 5000);
    btn.disabled = false;
  }
}

// Signing out deletes the cached workspace notes, so ask first when some of
// their changes couldn't be sent.
async function okToSignOut() {
  const notes = await unsentWorkspaceNotes();
  if (!notes.length) return true;
  const names = notes.slice(0, 3).map((n) => `"${n.title || 'Untitled'}"`).join(', ') + (notes.length > 3 ? ` and ${notes.length - 3} more` : '');
  const why = syncStatus().error;
  return confirm(`${plural(notes.length, 'workspace note')} ${notes.length === 1 ? 'has' : 'have'} changes that didn't sync: ${names}.${why ? `\n\n${why}` : ''}\n\nSigning out deletes these changes. To keep them, press Cancel and export or copy the notes first. Sign out anyway?`);
}

async function signOut() {
  try {
    if (!(await okToSignOut())) return;
    await api('POST', '/api/auth/logout');
    me = { user: null };
    await setSession(null);
    await teamSignedOut();
    resetPlanUI();
    resetSiteUI();
    sentTo = null;
    renderButton();
    render();
    toast('Signed out. Your personal notes stay in this browser, sync is paused, and workspace notes were removed from it.');
  } catch (err) {
    toast(err.message, 5000);
  }
}

// After a sign-in redirect the server adds ?account=<result>.
const RESULTS = {
  'signed-in': null,
  // The OAuth consent page sends a signed-out browser here to sign in.
  'sign-in': null,
  cancelled: 'Google sign-in was cancelled.',
  error: 'Sign-in didn\'t work. Please try again.',
  'google-conflict': 'This email is already linked to a different Google account. Use a sign-in link instead.',
};

export async function initAccount(helpers) {
  ({ el, toast, backupNow, localCount, openSpace, openReview } = helpers);
  const { getNote, flush, openGuide } = helpers;
  const rerender = () => { if (isAccountOpen() && me.user && !me.pending) render(); };
  initTeamUI({ el, toast, api, openSpace, openReview: (id) => openReview(id), closeDrawer: closeAccount, email: () => me.user?.email, rerender });
  initSiteUI({ el, toast, api, rerender, closeDrawer: closeAccount, getNote, flush, openGuide });
  initPlanUI({
    el, toast, api, rerender, closeDrawer: closeAccount, email: () => me.user?.email, config: () => config,
    signedOut: async () => {
      me = { user: null };
      resetSiteUI();
      await setSession(null);
      await teamSignedOut();
      renderButton();
      render();
    },
  });
  // Sync status changes after every sync run. Redraw only the sync card, so
  // a half-filled form in the panel (a new AI token, an invite) keeps what
  // was typed; the whole panel redraws only when the workspace list changes
  // and nothing in it has been typed into.
  let wsKey = '';
  onSyncStatus((s) => {
    renderButton();
    const key = JSON.stringify([s.workspaces.map((w) => [w.id, w.name, w.role, !!w.read_only, w.members]), s.invites.length, s.canCreate]);
    const wsChanged = key !== wsKey;
    wsKey = key;
    if (!isAccountOpen() || !me.user || me.pending) return;
    const card = $('#account-body .acct-sync');
    if ((wsChanged && !formTouched) || !card) { render(); return; }
    if (!card.contains(document.activeElement)) card.replaceWith(syncCard());
  });
  $('#account-drawer').addEventListener('input', () => { formTouched = true; });
  $('#account-drawer').addEventListener('change', () => { formTouched = true; });
  $('#account-drawer .account-close').replaceChildren(icon('close'));
  const params = new URLSearchParams(location.search);
  const result = params.get('account');
  if (result) {
    params.delete('account');
    const qs = params.toString();
    history.replaceState(null, '', location.pathname + (qs ? `?${qs}` : '') + location.hash);
  }
  try {
    config = await api('GET', '/api/config');
  } catch {
    config = { accounts: false, google: false, admin_contact: '' }; // static hosting or older server
  }
  if (!config.accounts) { renderButton(); return; }
  try {
    await refresh();
  } catch {
    return;
  }
  if (me.user && !me.pending) { loadPlanData().catch(() => {}); loadSites(); }
  if (result && result in RESULTS) {
    if (result === 'sign-in') {
      openAccount();
    } else if (result === 'signed-in') {
      toast(me.pending ? 'Signed in, but you\'re at the device limit.' : `Signed in as ${me.user?.email}.`, 4000);
      openAccount();
    } else {
      toast(RESULTS[result], 5000);
      openAccount();
    }
  }
}
