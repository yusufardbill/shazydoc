// Plans (M5) and share links (M6) in the app: the pricing dialog, the plan
// card and shared links in the Account drawer, the "Share link" dialog, and
// the account's export and delete. The server enforces every rule; this only
// offers what the plan allows. There is no checkout yet: an admin sets plans.
// User strings only ever reach the DOM through text nodes.
import { syncStatus, syncNow } from './sync.js';

let ctx = null; // { el, toast, api, rerender, config, email, signedOut, closeDrawer }
let plan = null; // /api/billing/plan, once loaded
let shares = null; // { links, can_share, max_links }

// Prices are placeholders until they're set (docs/product/roadmap.md §4).
// null shows "Price coming soon".
export const PRICES = {
  free: 'Rp0 forever',
  pro_individual: null,
  pro_team: null,
};

const TIERS = [
  { id: 'free', name: 'Free', who: 'Local-first, for everyone',
    features: ['Unlimited notes in this browser', 'Nested #tags, local search and export', 'All note templates', 'Cloud sync: 50 notes or 1 MB, 1 device', 'Synced images: 10 MB', 'AI access (MCP): 1 token, 100 calls a day'] },
  { id: 'pro_individual', name: 'Pro Individual', who: '1 person',
    features: ['Everything in Free', 'Cloud sync: 20,000 notes, 200 MB, 3 devices', 'Synced images: 500 MB', 'Public share links', 'Publish articles to your own site', 'AI access (MCP) without a daily cap'] },
  { id: 'pro_team', name: 'Pro Team', who: 'Up to 10 people',
    features: ['Everything in Pro Individual', 'Shared workspaces', 'Owner, Editor and Viewer roles', 'Activity log'] },
  { id: 'enterprise', name: 'Enterprise', who: 'More than 10 people or special needs',
    features: ['Everything in Pro Team', 'Custom limits', 'Priority support', 'Self-hosting, SLA or custom integrations'] },
];

const PLAN_NAMES = { free: 'Free', pro_individual: 'Pro Individual', pro_team: 'Pro Team', enterprise: 'Enterprise' };
const fmtDate = (d) => new Date(d).toLocaleDateString(undefined, { dateStyle: 'medium' });

export function initPlanUI(c) { ctx = c; }

// Called when the drawer opens or the account changes.
export async function loadPlanData() {
  try { plan = await ctx.api('GET', '/api/billing/plan'); } catch { plan = null; }
  try { shares = await ctx.api('GET', '/api/shares'); } catch { shares = null; }
}

export function resetPlanUI() { plan = null; shares = null; }

export const currentPlan = () => plan;

async function act(btn, fn, done) {
  if (btn) btn.disabled = true;
  try {
    await fn();
    if (done) ctx.toast(done);
  } catch (err) {
    ctx.toast(err.message, 5000);
  }
  if (btn) btn.disabled = false;
  ctx.rerender();
}

function copyButton(text) {
  return ctx.el('button', { class: 'btn small', type: 'button', onclick: async () => {
    try {
      await navigator.clipboard.writeText(text);
      ctx.toast('Copied.');
    } catch {
      ctx.toast('Copy didn\'t work. Select the link and copy it.');
    }
  } }, 'Copy');
}

function contactLink(label, cls = 'btn wide') {
  const url = ctx.config().admin_contact;
  if (!url) return null;
  return ctx.el('a', { class: cls, href: url, target: '_blank', rel: 'noopener noreferrer' }, label);
}

// ---------- pricing dialog ----------

let overlay = null;

function closePricing() {
  if (overlay) overlay.hidden = true;
}

export function openPricing() {
  const { el } = ctx;
  if (!overlay) {
    overlay = el('div', { class: 'overlay', id: 'pricing-dialog' });
    overlay.addEventListener('click', (e) => { if (e.target === overlay) closePricing(); });
    overlay.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.stopPropagation(); closePricing(); } });
    document.body.append(overlay);
  }
  const mine = plan?.plan || 'free';
  const cards = TIERS.map((t) => {
    const current = t.id === mine;
    let action;
    if (t.id === 'enterprise') {
      action = contactLink('Chat with Admin') || el('button', { class: 'btn wide', disabled: true, title: 'The admin contact isn\'t set up yet' }, 'Chat with Admin');
    } else if (t.id === 'free') {
      action = null;
    } else if (!current) {
      action = el('button', { class: 'btn wide', disabled: true, title: 'Online checkout isn\'t open yet' }, 'Coming soon');
    }
    const price = t.id === 'enterprise' ? 'Custom' : (PRICES[t.id] || 'Price coming soon');
    return el('div', { class: `tier${current ? ' current' : ''}` },
      el('div', { class: 'acct-card-head' },
        el('span', { class: 'tier-name' }, t.name),
        current ? el('span', { class: 'badge' }, 'Current plan') : null),
      el('p', { class: 'tier-price' }, price),
      el('p', { class: 'acct-text muted' }, t.who),
      el('ul', { class: 'tier-features' }, t.features.map((f) => el('li', {}, f))),
      action);
  });
  const contact = contactLink('chat with the admin', 'link-btn');
  overlay.replaceChildren(el('div', { class: 'dialog pricing', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'pricing-title' },
    el('h2', { id: 'pricing-title' }, 'Plans'),
    el('p', { class: 'dialog-text muted' }, 'Free stays free and fully local. Paid plans add sync, sharing and teams.'),
    el('div', { class: 'tiers' }, cards),
    el('p', { class: 'dialog-text muted' }, 'Online checkout isn\'t open yet.', contact ? ' To get a paid plan now, ' : '', contact, contact ? '.' : ''),
    el('div', { class: 'dialog-foot' }, el('button', { class: 'text-btn', onclick: closePricing }, 'Close'))));
  overlay.hidden = false;
  overlay.querySelector('.text-btn').focus();
}

export const isPricingOpen = () => overlay && !overlay.hidden;

// ---------- drawer: plan card ----------

export function planCard() {
  const { el } = ctx;
  if (!plan) return null;
  const name = PLAN_NAMES[plan.plan] || plan.plan;
  let line;
  if (plan.source === 'subscription' && plan.ends_at) line = `Active until ${fmtDate(plan.ends_at)}.`;
  else if (plan.source === 'allowlist') line = 'Included on this server.';
  else if (plan.last_ended) line = `Your plan ended on ${fmtDate(plan.last_ended)}. Your synced notes stay readable and you can export them. Renew to sync and edit them again.`;
  else line = 'Your notes stay in this browser. Upgrade for sync, share links and teams.';
  return el('div', { class: 'acct-card' },
    el('div', { class: 'acct-card-head' },
      el('span', { class: 'acct-card-title' }, el('span', { class: `dot ${plan.plan === 'free' ? '' : 'ok'}` }), `Plan: ${name}`),
      el('button', { class: 'text-btn', onclick: () => { ctx.closeDrawer(); openPricing(); } }, 'See plans')),
    el('p', { class: `acct-text${plan.last_ended && plan.plan === 'free' ? ' acct-warn' : ''}` }, line));
}

// ---------- drawer: shared links ----------

export function sharesSection() {
  const { el } = ctx;
  if (!shares || (!shares.links.length && !shares.can_share)) return null;
  const box = el('div', { class: 'acct-section' }, el('p', { class: 'acct-label' }, `Shared links · ${shares.links.length}`));
  if (!shares.can_share && shares.links.length) {
    box.append(el('p', { class: 'acct-text acct-warn' }, 'Your plan doesn\'t include share links now, so these links are paused. They work again when you renew.'));
  }
  if (!shares.links.length) {
    box.append(el('p', { class: 'acct-text muted' }, 'Share a synced note with anyone who has the link: open the note\'s menu and choose Share link.'));
    return box;
  }
  box.append(el('ul', { class: 'devices' }, shares.links.map((l) => {
    const stop = el('button', { class: 'text-btn danger', onclick: () => stopSharing(l, stop) }, 'Stop');
    return el('li', { class: 'device' },
      el('div', { class: 'device-main' },
        el('a', { class: 'device-name', href: l.url, target: '_blank', rel: 'noopener noreferrer' }, l.title || 'Untitled'),
        el('span', { class: 'device-meta' }, l.live ? `Shared ${fmtDate(l.created_at)}` : 'Paused: the note is in Trash or deleted')),
      stop);
  })));
  return box;
}

function stopSharing(l, btn) {
  if (!confirm(`Stop sharing "${l.title || 'Untitled'}"? The link stops working right away.`)) return;
  act(btn, async () => {
    await ctx.api('DELETE', `/api/shares/${encodeURIComponent(l.slug)}`);
    shares = await ctx.api('GET', '/api/shares');
  }, 'Link stopped.');
}

// ---------- share dialog (from the note menu) ----------

// A note can be shared once sync is on: a personal note when the plan has
// sharing, a workspace note when the workspace lets this member share
// (the owner decides: owners only, or owners and editors).
export function canShareNote(n) {
  const s = syncStatus();
  if (!n || n.is_trashed || !s.signedIn) return false;
  // Workspace notes go by the workspace's plan and its "Who can share links"
  // setting, not by the member's own plan or personal sync.
  if (n.workspace_id) return !!s.workspaces.find((w) => w.id === n.workspace_id)?.can_share;
  return s.on && s.available && !!plan?.features?.share;
}

let shareOverlay = null;

function closeShare() { if (shareOverlay) shareOverlay.hidden = true; }

export async function openShareDialog(n) {
  const { el } = ctx;
  if (!shareOverlay) {
    shareOverlay = el('div', { class: 'overlay', id: 'share-dialog' });
    shareOverlay.addEventListener('click', (e) => { if (e.target === shareOverlay) closeShare(); });
    shareOverlay.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.stopPropagation(); closeShare(); } });
    document.body.append(shareOverlay);
  }
  const draw = (...body) => {
    shareOverlay.replaceChildren(el('div', { class: 'dialog', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'share-title' },
      el('h2', { id: 'share-title' }, 'Share link'), ...body,
      el('div', { class: 'dialog-foot' }, el('button', { class: 'text-btn', onclick: closeShare }, 'Close'))));
    shareOverlay.hidden = false;
  };
  const ws = n.workspace_id || '';
  const listPath = ws ? `/api/shares?workspace_id=${encodeURIComponent(ws)}` : '/api/shares';
  const refresh = async () => { if (!ws) shares = await ctx.api('GET', '/api/shares').catch(() => shares); };
  let link;
  if (ws) {
    draw(el('p', { class: 'dialog-text' }, 'Loading…'));
    try {
      link = (await ctx.api('GET', listPath)).links.find((l) => l.note_id === n.id);
    } catch (err) {
      draw(el('p', { class: 'dialog-text' }, err.message));
      return;
    }
  } else {
    link = shares?.links.find((l) => l.note_id === n.id);
  }
  if (!link) {
    const create = el('button', { class: 'btn primary', onclick: () => act(create, async () => {
      await syncNow(); // the server shows its synced copy, so send the latest first
      link = await ctx.api('POST', '/api/shares', ws ? { note_id: n.id, workspace_id: ws } : { note_id: n.id });
      await refresh();
      showLink();
    }) }, 'Create link');
    const extra = ws ? ' Only verified notes can be shared: when an editor changes the note, the link pauses until the owner verifies it again. The link stops if you leave the workspace or can no longer share there.' : '';
    draw(el('p', { class: 'dialog-text' }, `Anyone with the link can read this note. It shows the last synced version and updates as you edit. Scripts and raw HTML never run on the page. Role-only blocks and the frontmatter are left out.${extra}`),
      el('div', { class: 'dialog-actions' }, create));
    create.focus();
    return;
  }
  showLink();

  function showLink() {
    const url = el('div', { class: 'acct-row' }, el('input', { class: 'field mono', readonly: true, value: link.url, 'aria-label': 'Share link', onfocus: (e) => e.target.select() }), copyButton(link.url));
    const paused = link.live ? '' : `This link is paused${link.paused ? `: ${link.paused}` : ''}. Nobody can open it now. `;
    const open = el('a', { class: 'btn', href: link.url, target: '_blank', rel: 'noopener noreferrer' }, 'Open');
    // Someone else's link in a workspace: the maker or the owner manages it.
    if (link.workspace_id && !link.can_manage) {
      draw(el('p', { class: 'dialog-text' }, `${link.created_by} shared this note. ${paused || 'Anyone with the link can read it. '}Only they or the workspace owner can stop it.`),
        url, el('div', { class: 'dialog-actions' }, open));
      return;
    }
    const noindex = el('input', { type: 'checkbox', checked: link.noindex, onchange: () => act(null, async () => {
      await ctx.api('PATCH', `/api/shares/${encodeURIComponent(link.slug)}`, { noindex: noindex.checked });
      link.noindex = noindex.checked;
    }, noindex.checked ? 'Hidden from search engines.' : 'Search engines may list this page.') });
    const stop = el('button', { class: 'btn', onclick: () => {
      if (!confirm('Stop sharing? The link stops working right away.')) return;
      act(stop, async () => {
        await ctx.api('DELETE', `/api/shares/${encodeURIComponent(link.slug)}`);
        await refresh();
        closeShare();
      }, 'Link stopped.');
    } }, 'Stop sharing');
    const by = link.workspace_id && link.created_by && link.created_by !== ctx.email() ? ` ${link.created_by} shared it.` : '';
    draw(el('p', { class: 'dialog-text' }, `${paused ? paused.trim() : 'Anyone with this link can read the note.'}${by}`), url,
      el('label', { class: 'check-row' }, noindex, ' Hide from search engines'),
      el('div', { class: 'dialog-actions' }, open, stop));
  }
}

// ---------- drawer: your data ----------

export function dataSection() {
  const { el } = ctx;
  const exp = el('button', { class: 'btn', onclick: () => act(exp, async () => {
    // A same-origin link download keeps the session cookie and needs no JS copy.
    const a = el('a', { href: '/api/account/export', download: 'shazydoc-export.json' });
    document.body.append(a);
    a.click();
    a.remove();
  }) }, 'Export account data');
  const del = el('button', { class: 'text-btn danger', onclick: () => deleteAccount(del) }, 'Delete account');
  return el('div', { class: 'acct-section' },
    el('p', { class: 'acct-label' }, 'Your data'),
    el('p', { class: 'acct-text muted' }, 'Synced notes are encrypted on the way to the server and stored there so your devices can sync. They are not end-to-end encrypted.'),
    el('div', { class: 'acct-row' }, exp, del));
}

async function deleteAccount(btn) {
  const email = ctx.email();
  const typed = prompt(`Delete your account and every note stored in it on the server? Notes in this browser stay here. This can't be undone.\n\nType ${email} to confirm.`);
  if (typed === null) return;
  if (typed.trim().toLowerCase() !== email.toLowerCase()) { ctx.toast('The email didn\'t match, so nothing was deleted.', 5000); return; }
  btn.disabled = true;
  try {
    await ctx.api('DELETE', '/api/account', { confirm_email: typed.trim() });
    resetPlanUI();
    await ctx.signedOut();
    ctx.toast('Your account was deleted. Notes in this browser are still here.', 6000);
  } catch (err) {
    ctx.toast(err.message, 6000);
    btn.disabled = false;
  }
}
