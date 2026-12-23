// AI review in the main view (Phase 2). Like Trash: the list column shows the
// open workspace's proposals and mismatch reports, the pane shows the selected
// one with its changes and the Accept / Reject buttons. The server checks
// that the account is an owner or editor; the sidebar only offers the view to
// them. 'personal' is the account's own queue, filled by Propose only tokens
// (new notes too). Counts and reloads come live over /api/events (sync.js).
import { plural, relativeTime } from './notes.js';
import { lineDiff, compact, revealHidden } from './diff.js';
import { request, syncNow, onReviewChange } from './sync.js';

// el, toast, rerender() redraws list + pane, openNote(noteId) opens a note
// of the open workspace.
let ctx;
const rv = { ws: null, open: null, done: null, selected: null, error: null };

export function initReview(c) {
  ctx = c;
  // A new proposal or report, or someone else's decision: reload.
  onReviewChange((wsId) => {
    if (rv.ws && (!wsId || wsId === rv.ws)) load();
  });
}

// Show a workspace's queue (the sidebar's AI review).
export function enterReview(wsId) {
  if (rv.ws !== wsId) Object.assign(rv, { ws: wsId, open: null, done: null, selected: null, error: null });
  load();
}

export function leaveReview() {
  Object.assign(rv, { ws: null, open: null, done: null, selected: null, error: null });
}

export function selectReview(id) {
  rv.selected = id;
  ctx.rerender();
}

const all = () => [...(rv.open || []), ...(rv.done || [])];
const isOpen = (p) => (rv.open || []).includes(p);
const personal = () => rv.ws === 'personal';
const base = () => (personal() ? '/api/mcp/review' : `/api/review/${encodeURIComponent(rv.ws)}`);
// Who sent it: a workspace member's token, or one of the account's own tokens or apps.
const via = (p) => (personal() ? `AI agent via ${p.author ? `“${p.author}”` : 'a removed token'}` : `AI agent with ${p.author || 'a removed member'}'s token`);
const hint = () => (personal()
  ? 'AI agents can only suggest. Nothing changes until you accept.'
  : 'AI agents can only suggest. Nothing changes until an owner or editor accepts.');

async function load(withDone = rv.done != null) {
  const id = rv.ws;
  if (!id) return;
  try {
    const open = (await request('GET', `${base()}?status=open`)).proposals || [];
    const done = withDone ? (await request('GET', `${base()}?status=done`)).proposals || [] : null;
    if (rv.ws !== id) return;
    Object.assign(rv, { open, done, error: null });
    if (!all().some((p) => p.id === rv.selected)) rv.selected = open[0]?.id ?? null;
  } catch (err) {
    if (rv.ws !== id) return;
    rv.error = err.message;
  }
  ctx.rerender();
}

const kindName = (p) => ({ update: 'Proposed edit', create: 'New note' }[p.kind] || 'Mismatch report');

function item(p, now) {
  const { el } = ctx;
  const handled = !isOpen(p);
  return el('div', {
    class: `note review-item${p.id === rv.selected ? ' active' : ''}${handled ? ' handled' : ''}`, role: 'option', tabindex: '0',
    'aria-selected': String(p.id === rv.selected), dataset: { review: p.id },
  },
  el('div', { class: 'note-title' }, el('span', {}, p.note_title || 'Untitled')),
  el('div', { class: 'note-snippet' }, p.message || via(p)),
  el('div', { class: 'note-foot' }, el('span', { class: 'note-tag' }, handled ? `${kindName(p)} · ${p.status}` : kindName(p)),
    el('span', { class: 'note-time' }, relativeTime(p.created_at, now))));
}

// The list column.
export function renderReviewList(box, title) {
  const { el } = ctx;
  title.append(el('span', {}, 'AI review'));
  if (rv.error) {
    box.append(el('div', { class: 'list-empty' }, rv.error));
    return;
  }
  if (!rv.open) {
    box.append(el('div', { class: 'list-empty' }, 'Loading…'));
    return;
  }
  const now = new Date();
  if (!rv.open.length) box.append(el('div', { class: 'list-empty' }, 'Nothing waiting for review.'));
  for (const p of rv.open) box.append(item(p, now));
  if (rv.done == null) {
    box.append(el('button', { class: 'text-btn starter-btn', onclick: () => load(true) }, 'Show recently handled'));
  } else {
    box.append(el('div', { class: 'list-subhead' }, rv.done.length ? 'Recently handled' : 'Nothing handled recently.'));
    for (const p of rv.done) box.append(item(p, now));
  }
}

function diffView(before, after) {
  const { el } = ctx;
  const lines = compact(lineDiff(before, after));
  return el('pre', { class: 'diff', 'aria-label': 'Changes' }, lines.map((d) => {
    if (d.op === '…') return el('div', { class: 'diff-gap' }, `… ${plural(d.count, 'unchanged line')}`);
    const cls = d.op === '+' ? 'diff-add' : d.op === '-' ? 'diff-del' : 'diff-ctx';
    return el('div', { class: cls }, el('span', { class: 'diff-op', 'aria-hidden': 'true' }, d.op === ' ' ? ' ' : d.op),
      revealHidden(d.text).map((p) => (p.hidden ? el('span', { class: 'hidden-char', title: 'Hidden character' }, p.hidden) : p.text)));
  }));
}

async function decide(btn, p, action, done, body) {
  btn.disabled = true;
  try {
    await request('POST', `${base()}/${encodeURIComponent(p.id)}/${action}`, body);
    ctx.toast(done);
    if (action === 'accept') await syncNow();
    await load();
  } catch (err) {
    ctx.toast(err.message, 5000);
    btn.disabled = false;
  }
}

function detail(p) {
  const { el } = ctx;
  const handled = !isOpen(p);
  const create = p.kind === 'create';
  const update = p.kind === 'update' || create; // both are accepted or rejected
  const stale = p.kind === 'update' && p.note_version !== p.base_version;
  const box = el('div', { class: 'proposal review-detail' },
    el('h2', { class: 'review-title' }, `${kindName(p)}: ${p.note_title || 'Untitled'}`),
    el('p', { class: 'device-meta' }, via(p)
      + `${p.lens ? ` · ${p.lens} lens` : ''} · ${relativeTime(p.created_at, new Date())}`
      + (handled ? ` · ${p.status}${p.decided_by && !personal() ? ` by ${p.decided_by}` : ''}` : '')));
  if (p.message) box.append(el('p', { class: 'acct-text proposal-msg' }, p.message));
  if (stale && !handled) box.append(el('p', { class: 'acct-text acct-warn' }, `The note changed since (v${p.base_version} → v${p.note_version}), so this edit can't be accepted. Reject it and ask for a new one.`));
  if (p.findings?.length) {
    box.append(el('p', { class: 'acct-text acct-warn' }, `The scanner flagged ${plural(p.findings.length, 'item')} in this edit. Check them in the changes below.`),
      el('ul', { class: 'pack-finding-list' }, p.findings.slice(0, 20).map((f) => el('li', {}, `Line ${f.line}: ${f.label} (${f.excerpt})`))));
  }
  if (update && !handled) box.append(diffView(create ? '' : p.base_content_md, p.content_md));

  const row = el('div', { class: 'review-actions' });
  if (!handled) {
    const reject = el('button', { class: 'text-btn danger', onclick: () => decide(reject, p, 'reject', update ? 'Proposal rejected.' : 'Report dismissed.') }, update ? 'Reject' : 'Dismiss');
    if (!update) {
      const resolve = el('button', { class: 'btn small', onclick: () => decide(resolve, p, 'resolve', 'Marked resolved.') }, 'Resolved');
      row.append(resolve, reject);
    } else if (stale) {
      row.append(reject);
    } else {
      const ack = el('input', { type: 'checkbox' });
      const accept = el('button', { class: 'btn small primary', disabled: p.findings?.length > 0, onclick: () => decide(accept, p, 'accept', create ? 'Note created.' : 'Edit accepted and saved.', { acknowledge_findings: ack.checked }) }, 'Accept');
      ack.addEventListener('change', () => { accept.disabled = !ack.checked; });
      if (p.findings?.length) box.append(el('label', { class: 'pack-toggle' }, ack, 'I reviewed the flagged items'));
      row.append(accept, reject);
    }
  }
  // A new note exists only once it's accepted.
  if (!create || p.status === 'accepted') row.append(el('button', { class: 'text-btn', onclick: () => ctx.openNote(p.note_id) }, 'Open note'));
  box.append(row);
  return box;
}

// The editor pane.
export function renderReviewPane(host) {
  const { el } = ctx;
  const p = all().find((x) => x.id === rv.selected);
  host.replaceChildren(p
    ? detail(p)
    : el('div', { class: 'review-empty' },
      el('p', { class: 'empty-title' }, rv.open ? 'Nothing waiting for review.' : 'Loading…'),
      el('p', { class: 'empty-hint' }, hint())));
  if (p) host.append(el('p', { class: 'empty-hint review-hint' }, `${hint()} Hidden characters show as U+ codes in the changes.`));
}
