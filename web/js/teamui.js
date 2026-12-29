// Account drawer sections for M4: shared workspaces (members, invites,
// roles, activity) and AI access (personal and workspace MCP tokens).
// The server enforces every rule; this only offers what the role allows.
// User strings only ever reach the DOM through text nodes.
import { plural, relativeTime } from './notes.js';
import { syncStatus, syncNow, forgetWorkspaces, refreshReviewCounts } from './sync.js';
import { PROMPTS, serverName } from './prompts.js';
import { lineDiff, compact, revealHidden } from './diff.js';

let ctx = null; // { el, toast, api, rerender, openSpace, closeDrawer, email }
let managing = null; // workspace id whose settings are open
let manageData = null; // { workspace, members, invites, audit }
let mcp = null; // { enabled, tokens, endpoint } once loaded
let secret = null; // { token, value, feed } shown once after create or rotate
let accessFor = null; // id of the connected app whose access is being changed
let feedCheck = null; // { token, findings, held } for a feedback token

export function initTeamUI(c) { ctx = c; }

// Called when the drawer opens or the account changes.
export async function loadTeamData() {
  managing = null;
  manageData = null;
  feedCheck = null;
  accessFor = null;
  try {
    mcp = await ctx.api('GET', '/api/mcp/tokens');
  } catch {
    mcp = null;
  }
}


export function resetTeamUI() {
  managing = null;
  manageData = null;
  feedCheck = null;
  accessFor = null;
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
    box.append(el('div', { class: 'acct-row' }, el('button', { class: 'btn small', onclick: () => ctx.openReview(w.id) }, 'Open AI review')));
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
        }, `Invited ${addr}.`);
      } }, email, el('div', { class: 'acct-row' }, role, submit)),
      el('p', { class: 'acct-text muted' }, 'People join by signing in with the Google account for the address you invite. Editors can write and move notes to Trash. Viewers can only read. Only you can delete notes forever.'));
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
  'ai_proposal.create': 'sent an AI proposal or report',
  'ai_proposal.decide': 'handled an AI proposal',
  'feed.approve_findings': 'approved held feed items',
  'mcp_token.create': 'made an AI token',
  'mcp_token.access': 'changed an AI app\'s access',
  'article.publish': 'published a note to a site',
  'article.unpublish': 'unpublished a note from a site',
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
  if (a.action === 'mcp_token.access') return `${a.actor || 'Someone'} ${verb} to ${(ACCESS[a.detail?.access] || 'off').toLowerCase()}`;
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

const SCOPES = {
  read: 'Personal notes · read-only',
  propose: 'Personal notes · propose only',
  write: 'Personal notes · read & write',
  feedback: 'Read & feedback',
  developer: 'Developer (proposals)',
};

// What a connected app may do in a workspace.
const ACCESS = { off: 'Off', read: 'Read only', propose: 'Propose only' };

// Workspaces a token can be made for: any plan but free.
const aiWorkspaces = () => syncStatus().workspaces.filter((w) => !w.read_only);

function tokenLabel(t) {
  if (!t.workspace_id) {
    const n = Object.keys(t.workspaces || {}).length;
    return (SCOPES[t.scope] || SCOPES.read) + (n ? ` · ${plural(n, 'workspace')}` : '');
  }
  const w = syncStatus().workspaces.find((x) => x.id === t.workspace_id);
  return `${w ? w.name : 'Workspace'} · ${SCOPES[t.scope] || t.scope}${t.lens ? ` · ${t.lens} lens` : ''}`;
}

// Manage access: what a connected app may do with personal notes and in each
// workspace. The app itself can't change it.
function accessForm(t) {
  const { el } = ctx;
  const select = (options, value) => el('select', { class: 'field small' }, options.map(([v, label]) => el('option', { value: v, selected: v === value }, label)));
  const line = (name, input) => el('label', { class: 'access-row' }, el('span', { class: 'device-name' }, name), input);
  const personal = select([['read', 'Read only'], ['propose', 'Propose only'], ['write', 'Read & write']], t.scope);
  const rows = aiWorkspaces().map((w) => ({ w, input: select(
    Object.entries(ACCESS).filter(([v]) => v !== 'propose' || w.role !== 'viewer'), t.workspaces?.[w.id] || 'off') }));
  const save = el('button', { class: 'btn small primary', type: 'submit' }, 'Save');
  return el('form', { class: 'acct-card', onsubmit: (e) => {
    e.preventDefault();
    act(save, async () => {
      await ctx.api('PATCH', `/api/mcp/tokens/${encodeURIComponent(t.id)}/access`,
        { scope: personal.value, workspaces: Object.fromEntries(rows.map(({ w, input }) => [w.id, input.value])) });
      accessFor = null;
      await loadTokens();
      if (personal.value === 'propose') refreshReviewCounts('personal');
    }, 'Access saved.');
  } },
  el('p', { class: 'acct-strong' }, `What ${t.name} can do`),
  line('Personal notes', personal),
  rows.map(({ w, input }) => line(w.name, input)),
  el('p', { class: 'acct-text muted' }, rows.length
    ? 'In a workspace an app never changes a note itself: what it proposes waits in that workspace\'s AI review. New workspaces start as Off. If the app doesn\'t notice a change, reconnect it.'
    : 'Workspaces you join or create show here too.'),
  el('div', { class: 'acct-row' }, save, el('button', { class: 'text-btn', type: 'button', onclick: () => { accessFor = null; ctx.rerender(); } }, 'Cancel')));
}

function endpointFor(scope) {
  return (PERSONAL.includes(scope) ? mcp.endpoint : mcp.endpoints?.[scope]) || mcp.endpoint;
}
const PERSONAL = ['read', 'propose', 'write'];

// The copy-ready prompts, each with its own Copy button.
function promptList(server) {
  const { el } = ctx;
  return el('ul', { class: 'devices' }, PROMPTS.map((p) => el('li', { class: 'device' },
    el('div', { class: 'device-main' }, el('span', { class: 'device-name' }, p.title), el('span', { class: 'device-meta' }, p.hint)),
    copyButton(p.text(server)))));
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
    el('p', { class: 'acct-text muted' }, 'Let an AI app use your notes through MCP. A personal token is read-only; propose only, so new notes and edits wait for you in AI review; or read & write: it can then create notes and edit them, and the version it replaces stays in the note\'s history. No token can delete notes. An app you connect by signing in can also use the workspaces you turn on under Manage access. Workspace tokens read only what your lens allows: "Read & feedback" sees verified, AI-safe documents and can report mismatches; "Developer" can also suggest edits that an owner or editor reviews. No AI can verify a note.'));
  if (mcp.enabled && mcp.oauth && mcp.endpoint) {
    box.append(el('p', { class: 'acct-text muted' }, 'Apps that sign in for you, like a custom connector in claude.ai, only need the server URL. They send you here to sign in and pick what they may do with your personal notes and in each workspace, and they show up below as connected apps.'),
      el('div', { class: 'acct-row' }, el('input', { class: 'field mono', readonly: true, value: mcp.endpoint, 'aria-label': 'Server URL', onfocus: (e) => e.target.select() }), copyButton(mcp.endpoint)));
  }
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
    const cmd = `claude mcp add --transport http ${serverName(scope)} ${endpoint} --header "Authorization: Bearer ${secret.value}"`;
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
    card.append(el('div', { class: 'acct-row' }, copyButton(cmd, 'Copy command')),
      el('p', { class: 'acct-text' }, 'Prompts to paste into your AI agent'),
      promptList(serverName(scope)),
      el('div', { class: 'acct-row' }, el('button', { class: 'text-btn', onclick: () => { secret = null; ctx.rerender(); } }, 'Done')));
    box.append(card);
  }
  if (feedCheck) box.append(feedCheckCard());
  if (!secret && (mcp.enabled || workspaces.length)) {
    box.append(el('details', { class: 'acct-details' },
      el('summary', {}, 'Prompts for AI agents'),
      el('p', { class: 'acct-text muted' }, 'Paste one into Claude Code, Cursor, Codex or any MCP client connected to Shazydoc. They assume the server is named "shazydoc"; change the name if yours differs.'),
      promptList('shazydoc')));
  }

  if (mcp.tokens.length) {
    const now = new Date();
    box.append(el('ul', { class: 'devices' }, mcp.tokens.map((t) => {
      if (t.app && accessFor === t.id) return el('li', {}, accessForm(t));
      const rotate = el('button', { class: 'text-btn', onclick: () => {
        if (!confirm(`Rotate "${t.name}"? The current token stops working right away.`)) return;
        act(rotate, async () => {
          const r = await ctx.api('POST', `/api/mcp/tokens/${encodeURIComponent(t.id)}/rotate`);
          secret = { token: r.token, value: r.secret, feed: r.token.scope === 'feedback' && mcp.endpoints?.feed ? `${mcp.endpoints.feed}/${r.secret}` : null };
          await loadTokens();
        });
      } }, 'Rotate');
      const revoke = el('button', { class: 'text-btn danger', onclick: () => {
        if (!confirm(t.app ? `Disconnect "${t.name}"? It loses access right away.` : `Revoke "${t.name}"? Apps using it lose access right away.`)) return;
        act(revoke, async () => {
          await ctx.api('POST', `/api/mcp/tokens/${encodeURIComponent(t.id)}/revoke`);
          if (feedCheck?.token.id === t.id) feedCheck = null;
          if (secret?.token.id === t.id) secret = null; // don't keep showing a dead token
          await loadTokens();
        }, 'Token revoked.');
      } }, t.app ? 'Disconnect' : 'Revoke');
      // An app that signed in (OAuth) renews its own token, so it has no Rotate.
      const actions = el('div', { class: 'acct-row' }, ...(t.app ? [el('button', { class: 'text-btn', onclick: () => { accessFor = t.id; ctx.rerender(); } }, 'Manage access'), revoke] : [rotate, revoke]));
      if (t.scope === 'feedback') actions.prepend(el('button', { class: 'text-btn', onclick: () => openFeedCheck(t) }, 'Feed check'));
      return el('li', { class: 'device' },
        el('div', { class: 'device-main' },
          el('span', { class: 'device-name' }, t.app ? t.name : `${t.name} · …${t.hint}`),
          el('span', { class: 'device-meta' }, `${t.app ? `Connected app · ${tokenLabel(t)}` : tokenLabel(t)} · ${t.app ? 'renews while in use' : `expires ${fmtDate(t.expires_at)}`} · ${t.last_used_at ? `used ${relativeTime(t.last_used_at, now)}` : 'never used'}`)),
        actions);
    })));
  }

  const access = el('select', { class: 'field', 'aria-label': 'Access' });
  if (mcp.enabled) access.append(...PERSONAL.map((v) => el('option', { value: v }, SCOPES[v])));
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
    else if (scope !== 'read') body.scope = scope;
    act(submit, async () => {
      const r = await ctx.api('POST', '/api/mcp/tokens', body);
      secret = { token: r.token, value: r.secret, feed: r.feed_url || null };
      await loadTokens();
      if (scope === 'propose') refreshReviewCounts('personal'); // shows AI review in the sidebar
    });
  } }, access, name, el('div', { class: 'acct-row' }, days, submit)));
  return box;
}

async function loadTokens() {
  mcp = await ctx.api('GET', '/api/mcp/tokens');
}
