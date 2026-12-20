// Account drawer (M2): sign in with a magic link or Google, see and revoke
// devices, sign out. Notes stay local; sync comes in M3.
// User strings only ever reach the DOM through text nodes.
import { relativeTime } from './notes.js';
import { icon } from './icons.js';

const $ = (sel) => document.querySelector(sel);

let el;
let toast;
let config = { accounts: false, google: false };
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
}

function renderButton() {
  const btn = $('#account-btn');
  btn.hidden = !config.accounts;
  btn.classList.toggle('signed-in', !!me.user);
  btn.title = me.user ? `Account: ${me.user.email}` : 'Account';
}

export function isAccountOpen() { return !$('#account-drawer').hidden; }

export function closeAccount() { $('#account-drawer').hidden = true; }

export function openAccount() {
  render();
  $('#account-drawer').hidden = false;
  $('#account-drawer').querySelector('input, button.primary, .account-close')?.focus();
  refresh().catch(() => {});
}

export function toggleAccount() { if (isAccountOpen()) closeAccount(); else openAccount(); }

function localCard() {
  return el('div', { class: 'acct-card' },
    el('div', { class: 'acct-card-head' },
      el('span', { class: 'acct-card-title' }, el('span', { class: 'dot accent' }), 'Local-first (Free)'),
      el('span', { class: 'badge' }, 'Active')),
    el('p', { class: 'acct-text' }, 'Your notes are stored in this browser only and never leave this device. Cloud sync is coming in a later update.'));
}

function render() {
  const body = $('#account-body');
  body.replaceChildren(...(me.user ? (me.pending ? pendingView() : signedInView()) : signedOutView()));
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
    localCard(),
    el('div', { class: 'acct-foot' }, el('button', { class: 'btn', onclick: signOut }, 'Sign out')),
  ];
}

function pendingView() {
  return [
    el('div', { class: 'acct-section' },
      el('p', { class: 'acct-strong' }, 'Device limit reached'),
      el('p', { class: 'acct-text' }, `${me.user.email} is signed in on ${me.max_devices} devices, the maximum. Remove one to sign in on this browser.`),
      devicesList()),
    el('div', { class: 'acct-foot' }, el('button', { class: 'text-btn', onclick: signOut }, 'Cancel sign-in')),
  ];
}

async function revokeDevice(d, btn) {
  btn.disabled = true;
  try {
    await api('DELETE', `/api/devices/${encodeURIComponent(d.id)}`);
    if (d.id === me.device_id) {
      me = { user: null };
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

async function signOut() {
  try {
    await api('POST', '/api/auth/logout');
    me = { user: null };
    sentTo = null;
    renderButton();
    render();
    toast('Signed out. Your notes stay in this browser.');
  } catch (err) {
    toast(err.message, 5000);
  }
}

// After a sign-in redirect the server adds ?account=<result>.
const RESULTS = {
  'signed-in': null,
  cancelled: 'Google sign-in was cancelled.',
  error: 'Sign-in didn\'t work. Please try again.',
  'google-conflict': 'This email is already linked to a different Google account. Use a sign-in link instead.',
};

export async function initAccount(helpers) {
  ({ el, toast } = helpers);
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
    config = { accounts: false, google: false }; // static hosting or older server
  }
  if (!config.accounts) { renderButton(); return; }
  try {
    await refresh();
  } catch {
    return;
  }
  if (result && result in RESULTS) {
    if (result === 'signed-in') {
      toast(me.pending ? 'Signed in, but you\'re at the device limit.' : `Signed in as ${me.user?.email}.`, 4000);
      openAccount();
    } else {
      toast(RESULTS[result], 5000);
      openAccount();
    }
  }
}
