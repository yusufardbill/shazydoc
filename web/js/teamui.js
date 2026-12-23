// Account drawer sections for M4: shared workspaces (members, invites,
// roles, activity) and AI access (personal and workspace MCP tokens).
// The server enforces every rule; this only offers what the role allows.
// User strings only ever reach the DOM through text nodes.
import { plural, relativeTime } from './notes.js';
import { syncStatus, syncNow, forgetWorkspaces, onReviewChange } from './sync.js';
import { lineDiff, compact, revealHidden } from './diff.js';

let ctx = null; // { el, toast, api, rerender, openSpace, closeDrawer, email }
let managing = null; // workspace id whose settings are open
let manageData = null; // { workspace, members, invites, audit }
let mcp = null; // { enabled, tokens, endpoint } once loaded
let secret = null; // { token, value, feed } shown once after create or rotate
let reviewing = null; // workspace id whose AI review queue is open
let review = null; // { open: [...], done: [...] | null }
let reviewNext = null; // workspace id to open the review queue for, once the drawer loads
let feedCheck = null; // { token, findings, held } for a feedback token

export function initTeamUI(c) {
  ctx = c;
  // A new proposal or report, or someone else's decision: reload the open queue.
  onReviewChange((wsId) => {
    if (reviewing && review && (!wsId || wsId === reviewing)) loadReview();
  });
}

// Called when the drawer opens or the account changes.
export async function loadTeamData() {
  managing = null;
  manageData = null;
  reviewing = reviewNext;
  reviewNext = null;
  review = null;
  feedCheck = null;
  try {
    mcp = await ctx.api('GET', '/api/mcp/tokens');
  } catch {
    mcp = null;
  }
  if (reviewing) await loadReview(false);
}

// Show a workspace's review queue: now, and again after the drawer's
// loadTeamData (which otherwise resets the view).
export function queueReview(id) {
  managing = null;
  manageData = null;
  reviewing = id;
  reviewNext = id;
  review = null;
  loadReview(false);
}

export function resetTeamUI() {
  managing = null;
  manageData = null;
  reviewing = null;
  review = null;
  feedCheck = null;
  mcp = null;
  secret = null;
}

const roleName = (r) => ({ owner: 'Owner', editor: 'Editor', viewer: 'Viewer' }[r] || r);
const fmtDate = (d) => new Date(d).toLocaleDateString(undefined, { dateStyle: 'medium' });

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

// ---------- workspaces ----------

export function workspacesSection() {
  const { el } = ctx;
  if (reviewing) return reviewView();
  if (managing) return manageView();
  const s = syncStatus();
  const box = el('div', { class: 'acct-section' }, el('p', { class: 'acct-label' }, 'Shared workspaces'));

  for (const inv of s.invites) {
    const accept = el('button', { class: 'btn primary', onclick: () => act(accept, async () => {
      await ctx.api('POST', `/api/invites/${encodeURIComponent(inv.id)}/accept`);
      await syncNow();
    }, `You joined ${inv.workspace_name}.`) }, 'Join');
    const decline = el('button', { class: 'text-btn', onclick: () => act(decline, async () => {
      await ctx.api('POST', `/api/invites/${encodeURIComponent(inv.id)}/decline`);
      await syncNow();
    }, 'Invite declined.') }, 'Decline');
    box.append(el('div', { class: 'acct-card ws-invite' },
      el('p', { class: 'acct-text' }, el('b', {}, inv.invited_by || 'Someone'), ' invited you to ', el('b', {}, inv.workspace_name),
        ` as ${roleName(inv.role).toLowerCase()}.`),
      el('div', { class: 'acct-row' }, accept, decline)));
  }

  if (s.workspaces.length) {
    box.append(el('ul', { class: 'devices' }, s.workspaces.map((w) => el('li', { class: 'device' },
      el('div', { class: 'device-main' },
        el('button', { class: 'link-btn device-name', onclick: () => { ctx.openSpace(w.id); ctx.closeDrawer(); } }, w.name),
        el('span', { class: 'device-meta' }, `${roleName(w.role)} · ${plural(w.members, 'member')}`)),
      el('button', { class: 'text-btn', onclick: () => openManage(w.id) }, w.role === 'owner' ? 'Manage' : 'Details')))));
  }

  if (s.canCreate) {
    const input = el('input', { class: 'field', name: 'workspace', maxlength: '80', placeholder: 'Workspace name', 'aria-label': 'Workspace name', required: true });
    const submit = el('button', { class: 'btn', type: 'submit' }, 'Create workspace');
    box.append(el('form', { class: 'acct-form', onsubmit: (e) => {
      e.preventDefault();
      const name = input.value.trim();
      if (!name) { input.focus(); return; }
      act(submit, async () => {
        const w = await ctx.api('POST', '/api/workspaces', { name });
        await syncNow();
        ctx.openSpace(w.id);
      }, `Created ${name}. Invite people from Manage.`);
    } }, input, submit));
  } else if (!s.workspaces.length && !s.invites.length) {
    box.append(el('p', { class: 'acct-text muted' }, 'Shared workspaces are part of the Pro Team plan. Invites you receive show up here.'));
  }
  return box;
}

async function openManage(id) {
  managing = id;
  manageData = null;
  ctx.rerender();
  try {
    const data = await ctx.api('GET', `/api/workspaces/${encodeURIComponent(id)}/members`);
    if (data.workspace.role === 'owner') {
      data.audit = (await ctx.api('GET', `/api/workspaces/${encodeURIComponent(id)}/audit`)).entries || [];
      data.shares = (await ctx.api('GET', `/api/shares?workspace_id=${encodeURIComponent(id)}`)).links || [];
    }
    if (managing === id) manageData = data;
  } catch (err) {
    ctx.toast(err.message, 5000);
    managing = null;
  }
  ctx.rerender();
}

const reloadManage = () => openManage(managing);

function manageView() {
  const { el } = ctx;
  const back = el('button', { class: 'text-btn', onclick: () => { managing = null; manageData = null; ctx.rerender(); } }, '← All workspaces');
  if (!manageData) return el('div', { class: 'acct-section' }, back, el('p', { class: 'acct-text muted' }, 'Loading…'));
  const { workspace: w, members, invites = [], audit = [], shares = [] } = manageData;
  const owner = w.role === 'owner';
  const base = `/api/workspaces/${encodeURIComponent(w.id)}`;
  const box = el('div', { class: 'acct-section ws-manage' }, back,
    el('p', { class: 'acct-strong' }, w.name),
    el('p', { class: 'acct-text muted' }, `You're ${roleName(w.role).toLowerCase()} · ${plural(w.members, 'member')}`
      + (owner ? ` of ${w.member_limit}` : '')));

  if (w.role !== 'viewer') {
    box.append(el('div', { class: 'acct-row' }, el('button', { class: 'btn small', onclick: () => openReview(w.id) }, 'AI review queue')));
  }

  // Members
  box.append(el('p', { class: 'acct-label' }, 'Members'));
  box.append(el('ul', { class: 'devices' }, members.map((m) => {
    const row = el('li', { class: 'device member' },
      el('div', { class: 'device-main' },
        el('span', { class: 'device-name' }, m.name || m.email),
        el('span', { class: 'device-meta' }, m.name ? m.email : `Joined ${fmtDate(m.since)}`)));
    if (owner && m.role !== 'owner') {
      const sel = el('select', { class: 'field small', 'aria-label': `Role for ${m.email}`, disabled: !w.can_invite },
        el('option', { value: 'editor' }, 'Editor'), el('option', { value: 'viewer' }, 'Viewer'));
      sel.value = m.role;
      sel.addEventListener('change', () => act(sel, async () => {
        await ctx.api('PATCH', `${base}/members/${encodeURIComponent(m.user_id)}`, { role: sel.value });
        await reloadManage();
      }, `${m.email} is now ${roleName(sel.value).toLowerCase()}.`));
      const remove = el('button', { class: 'text-btn danger', onclick: () => {
        if (!confirm(`Remove ${m.email} from ${w.name}? They lose access right away.`)) return;
        act(remove, async () => {
          await ctx.api('DELETE', `${base}/members/${encodeURIComponent(m.user_id)}`);
          await reloadManage();
        }, `Removed ${m.email}.`);
      } }, 'Remove');
      row.append(el('div', { class: 'acct-row' }, sel, remove));
    } else {
      row.append(el('span', { class: 'badge muted' }, roleName(m.role)));
    }
    // Role Lens (Phase 2): which role blocks this member reads. Viewers only
    // receive verified notes, filtered for this lens; AI tokens use it too.
    if (owner) {
      const lens = el('input', { class: 'field small', list: 'lens-names', value: m.lens || '', placeholder: 'No lens',
        maxlength: '32', 'aria-label': `Lens for ${m.email}` });
      lens.addEventListener('change', () => act(lens, async () => {
        await ctx.api('PATCH', `${base}/members/${encodeURIComponent(m.user_id)}`, { lens: lens.value.trim().toLowerCase() });
        await reloadManage();
      }, lens.value.trim() ? `${m.email} now reads the ${lens.value.trim().toLowerCase()} lens.` : `${m.email} has no lens.`));
      row.append(el('label', { class: 'member-lens' }, el('span', { class: 'device-meta' }, 'Lens'), lens));
    } else if (m.lens) {
      row.append(el('div', { class: 'member-lens' }, el('span', { class: 'badge muted' }, `Lens: ${m.lens}`)));
    }
    return row;
  })));
  box.append(el('datalist', { id: 'lens-names' }, ['backend', 'frontend', 'marketing'].map((v) => el('option', { value: v }))));

  if (owner) {
    // Invites
    if (invites.length) {
      box.append(el('p', { class: 'acct-label' }, 'Pending invites'));
      box.append(el('ul', { class: 'devices' }, invites.map((inv) => {
        const revoke = el('button', { class: 'text-btn danger', onclick: () => act(revoke, async () => {
          await ctx.api('DELETE', `${base}/invites/${encodeURIComponent(inv.id)}`);
          await reloadManage();
        }, 'Invite cancelled.') }, 'Cancel');
        return el('li', { class: 'device' },
          el('div', { class: 'device-main' }, el('span', { class: 'device-name' }, inv.email),
            el('span', { class: 'device-meta' }, `${roleName(inv.role)} · expires ${fmtDate(inv.expires_at)}`)), revoke);
      })));
    }
    if (w.can_invite) {
      const email = el('input', { class: 'field', type: 'email', placeholder: 'name@example.com', 'aria-label': 'Email to invite', required: true });
      const role = el('select', { class: 'field small', 'aria-label': 'Role' }, el('option', { value: 'editor' }, 'Editor'), el('option', { value: 'viewer' }, 'Viewer'));
      const submit = el('button', { class: 'btn', type: 'submit' }, 'Invite');
      box.append(el('form', { class: 'acct-form', onsubmit: (e) => {
        e.preventDefault();
        const addr = email.value.trim();
        if (!addr) { email.focus(); return; }
        act(submit, async () => {
          await ctx.api('POST', `${base}/invites`, { email: addr, role: role.value });
          await reloadManage();
        }, `Invite sent to ${addr}.`);
      } }, email, el('div', { class: 'acct-row' }, role, submit)),
      el('p', { class: 'acct-text muted' }, 'Editors can write and move notes to Trash. Viewers can only read. Only you can delete notes forever.'));
    } else {
      box.append(el('p', { class: 'acct-text muted' }, 'Your plan doesn\'t include inviting people to this workspace.'));
    }

    // Rename
    const name = el('input', { class: 'field', value: w.name, maxlength: '80', 'aria-label': 'Workspace name' });
    const save = el('button', { class: 'btn', type: 'submit' }, 'Rename');
    box.append(el('p', { class: 'acct-label' }, 'Settings'), el('form', { class: 'acct-form', onsubmit: (e) => {
      e.preventDefault();
      act(save, async () => {
        await ctx.api('PATCH', base, { name: name.value.trim() });
        await syncNow();
        await reloadManage();
      }, 'Workspace renamed.');
    } }, name, save));

    // Share links: who may make them, and every active one.
    const who = el('select', { class: 'field small', 'aria-label': 'Who can share links' },
      el('option', { value: 'owner' }, 'Owners only'), el('option', { value: 'editor' }, 'Owners and editors'));
    who.value = w.share_role || 'owner';
    who.addEventListener('change', () => {
      if (who.value === 'owner' && shares.some((l) => l.created_by !== ctx.email())
        && !confirm('Links that editors made will stop working. Continue?')) { who.value = 'editor'; return; }
      act(who, async () => {
        await ctx.api('PATCH', base, { share_role: who.value });
        await reloadManage();
      }, who.value === 'owner' ? 'Only owners can share links now.' : 'Owners and editors can share links now.');
    });
    box.append(el('p', { class: 'acct-label' }, `Share links · ${shares.length}`),
      el('label', { class: 'acct-row' }, el('span', { class: 'acct-text' }, 'Who can share links'), who),
      el('p', { class: 'acct-text muted' }, w.read_only
        ? 'This workspace\'s plan has ended, so its links are paused.'
        : 'Only verified notes can be shared, and viewers can\'t share. A link pauses while its note isn\'t verified, and stops when the person who made it leaves or can no longer share. Role-only blocks and the frontmatter never show on a shared page.'));
    if (shares.length) {
      box.append(el('ul', { class: 'devices' }, shares.map((l) => {
        const stop = el('button', { class: 'text-btn danger', onclick: () => {
          if (!confirm(`Stop sharing "${l.title || 'Untitled'}"? The link stops working right away.`)) return;
          act(stop, async () => {
            await ctx.api('DELETE', `/api/shares/${encodeURIComponent(l.slug)}`);
            await reloadManage();
          }, 'Link stopped.');
        } }, 'Stop');
        return el('li', { class: 'device' },
          el('div', { class: 'device-main' },
            el('a', { class: 'device-name', href: l.url, target: '_blank', rel: 'noopener noreferrer' }, l.title || 'Untitled'),
            el('span', { class: 'device-meta' }, l.live ? `${l.created_by} · ${fmtDate(l.created_at)}` : `${l.created_by} · paused${l.paused ? `: ${l.paused}` : ''}`)), stop);
      })));
    }

    // Activity
    if (audit.length) {
      const now = new Date();
      box.append(el('details', { class: 'ws-activity' }, el('summary', {}, 'Activity'),
        el('ul', { class: 'devices' }, audit.slice(0, 30).map((a) => el('li', { class: 'device' },
          el('div', { class: 'device-main' },
            el('span', { class: 'device-name' }, describe(a)),
            el('span', { class: 'device-meta' }, relativeTime(a.at, now))))))));
    }

    const del = el('button', { class: 'text-btn danger', onclick: () => {
      const typed = prompt(`Delete ${w.name} and all its notes for everyone? This can't be undone.\n\nType the workspace name to confirm.`);
      if (typed == null) return;
      act(del, async () => {
        await ctx.api('DELETE', base, { confirm: typed });
        managing = null;
        manageData = null;
        await syncNow();
      }, `Deleted ${w.name}.`);
    } }, 'Delete workspace');
    box.append(el('div', { class: 'acct-row' }, del));
  } else {
    const leave = el('button', { class: 'text-btn danger', onclick: () => {
      if (!confirm(`Leave ${w.name}? Its notes are removed from this browser.`)) return;
      act(leave, async () => {
        const mine = members.find((m) => m.email === ctx.email());
        if (!mine) throw new Error('Reload and try again.');
        await ctx.api('DELETE', `${base}/members/${encodeURIComponent(mine.user_id)}`);
        managing = null;
        manageData = null;
        await syncNow();
      }, `You left ${w.name}.`);
    } }, 'Leave workspace');
    box.append(el('div', { class: 'acct-row' }, leave));
  }
  return box;
}

const ACTIONS = {
  'workspace.create': 'created the workspace',
  'workspace.rename': 'renamed the workspace',
  'member.invite': 'invited',
  'invite.revoke': 'cancelled the invite for',
  'invite.accept': 'joined',
  'invite.decline': 'declined the invite',
  'member.role_change': 'changed the role of',
  'member.remove': 'removed',
  'member.leave': 'left',
  'note.delete_forever': 'deleted a note forever',
  'note.large_edit': 'removed most of a note',
  'member.lens_change': 'changed the lens of',
  'ai.proposal_create': 'sent an AI proposal or report',
  'ai.proposal_decide': 'handled an AI proposal',
  'ai.feed_approve': 'approved held feed items',
  'workspace.share_setting': 'changed who can share links',
  'share.create': 'shared a note by link',
  'share.update': 'changed a share link',
  'share.revoke': 'stopped a share link',
};

function describe(a) {
  const verb = ACTIONS[a.action] || a.action;
  if (a.action === 'workspace.share_setting') {
    return `${a.actor || 'Someone'} ${verb} to ${a.detail?.share_role === 'editor' ? 'owners and editors' : 'owners only'}`;
  }
  if (a.action === 'note.large_edit' && a.detail?.title) {
    return `${a.actor || 'Someone'} ${verb}: ${a.detail.title} (old text kept in history)`;
  }
  const target = a.target && !['invite.accept', 'member.leave', 'invite.decline'].includes(a.action) ? ` ${a.target}` : '';
  const role = a.detail?.to ? ` to ${roleName(a.detail.to).toLowerCase()}` : a.detail?.role ? ` as ${roleName(a.detail.role).toLowerCase()}` : '';
  return `${a.actor || 'Someone'} ${verb}${target}${role}`;
}

// ---------- AI review queue (Phase 2) ----------

async function openReview(id) {
  reviewing = id;
  review = null;
  ctx.rerender();
  await loadReview();
}

async function loadReview(withDone = review?.done != null) {
  const id = reviewing;
  try {
    const base = `/api/review/${encodeURIComponent(id)}`;
    const open = (await ctx.api('GET', `${base}?status=open`)).proposals || [];
    const done = withDone ? (await ctx.api('GET', `${base}?status=done`)).proposals || [] : null;
    if (reviewing === id) review = { open, done };
  } catch (err) {
    ctx.toast(err.message, 5000);
    reviewing = null;
  }
  ctx.rerender();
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

function proposalCard(p, handled) {
  const { el } = ctx;
  const now = new Date();
  const update = p.kind === 'update';
  const stale = update && p.note_version !== p.base_version;
  const base = `/api/review/${encodeURIComponent(reviewing)}/${encodeURIComponent(p.id)}`;
  const card = el('div', { class: 'acct-card proposal' },
    el('p', { class: 'acct-strong' }, `${update ? 'Proposed edit' : 'Mismatch report'}: ${p.note_title || 'Untitled'}`),
    el('p', { class: 'device-meta' }, `AI agent with ${p.author || 'a removed member'}'s token`
      + `${p.lens ? ` · ${p.lens} lens` : ''} · ${relativeTime(p.created_at, now)}`
      + (handled ? ` · ${p.status}${p.decided_by ? ` by ${p.decided_by}` : ''}` : '')));
  if (p.message) card.append(el('p', { class: 'acct-text proposal-msg' }, p.message));
  if (stale && !handled) card.append(el('p', { class: 'acct-text acct-warn' }, `The note changed since (v${p.base_version} → v${p.note_version}), so this edit can't be accepted. Reject it and ask for a new one.`));
  if (p.findings?.length) {
    card.append(el('p', { class: 'acct-text acct-warn' }, `The scanner flagged ${plural(p.findings.length, 'item')} in this edit. Check them in the changes below.`),
      el('ul', { class: 'pack-finding-list' }, p.findings.slice(0, 20).map((f) => el('li', {}, `Line ${f.line}: ${f.label} (${f.excerpt})`))));
  }
  if (update && !handled) card.append(diffView(p.base_content_md, p.content_md));
  if (handled) return card;

  const decide = (btn, action, done, body) => act(btn, async () => {
    await ctx.api('POST', `${base}/${action}`, body);
    if (action === 'accept') await syncNow();
    await loadReview();
  }, done);
  const reject = el('button', { class: 'text-btn danger', onclick: () => decide(reject, 'reject', update ? 'Proposal rejected.' : 'Report dismissed.') }, update ? 'Reject' : 'Dismiss');
  if (!update) {
    const resolve = el('button', { class: 'btn small', onclick: () => decide(resolve, 'resolve', 'Marked resolved.') }, 'Resolved');
    card.append(el('div', { class: 'acct-row' }, resolve, reject));
    return card;
  }
  if (stale) {
    card.append(el('div', { class: 'acct-row' }, reject));
    return card;
  }
  const ack = el('input', { type: 'checkbox' });
  const accept = el('button', { class: 'btn small primary', disabled: p.findings?.length > 0, onclick: () => decide(accept, 'accept', 'Edit accepted and saved.', { acknowledge_findings: ack.checked }) }, 'Accept');
  ack.addEventListener('change', () => { accept.disabled = !ack.checked; });
  if (p.findings?.length) card.append(el('label', { class: 'pack-toggle' }, ack, 'I reviewed the flagged items'));
  card.append(el('div', { class: 'acct-row' }, accept, reject));
  return card;
}

function reviewView() {
  const { el } = ctx;
  const back = el('button', { class: 'text-btn', onclick: () => { reviewing = null; review = null; ctx.rerender(); } }, '← Workspace');
  const w = syncStatus().workspaces.find((x) => x.id === reviewing);
  const box = el('div', { class: 'acct-section ws-review' }, back, el('p', { class: 'acct-strong' }, `AI review queue${w ? ` · ${w.name}` : ''}`),
    el('p', { class: 'acct-text muted' }, 'AI agents can only suggest. Nothing changes until an owner or editor accepts. Hidden characters show as U+ codes in the changes.'));
  if (!review) {
    box.append(el('p', { class: 'acct-text muted' }, 'Loading…'));
    return box;
  }
  if (!review.open.length) box.append(el('p', { class: 'acct-text muted' }, 'Nothing waiting for review.'));
  for (const p of review.open) box.append(proposalCard(p, false));
  if (review.done == null) {
    box.append(el('button', { class: 'text-btn', onclick: () => loadReview(true) }, 'Show recently handled'));
  } else if (review.done.length) {
    box.append(el('p', { class: 'acct-label' }, 'Recently handled'));
    for (const p of review.done) box.append(proposalCard(p, true));
  }
  return box;
}

// Called by account.js on sign-out.
export async function signedOut() {
  resetTeamUI();
  await forgetWorkspaces();
}

// ---------- AI access (MCP) ----------

function copyButton(text, label = 'Copy') {
  const { el } = ctx;
  const b = el('button', { class: 'btn small', type: 'button', onclick: async () => {
    try {
      await navigator.clipboard.writeText(text);
      ctx.toast('Copied.');
    } catch {
      ctx.toast('Copy didn\'t work. Select the text and copy it.');
    }
  } }, label);
  return b;
}

const SCOPES = {
  read: 'Personal notes · read-only',
  write: 'Personal notes · read & write',
  feedback: 'Read & feedback',
  developer: 'Developer (proposals)',
};

// Workspaces a token can be made for: any plan but free.
const aiWorkspaces = () => syncStatus().workspaces.filter((w) => !w.read_only);

function tokenLabel(t) {
  if (!t.workspace_id) return SCOPES[t.scope] || SCOPES.read;
  const w = syncStatus().workspaces.find((x) => x.id === t.workspace_id);
  return `${w ? w.name : 'Workspace'} · ${SCOPES[t.scope] || t.scope}${t.lens ? ` · ${t.lens} lens` : ''}`;
}

function endpointFor(scope) {
  return (scope === 'read' || scope === 'write' ? mcp.endpoint : mcp.endpoints?.[scope]) || mcp.endpoint;
}

async function openFeedCheck(t) {
  try {
    const r = await ctx.api('GET', `/api/ai/tokens/${encodeURIComponent(t.id)}/findings`);
    feedCheck = { token: t, findings: r.findings || [], held: r.held };
  } catch (err) {
    ctx.toast(err.message, 5000);
  }
  ctx.rerender();
}

function feedCheckCard() {
  const { el } = ctx;
  const { token: t, findings, held } = feedCheck;
  const card = el('div', { class: 'acct-card' }, el('p', { class: 'acct-strong' }, `Feed check for ${t.name}`));
  if (!findings.length) {
    card.append(el('p', { class: 'acct-text' }, 'The scanner found nothing. The feed is live.'));
  } else {
    card.append(el('p', { class: 'acct-text' + (held ? ' acct-warn' : '') }, held
      ? 'The feed is on hold. The scanner found things that may be private. Approve them only if they\'re fine for any AI tool with this link to read.'
      : 'Everything the scanner found is approved. The feed is live.'),
    el('ul', { class: 'pack-finding-list' }, findings.map((f) => el('li', {}, `Line ${f.line}: ${f.label} (${f.excerpt})${f.approved ? ' · approved' : ''}`))));
    if (held) {
      const approve = el('button', { class: 'btn small', onclick: () => {
        if (!confirm('Approve these items for the feed? Any AI tool with the feed link can read them.')) return;
        act(approve, async () => {
          await ctx.api('POST', `/api/ai/tokens/${encodeURIComponent(t.id)}/approve`, { fingerprints: findings.filter((f) => !f.approved).map((f) => f.fingerprint) });
          await openFeedCheck(t);
        }, 'Approved. The feed is live.');
      } }, 'Approve and publish');
      card.append(el('div', { class: 'acct-row' }, approve));
    }
  }
  card.append(el('div', { class: 'acct-row' }, el('button', { class: 'text-btn', onclick: () => { feedCheck = null; ctx.rerender(); } }, 'Close')));
  return card;
}

export function aiSection() {
  const { el } = ctx;
  const workspaces = aiWorkspaces();
  if (!mcp || (!mcp.enabled && !workspaces.length && !mcp.tokens?.length)) return null;
  const box = el('div', { class: 'acct-section' },
    el('p', { class: 'acct-label' }, 'AI access (MCP)'),
    el('p', { class: 'acct-text muted' }, 'Let an AI app use your notes through MCP. A personal token is read-only, or read & write: it can then create notes and edit them, and the version it replaces stays in the note\'s history. It can\'t delete notes. Workspace tokens read only what your lens allows: "Read & feedback" sees verified, AI-safe documents and can report mismatches; "Developer" can also suggest edits that an owner or editor reviews. No AI can verify a note.'));
  if (mcp.enabled && mcp.limits?.calls_per_day) {
    const n = mcp.limits.personal_tokens;
    box.append(el('p', { class: 'acct-text muted' },
      `Your plan includes ${n === 1 ? '1 personal token' : `${n} personal tokens`} and ${mcp.limits.calls_per_day} tool calls a day. Upgrade for more.`));
    const used = mcp.limits.calls_today ?? 0;
    const max = mcp.limits.calls_per_day;
    const reset = mcp.limits.calls_reset_at ? new Date(mcp.limits.calls_reset_at) : null;
    const at = reset && !isNaN(reset) ? reset.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : '';
    const full = used >= max;
    box.append(el('p', { class: `acct-text${full ? ' acct-warn' : ''}` },
      `AI calls today: ${Math.min(used, max)} of ${max}${at ? ` · resets at ${at}` : ''}`
      + (full ? '. Your AI app gets an error until then.' : '')));
  }

  if (secret) {
    const scope = secret.token.scope || 'read';
    const endpoint = endpointFor(scope);
    const cmd = `claude mcp add --transport http shazydoc${scope === 'read' || scope === 'write' ? '' : `-${scope}`} ${endpoint} --header "Authorization: Bearer ${secret.value}"`;
    const card = el('div', { class: 'acct-card secret-box' },
      el('p', { class: 'acct-strong' }, `Token for ${secret.token.name}`),
      el('p', { class: 'acct-text acct-warn' }, 'Copy it now. It won\'t be shown again.'),
      el('div', { class: 'acct-row' }, el('input', { class: 'field mono', readonly: true, value: secret.value, 'aria-label': 'Token', onfocus: (e) => e.target.select() }), copyButton(secret.value)),
      el('p', { class: 'acct-text' }, 'Server URL'),
      el('div', { class: 'acct-row' }, el('input', { class: 'field mono', readonly: true, value: endpoint, 'aria-label': 'Server URL', onfocus: (e) => e.target.select() }), copyButton(endpoint)),
      el('p', { class: 'acct-text' }, 'Claude Code'),
      el('pre', { class: 'snippet' }, cmd));
    if (secret.feed) {
      card.append(el('p', { class: 'acct-text' }, 'Read-Only Feed URL (for AI tools that read a link; anyone with it can read the feed)'),
        el('div', { class: 'acct-row' }, el('input', { class: 'field mono', readonly: true, value: secret.feed, 'aria-label': 'Feed URL', onfocus: (e) => e.target.select() }), copyButton(secret.feed)));
    }
    card.append(el('div', { class: 'acct-row' }, copyButton(cmd, 'Copy command'),
      el('button', { class: 'text-btn', onclick: () => { secret = null; ctx.rerender(); } }, 'Done')));
    box.append(card);
  }
  if (feedCheck) box.append(feedCheckCard());

  if (mcp.tokens.length) {
    const now = new Date();
    box.append(el('ul', { class: 'devices' }, mcp.tokens.map((t) => {
      const rotate = el('button', { class: 'text-btn', onclick: () => {
        if (!confirm(`Rotate "${t.name}"? The current token stops working right away.`)) return;
        act(rotate, async () => {
          const r = await ctx.api('POST', `/api/mcp/tokens/${encodeURIComponent(t.id)}/rotate`);
          secret = { token: r.token, value: r.secret, feed: r.token.scope === 'feedback' && mcp.endpoints?.feed ? `${mcp.endpoints.feed}/${r.secret}` : null };
          await loadTokens();
        });
      } }, 'Rotate');
      const revoke = el('button', { class: 'text-btn danger', onclick: () => {
        if (!confirm(`Revoke "${t.name}"? Apps using it lose access right away.`)) return;
        act(revoke, async () => {
          await ctx.api('POST', `/api/mcp/tokens/${encodeURIComponent(t.id)}/revoke`);
          if (feedCheck?.token.id === t.id) feedCheck = null;
          if (secret?.token.id === t.id) secret = null; // don't keep showing a dead token
          await loadTokens();
        }, 'Token revoked.');
      } }, 'Revoke');
      const actions = el('div', { class: 'acct-row' }, rotate, revoke);
      if (t.scope === 'feedback') actions.prepend(el('button', { class: 'text-btn', onclick: () => openFeedCheck(t) }, 'Feed check'));
      return el('li', { class: 'device' },
        el('div', { class: 'device-main' },
          el('span', { class: 'device-name' }, `${t.name} · …${t.hint}`),
          el('span', { class: 'device-meta' }, `${tokenLabel(t)} · expires ${fmtDate(t.expires_at)} · ${t.last_used_at ? `used ${relativeTime(t.last_used_at, now)}` : 'never used'}`)),
        actions);
    })));
  }

  const access = el('select', { class: 'field', 'aria-label': 'Access' });
  if (mcp.enabled) access.append(el('option', { value: 'read' }, SCOPES.read), el('option', { value: 'write' }, SCOPES.write));
  for (const w of workspaces) {
    access.append(el('option', { value: `feedback:${w.id}` }, `${w.name} · ${SCOPES.feedback}`));
    if (w.role !== 'viewer') access.append(el('option', { value: `developer:${w.id}` }, `${w.name} · ${SCOPES.developer}`));
  }
  if (!access.options.length) return box;
  const name = el('input', { class: 'field', maxlength: '60', placeholder: 'Name, e.g. Claude Code on laptop', 'aria-label': 'Token name', required: true });
  const days = el('select', { class: 'field small', 'aria-label': 'Expires after' },
    ...[7, 30, 90, 365].map((d) => el('option', { value: String(d) }, d === 365 ? '1 year' : `${d} days`)));
  days.value = '90';
  const submit = el('button', { class: 'btn', type: 'submit' }, 'Create token');
  box.append(el('form', { class: 'acct-form', onsubmit: (e) => {
    e.preventDefault();
    const n = name.value.trim();
    if (!n) { name.focus(); return; }
    const [scope, workspaceId] = access.value.split(':');
    const body = { name: n, days: Number(days.value) };
    if (workspaceId) Object.assign(body, { scope, workspace_id: workspaceId });
    else if (scope === 'write') body.scope = 'write';
    act(submit, async () => {
      const r = await ctx.api('POST', '/api/mcp/tokens', body);
      secret = { token: r.token, value: r.secret, feed: r.feed_url || null };
      await loadTokens();
    });
  } }, access, name, el('div', { class: 'acct-row' }, days, submit)));
  return box;
}

async function loadTokens() {
  mcp = await ctx.api('GET', '/api/mcp/tokens');
}
