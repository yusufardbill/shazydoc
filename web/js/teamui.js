// Account drawer sections for M4: shared workspaces (members, invites,
// roles, activity) and AI access (personal read-only MCP tokens).
// The server enforces every rule; this only offers what the role allows.
// User strings only ever reach the DOM through text nodes.
import { plural, relativeTime } from './notes.js';
import { syncStatus, syncNow, forgetWorkspaces } from './sync.js';

let ctx = null; // { el, toast, api, rerender, openSpace, closeDrawer, email }
let managing = null; // workspace id whose settings are open
let manageData = null; // { workspace, members, invites, audit }
let mcp = null; // { enabled, tokens, endpoint } once loaded
let secret = null; // { token, value } shown once after create or rotate

export function initTeamUI(c) { ctx = c; }

// Called when the drawer opens or the account changes.
export async function loadTeamData() {
  managing = null;
  manageData = null;
  try {
    mcp = await ctx.api('GET', '/api/mcp/tokens');
  } catch {
    mcp = null;
  }
}

export function resetTeamUI() {
  managing = null;
  manageData = null;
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
  const { workspace: w, members, invites = [], audit = [] } = manageData;
  const owner = w.role === 'owner';
  const base = `/api/workspaces/${encodeURIComponent(w.id)}`;
  const box = el('div', { class: 'acct-section ws-manage' }, back,
    el('p', { class: 'acct-strong' }, w.name),
    el('p', { class: 'acct-text muted' }, `You're ${roleName(w.role).toLowerCase()} · ${plural(w.members, 'member')}`
      + (owner ? ` of ${w.member_limit}` : '')));

  // Members
  box.append(el('p', { class: 'acct-label' }, 'Members'));
  box.append(el('ul', { class: 'devices' }, members.map((m) => {
    const row = el('li', { class: 'device' },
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
      row.append(el('div', { class: 'acct-row' }, el('span', { class: 'device-meta' }, 'Lens'), lens));
    } else if (m.lens) {
      row.append(el('span', { class: 'badge muted' }, `Lens: ${m.lens}`));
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
};

function describe(a) {
  const verb = ACTIONS[a.action] || a.action;
  const target = a.target && !['invite.accept', 'member.leave', 'invite.decline'].includes(a.action) ? ` ${a.target}` : '';
  const role = a.detail?.to ? ` to ${roleName(a.detail.to).toLowerCase()}` : a.detail?.role ? ` as ${roleName(a.detail.role).toLowerCase()}` : '';
  return `${a.actor || 'Someone'} ${verb}${target}${role}`;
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

export function aiSection() {
  const { el } = ctx;
  if (!mcp || !mcp.enabled) return null;
  const box = el('div', { class: 'acct-section' },
    el('p', { class: 'acct-label' }, 'AI access (MCP)'),
    el('p', { class: 'acct-text muted' }, 'Let an AI app read your personal cloud notes through MCP. Read-only: it can list, read and search, never change anything. Workspace notes are not included.'));

  if (secret) {
    const cmd = `claude mcp add --transport http shazydoc ${mcp.endpoint} --header "Authorization: Bearer ${secret.value}"`;
    box.append(el('div', { class: 'acct-card secret-box' },
      el('p', { class: 'acct-strong' }, `Token for ${secret.token.name}`),
      el('p', { class: 'acct-text acct-warn' }, 'Copy it now. It won\'t be shown again.'),
      el('div', { class: 'acct-row' }, el('input', { class: 'field mono', readonly: true, value: secret.value, 'aria-label': 'Token', onfocus: (e) => e.target.select() }), copyButton(secret.value)),
      el('p', { class: 'acct-text' }, 'Server URL'),
      el('div', { class: 'acct-row' }, el('input', { class: 'field mono', readonly: true, value: mcp.endpoint, 'aria-label': 'Server URL', onfocus: (e) => e.target.select() }), copyButton(mcp.endpoint)),
      el('p', { class: 'acct-text' }, 'Claude Code'),
      el('pre', { class: 'snippet' }, cmd),
      el('div', { class: 'acct-row' }, copyButton(cmd, 'Copy command'),
        el('button', { class: 'text-btn', onclick: () => { secret = null; ctx.rerender(); } }, 'Done'))));
  }

  if (mcp.tokens.length) {
    const now = new Date();
    box.append(el('ul', { class: 'devices' }, mcp.tokens.map((t) => {
      const rotate = el('button', { class: 'text-btn', onclick: () => {
        if (!confirm(`Rotate "${t.name}"? The current token stops working right away.`)) return;
        act(rotate, async () => {
          const r = await ctx.api('POST', `/api/mcp/tokens/${encodeURIComponent(t.id)}/rotate`);
          secret = { token: r.token, value: r.secret };
          await loadTokens();
        });
      } }, 'Rotate');
      const revoke = el('button', { class: 'text-btn danger', onclick: () => {
        if (!confirm(`Revoke "${t.name}"? Apps using it lose access right away.`)) return;
        act(revoke, async () => {
          await ctx.api('POST', `/api/mcp/tokens/${encodeURIComponent(t.id)}/revoke`);
          await loadTokens();
        }, 'Token revoked.');
      } }, 'Revoke');
      return el('li', { class: 'device' },
        el('div', { class: 'device-main' },
          el('span', { class: 'device-name' }, `${t.name} · …${t.hint}`),
          el('span', { class: 'device-meta' }, `Expires ${fmtDate(t.expires_at)} · ${t.last_used_at ? `used ${relativeTime(t.last_used_at, now)}` : 'never used'}`)),
        el('div', { class: 'acct-row' }, rotate, revoke));
    })));
  }

  const name = el('input', { class: 'field', maxlength: '60', placeholder: 'Name, e.g. Claude Code on laptop', 'aria-label': 'Token name', required: true });
  const days = el('select', { class: 'field small', 'aria-label': 'Expires after' },
    ...[7, 30, 90, 365].map((d) => el('option', { value: String(d) }, d === 365 ? '1 year' : `${d} days`)));
  days.value = '90';
  const submit = el('button', { class: 'btn', type: 'submit' }, 'Create token');
  box.append(el('form', { class: 'acct-form', onsubmit: (e) => {
    e.preventDefault();
    const n = name.value.trim();
    if (!n) { name.focus(); return; }
    act(submit, async () => {
      const r = await ctx.api('POST', '/api/mcp/tokens', { name: n, days: Number(days.value) });
      secret = { token: r.token, value: r.secret };
      await loadTokens();
    });
  } }, name, el('div', { class: 'acct-row' }, days, submit)));
  return box;
}

async function loadTokens() {
  mcp = await ctx.api('GET', '/api/mcp/tokens');
}
