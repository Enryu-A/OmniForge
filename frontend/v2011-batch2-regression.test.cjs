// Automated regression tests for v2.0.9 audit Batch 2 (2.4 & 2.5).
'use strict';

const fs = require('node:fs');
const assert = require('node:assert/strict');
const ts = require('typescript');

function loadTs(relPath, imports = {}) {
  const src = fs.readFileSync(__dirname + '/' + relPath, 'utf8');
  const code = ts.transpileModule(src, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText;
  const result = {};
  new Function('exports', 'require', code)(result, (id) => {
    if (Object.prototype.hasOwnProperty.call(imports, id)) return imports[id];
    throw new Error('Unexpected require: ' + id);
  });
  return result;
}

function makeDeferred() {
  let resolve;
  const promise = new Promise((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

function makeBoard(id, name, note = 'v1') {
  return {
    id,
    name,
    version: 1,
    cards: [{ id: 'c1', type: 'modify_props', config: { note } }],
    runState: { running: false },
  };
}

// 2.4: Missing/deleted board must NEVER return true from saveBoard or executeSingleSave.
async function test2_4_MissingOrDeletedBoardNeverReturnsTrue() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  let boards = [makeBoard('b1', 'Board 1'), makeBoard('b2', 'Board 2')];
  const gate1 = makeDeferred();
  const errors = [];

  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => 'b1',
    saveToBackend: async (payload) => {
      if (payload.id === 'b1') await gate1.promise;
      return { ok: true, data: payload };
    },
    onSaveError: (_b, err) => errors.push(err),
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {},
    cancelAutoSaveTimer: () => {},
  });

  // Case A: empty boardId and non-existent boardId immediately return false & report error.
  assert.equal(await sync.saveBoard('', true), false, 'empty boardId must return false');
  assert.equal(await sync.saveBoard('ghost-board', false), false, 'non-existent board must return false');
  assert.equal(errors.length, 2, 'missing board save must invoke onSaveError');

  // Case B: board b2 is queued behind in-flight b1, then removed from boards[] before its turn runs.
  sync.markDirty('b1');
  sync.markDirty('b2');
  const p1 = sync.saveBoard('b1', false);
  await Promise.resolve();
  const p2 = sync.saveBoard('b2', false);

  // Simulate b2 disappearing from local list while queued behind b1 (without clearBoard).
  boards = boards.filter((b) => b.id !== 'b2');
  gate1.resolve();

  const [ok1, ok2] = await Promise.all([p1, p2]);
  assert.equal(ok1, true, 'b1 save should succeed');
  assert.equal(ok2, false, 'queued save for deleted board b2 MUST resolve false, never true');
  assert.equal(errors.length, 3, 'deleted-while-queued board must invoke onSaveError');
}

// 2.5: Per-board auto-save timers; saving active board A does NOT cancel inactive dirty board B's timer,
// and saveAllDirtyBoards flushes both active and inactive dirty boards.
async function test2_5_InactiveDirtyBoardAutoSaveAndFlush() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  let boards = [makeBoard('b1', 'Board 1', 'b1_init'), makeBoard('b2', 'Board 2', 'b2_init')];
  let activeId = 'b1';
  const savedIds = [];
  const scheduledTimers = new Map(); // boardId -> callback
  let nextTimerId = 1;

  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => activeId,
    saveToBackend: async (payload) => {
      savedIds.push(payload.id + ':' + payload.cards[0].config.note);
      return { ok: true, data: payload };
    },
    onSaveError: () => {},
    onSaveSuccess: () => {},
    scheduleAutoSave: (boardId) => {
      scheduledTimers.set(boardId, nextTimerId++);
    },
    cancelAutoSaveTimer: (boardId) => {
      if (boardId) {
        scheduledTimers.delete(boardId);
      } else {
        scheduledTimers.clear();
      }
    },
  });

  // Inactive board b2 gets a push update while dirty -> schedules b2's own timer.
  boards[1].cards[0].config.note = 'b2_edited_offline';
  sync.markDirty('b2');
  sync.applyPushUpdate(makeBoard('b2', 'Board 2', 'b2_server_old'));
  assert.ok(scheduledTimers.has('b2'), 'inactive dirty board b2 must have its own auto-save timer scheduled');

  // Now active board b1 saves -> must cancel ONLY b1's timer, leaving b2's timer intact!
  boards[0].cards[0].config.note = 'b1_edited';
  sync.markDirty('b1');
  scheduledTimers.set('b1', nextTimerId++);
  assert.equal(await sync.saveBoard('b1', false), true);
  assert.equal(scheduledTimers.has('b1'), false, 'b1 timer should be cleared after saving b1');
  assert.equal(scheduledTimers.has('b2'), true, 'saving active b1 MUST NOT cancel inactive b2 auto-save timer');
  assert.equal(sync.isBoardDirty('b2'), true, 'b2 remains dirty until flushed');

  // Flushing all dirty boards (e.g. on app close) must persist inactive b2 as well.
  const flushed = await sync.saveAllDirtyBoards(true);
  assert.equal(flushed, true);
  assert.equal(sync.isBoardDirty('b2'), false);
  assert.deepEqual(savedIds, ['b1:b1_edited', 'b2:b2_edited_offline']);
}

(async () => {
  await test2_4_MissingOrDeletedBoardNeverReturnsTrue();
  await test2_5_InactiveDirtyBoardAutoSaveAndFlush();
  console.log('v2.0.11 Batch 2 frontend regression tests PASSED (2.4 - 2.5)');
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
