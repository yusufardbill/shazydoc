import test from 'node:test';
import assert from 'node:assert/strict';
import { makeNote, withChanges, tombstone } from './notes.js';
import { isDirty, pendingChanges, batches, planPushResult, planPulled, mergeHistory, workspacesToDrop, conflictNotice, unsyncedInWorkspaces, rejectedText, historyLabel } from './syncplan.js';

const t0 = new Date('2026-12-20T10:00:00.000Z');
const later = (min) => new Date(t0.getTime() + min * 60_000);

test('dirty notes become changes with base_version and only the 10 schema fields', () => {
  const a = makeNote('# A', t0, 'aaaaaaaa-0000-4000-8000-000000000000');
  const b = withChanges(makeNote('# B', t0, 'bbbbbbbb-0000-4000-8000-000000000000'), { content_md: '# B2' }, later(1));
  const clean = makeNote('# C', t0, 'cccccccc-0000-4000-8000-000000000000');
  const localOnlyDelete = tombstone(makeNote('# D', t0, 'dddddddd-0000-4000-8000-000000000000'), later(2));
  const records = new Map([
    [b.id, { id: b.id, base: 4, synced: 1 }],
    [clean.id, { id: clean.id, base: 7, synced: clean.version }],
  ]);
  const changes = pendingChanges([b, a, clean, localOnlyDelete], records);
  assert.deepEqual(changes.map((c) => c.id), [a.id, b.id]);
  assert.equal(changes[0].base_version, 0);
  assert.equal(changes[1].base_version, 4);
  assert.deepEqual(Object.keys(changes[0]).sort(), ['base_version', 'content_md', 'deleted_at', 'id', 'is_pinned', 'is_trashed', 'snippet', 'title', 'updated_at', 'version', 'workspace_id']);
  assert.equal(isDirty(clean, records.get(clean.id)), false);
});

test('a rejected version waits until the note changes', () => {
  const a = makeNote('# A', t0, 'aaaaaaaa-0000-4000-8000-000000000000');
  assert.equal(pendingChanges([a], new Map(), new Map([[a.id, a.version]])).length, 0);
  const edited = withChanges(a, { content_md: '# A2' }, later(1));
  assert.equal(pendingChanges([edited], new Map(), new Map([[a.id, a.version]])).length, 1);
});

test('batches respect note count and size', () => {
  const mk = (n, len) => ({ id: String(n), content_md: 'x'.repeat(len) });
  assert.deepEqual(batches([mk(1, 1), mk(2, 1), mk(3, 1)], 2).map((b) => b.length), [2, 1]);
  assert.deepEqual(batches([mk(1, 400_000), mk(2, 400_000), mk(3, 10)]).map((b) => b.length), [1, 2]);
  assert.deepEqual(batches([mk(1, 2_000_000)]).map((b) => b.length), [1]);
});

test('applied push adopts the server copy, or keeps newer local typing', () => {
  const local = withChanges(makeNote('# A', t0, 'aaaaaaaa-0000-4000-8000-000000000000'), { content_md: '# A2' }, later(1));
  const sent = pendingChanges([local], new Map())[0];
  const server = { ...sent, version: 5 };
  const plan = planPushResult(sent, local, undefined, { status: 'applied', note: server });
  assert.equal(plan.note.content_md, '# A2');
  assert.equal(plan.note.version, 5);
  assert.deepEqual(plan.sync, { id: local.id, base: 5, synced: 5 });
  assert.equal('base_version' in plan.note, false);

  const typing = withChanges(local, { content_md: '# A3' }, later(2));
  const p2 = planPushResult(sent, typing, undefined, { status: 'applied', note: server });
  assert.equal(p2.note, undefined);
  assert.deepEqual(p2.sync, { id: local.id, base: 5, synced: -1 });
  assert.equal(isDirty(typing, p2.sync), true);
});

test('server_won keeps the local loser in history and never lowers the version', () => {
  const local = withChanges(withChanges(makeNote('# Mine', t0, 'aaaaaaaa-0000-4000-8000-000000000000'), { content_md: '# Mine 2' }, later(1)), { content_md: '# Mine 3' }, later(2));
  const sent = pendingChanges([local], new Map([[local.id, { id: local.id, base: 1, synced: 1 }]]))[0];
  const server = { ...sent, content_md: '# Theirs', version: 2, updated_at: later(5).toISOString() };
  const plan = planPushResult(sent, local, { base: 1, synced: 1 }, { status: 'server_won', note: server }, later(6));
  assert.equal(plan.note.content_md, '# Theirs');
  assert.equal(plan.note.version, local.version + 1);
  assert.deepEqual(plan.sync, { id: local.id, base: 2, synced: local.version + 1 });
  assert.equal(plan.history.content_md, '# Mine 3');
  assert.equal(plan.history.reason, 'conflict');

  // Typed again meanwhile: leave it for the next push.
  const typing = withChanges(local, { content_md: '# Mine 4' }, later(7));
  assert.deepEqual(planPushResult(sent, typing, undefined, { status: 'server_won', note: server }), {});

  // The winner is a delete: no history, and old history goes.
  const del = { ...server, content_md: '', title: '', deleted_at: later(5).toISOString() };
  const p3 = planPushResult(sent, local, undefined, { status: 'server_won', note: del });
  assert.equal(p3.purge, true);
  assert.equal(p3.history, undefined);
});

test('rejected push reports the error and changes nothing', () => {
  const local = makeNote('# A', t0, 'aaaaaaaa-0000-4000-8000-000000000000');
  const sent = pendingChanges([local], new Map())[0];
  assert.deepEqual(planPushResult(sent, local, undefined, { status: 'rejected', error: 'Your cloud storage is full.' }), { error: 'Your cloud storage is full.' });
});

test('pulled notes: new ones are added, clean ones updated, dirty ones left for push', () => {
  const server = { ...makeNote('# Cloud', later(3), 'eeeeeeee-0000-4000-8000-000000000000'), version: 4 };
  const added = planPulled(server, undefined, undefined);
  assert.equal(added.note.content_md, '# Cloud');
  assert.equal(added.note.version, 4);
  assert.deepEqual(added.sync, { id: server.id, base: 4, synced: 4 });

  const local = { ...makeNote('# Old', t0, server.id), version: 3 };
  const updated = planPulled(server, local, { id: server.id, base: 3, synced: 3 });
  assert.equal(updated.note.content_md, '# Cloud');
  assert.deepEqual(updated.sync, { id: server.id, base: 4, synced: 4 });

  const edited = withChanges(local, { content_md: '# Local edit' }, later(4));
  assert.deepEqual(planPulled(server, edited, { id: server.id, base: 3, synced: 3 }), {});
  assert.deepEqual(planPulled(server, local, undefined), {}, 'never-synced local copy goes through push');

  assert.deepEqual(planPulled(server, { ...local, version: 4 }, { id: server.id, base: 4, synced: 4 }), {}, 'own push echoed back');

  const del = { ...server, version: 5, content_md: '', deleted_at: later(5).toISOString() };
  const gone = planPulled(del, local, { id: server.id, base: 3, synced: 3 });
  assert.equal(gone.purge, true);
  assert.ok(gone.note.deleted_at);
});

test('mergeHistory drops versions already kept locally', () => {
  const local = [{ version: 2, updated_at: 'a', content_md: 'x', saved_at: '2026-12-20T10:00:00.000Z' }];
  const remote = [
    { version: 2, updated_at: 'a', content_md: 'x', saved_at: '2026-12-20T10:00:01.000Z' },
    { version: 3, updated_at: 'b', content_md: 'y', saved_at: '2026-12-20T11:00:00.000Z' },
  ];
  const merged = mergeHistory(local, remote);
  assert.equal(merged.length, 2);
  assert.equal(merged[0].version, 3);
});

test('read-only scopes take the server copy over local edits', () => {
  const server = { ...makeNote('# Team', t0, 'dddddddd-0000-4000-8000-000000000000'), workspace_id: 'w1', version: 4 };
  const local = { ...makeNote('# Old', t0, server.id), workspace_id: 'w1', version: 3 };
  const edited = withChanges(local, { content_md: '# Edited while I was an editor' }, later(1));
  const rec = { id: server.id, base: 3, synced: 3 };
  assert.deepEqual(planPulled(server, edited, rec), {}, 'writable scope keeps the edit for the next push');
  const plan = planPulled(server, edited, rec, true);
  assert.equal(plan.note.content_md, '# Team');
  assert.deepEqual(plan.sync, { id: server.id, base: 4, synced: 5 });
  assert.deepEqual(planPulled(server, { ...local, version: 4 }, { id: server.id, base: 4, synced: 4 }, true), {});
});

test('workspacesToDrop lists cached workspaces the account lost', () => {
  const notes = [
    { id: 'a', workspace_id: null },
    { id: 'b', workspace_id: 'w1' },
    { id: 'c', workspace_id: 'w2' },
    { id: 'd', workspace_id: 'w2' },
  ];
  assert.deepEqual(workspacesToDrop(notes, ['w1']), ['w2']);
  assert.deepEqual(workspacesToDrop(notes, ['w1', 'w2']), []);
});

test('a pin on a synced note says the text did not change', () => {
  const synced = { ...makeNote('# A', t0, 'aaaaaaaa-0000-4000-8000-000000000000'), version: 5 };
  const records = new Map([[synced.id, { id: synced.id, base: 5, synced: 5 }]]);
  const sent = (n) => pendingChanges([n], records)[0];
  const pinned = withChanges(synced, { is_pinned: true }, later(1));
  assert.equal(sent(pinned).meta_only, true);
  assert.equal('text_version' in sent(pinned), false);
  assert.equal(sent(withChanges(pinned, { is_trashed: true }, later(2))).meta_only, true);

  const edited = withChanges(pinned, { content_md: '# A2' }, later(2));
  assert.equal('meta_only' in sent(edited), false);
  assert.equal('meta_only' in sent(withChanges(edited, { is_pinned: false }, later(3))), false, 'an edit before the pin still counts');
  // Edited by an older version of the app, which kept no text_version.
  const old = { ...synced, content_md: '# old edit', version: 6 };
  assert.equal('meta_only' in sent(withChanges(old, { is_pinned: true }, later(1))), false);
  assert.equal('meta_only' in sent(tombstone(synced, later(1))), false);
  assert.equal('meta_only' in pendingChanges([pinned], new Map())[0], false, 'never synced');
});

test('a lost pin keeps no version in history', () => {
  const local = withChanges({ ...makeNote('# Old', t0, 'aaaaaaaa-0000-4000-8000-000000000000'), version: 5 }, { is_pinned: true }, later(1));
  const sent = pendingChanges([local], new Map([[local.id, { id: local.id, base: 5, synced: 5 }]]))[0];
  const server = { ...sent, content_md: '# New', version: 6 };
  assert.equal(planPushResult(sent, local, undefined, { status: 'server_won', note: server }).history, undefined);
});

test('typing on while the server stored another text keeps the old base', () => {
  const local = withChanges(makeNote('# A', t0, 'aaaaaaaa-0000-4000-8000-000000000000'), { content_md: '# A2' }, later(1));
  const sent = pendingChanges([local], new Map())[0];
  const typing = withChanges(local, { content_md: '# A3' }, later(2));
  // Claiming the new version as the base would overwrite a text nobody here has seen.
  assert.deepEqual(planPushResult(sent, typing, undefined, { status: 'applied', note: { ...sent, content_md: '# Theirs', version: 9 } }), {});
});

test('conflict notices name one note or count several', () => {
  const won = { status: 'applied', kept: true, note: { id: 'a', title: 'Plan', deleted_at: null } };
  const lost = { status: 'server_won', kept: true, note: { id: 'b', title: '', deleted_at: null } };
  assert.equal(conflictNotice([]), null);
  assert.deepEqual(conflictNotice([won]), { id: 'a', text: '"Plan" was also changed somewhere else. Your newer edit was kept; the other version is in its history.' });
  assert.deepEqual(conflictNotice([lost]), { id: 'b', text: '"Untitled" has a newer edit from somewhere else, so that one is shown. Your version is in its history.' });
  assert.deepEqual(conflictNotice([won, lost]), { id: null, text: '2 notes were also changed somewhere else. The newest edits were kept; the other versions are in each note\'s history.' });
});

test('unsyncedInWorkspaces lists workspace notes that would be lost', () => {
  const ws = (id, w, v) => ({ ...makeNote('# x', t0, id), workspace_id: w, version: v });
  const notes = [ws('aaaaaaaa-1', 'w1', 2), ws('aaaaaaaa-2', 'w1', 1), ws('aaaaaaaa-3', 'w2', 2), makeNote('# mine', t0, 'aaaaaaaa-4')];
  const rec = (id) => [id, { id, base: 1, synced: 1 }];
  const records = new Map([rec('aaaaaaaa-1'), rec('aaaaaaaa-2'), rec('aaaaaaaa-3')]);
  const spaces = [{ id: 'w1', role: 'editor' }, { id: 'w2', role: 'viewer' }];
  assert.deepEqual(unsyncedInWorkspaces(notes, records, spaces).map((n) => n.id), ['aaaaaaaa-1']);
});

test('rejected notes are summed up in one line', () => {
  assert.equal(rejectedText([]), null);
  assert.equal(rejectedText(['Too large.']), "A note couldn't sync: Too large.");
  assert.equal(rejectedText(['Too large.', 'Full.']), "2 notes couldn't sync: Too large.");
});

test('history labels say why a version was kept', () => {
  assert.equal(historyLabel('conflict'), 'replaced by a newer edit');
  assert.equal(historyLabel('restore'), 'before restore');
  assert.equal(historyLabel('ai_edit'), 'before AI edit');
  assert.equal(historyLabel('verified'), 'verified version');
  assert.equal(historyLabel('large_edit'), 'before large edit');
  assert.equal(historyLabel('edit'), '');
  assert.equal(historyLabel(undefined), '');
});
