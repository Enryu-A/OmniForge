// Automated regression tests for v2.0.9 audit Batch 4 (4.1 - 4.3).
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

// 4.1: Deleted board tombstone blocks resurrection from slow list response, delayed push, and single-card merge.
async function test4_1_DeletedBoardTombstonePreventsResurrection() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  let boards = [makeBoard('b1', 'Board 1'), makeBoard('b2', 'Board 2')];

  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => 'b2',
    saveToBackend: async (payload) => ({ ok: true, data: payload }),
    onSaveError: () => {},
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {},
    cancelAutoSaveTimer: () => {},
  });

  // Start slow list fetch BEFORE b1 is deleted.
  const listVer = sync.beginListFetch();

  // Delete b1 and record tombstone.
  sync.markDeleted('b1');
  boards = boards.filter((b) => b.id !== 'b1');
  assert.equal(sync.isDeleted('b1'), true);

  // Slow list response arrives still containing b1 (both force=false and force=true).
  sync.applyListResponse(listVer, [makeBoard('b1', 'Board 1'), makeBoard('b2', 'Board 2')], false);
  assert.equal(
    boards.some((b) => b.id === 'b1'),
    false,
    'deleted board b1 MUST NOT resurrect on stale applyListResponse(force=false)',
  );

  sync.applyListResponse(listVer, [makeBoard('b1', 'Board 1'), makeBoard('b2', 'Board 2')], true);
  assert.equal(
    boards.some((b) => b.id === 'b1'),
    false,
    'deleted board b1 MUST NOT resurrect even on applyListResponse(force=true)',
  );

  // Delayed porting:updated push arrives for b1.
  sync.applyPushUpdate(makeBoard('b1', 'Board 1', 'delayed_push'));
  assert.equal(
    boards.some((b) => b.id === 'b1'),
    false,
    'deleted board b1 MUST NOT resurrect on delayed applyPushUpdate',
  );

  // Delayed single-card import merge arrives for b1.
  const added = sync.mergeImportedSingleCard('b1', makeBoard('b1', 'Board 1', 'late_import'), 0);
  assert.equal(added, 0);
  assert.equal(
    boards.some((b) => b.id === 'b1'),
    false,
    'deleted board b1 MUST NOT resurrect on mergeImportedSingleCard',
  );
}

// 4.2: Leaving porting zone via IDE right-inspector [data-ide-jump-tool] / tree awaits switchZone
// and blocks navigation + projectTab mutation when saving dirty porting board fails.
async function test4_2_IdeJumpToolAwaitsPortingSaveAndBlocksOnFailure() {
  const { bindIdePanelEvents } = loadTs('src/ide/idePanels.ts', {
    '../bridge/backend': { Backend: {} },
    '../ui/catalog': {},
    '../ui/format': {
      NAV_ICONS: {},
      esc: (s) => String(s ?? ''),
      formatBytes: (n) => String(n),
      outputFormatLabel: (s) => String(s ?? ''),
      sourceBadgeHtml: () => '',
    },
    '../zones/porting': { renderPortingCardInspectorHtml: () => '' },
  });

  const jumpHandlers = [];
  const fakeJumpBtn = {
    dataset: { ideJumpTool: 'edit:mod-prop' },
    addEventListener: (ev, fn) => {
      if (ev === 'click') jumpHandlers.push(fn);
    },
  };
  const fakeRoot = {
    querySelector: () => null,
    querySelectorAll: (sel) => (sel === '[data-ide-jump-tool]' ? [fakeJumpBtn] : []),
  };

  let saveShouldSucceed = false;
  let saveCalled = 0;
  const fakeApp = {
    activeZone: 'porting',
    projectTab: 'overview',
    activeToolByTab: { edit: 'mod-debloat' },
    renderCount: 0,
    switchZone: async (zone) => {
      saveCalled++;
      if (!saveShouldSucceed) return false;
      fakeApp.activeZone = zone;
      return true;
    },
    render: () => {
      fakeApp.renderCount++;
    },
  };

  bindIdePanelEvents(fakeApp, fakeRoot);
  assert.equal(jumpHandlers.length, 1);

  // Case 1: Save fails -> switchZone returns false -> must stay in porting and NOT mutate projectTab/tool.
  await jumpHandlers[0]();
  assert.equal(saveCalled, 1);
  assert.equal(fakeApp.activeZone, 'porting', 'failed save must block leaving porting zone');
  assert.equal(fakeApp.projectTab, 'overview', 'failed save must NOT mutate projectTab');
  assert.equal(fakeApp.activeToolByTab.edit, 'mod-debloat', 'failed save must NOT mutate activeToolByTab');

  // Case 2: Save succeeds -> switches to projects and sets tab/tool.
  saveShouldSucceed = true;
  await jumpHandlers[0]();
  assert.equal(saveCalled, 2);
  assert.equal(fakeApp.activeZone, 'projects');
  assert.equal(fakeApp.projectTab, 'edit');
  assert.equal(fakeApp.activeToolByTab.edit, 'mod-prop');
}

// 4.3: Remote payload extract and porting delete board are guarded by app.busyOps across re-renders.
async function test4_3_RemotePayloadExtractAndDeleteBoardBusyGuard() {
  const { ExclusiveOpGuard } = loadTs('src/portingSync.ts');
  const gate = makeDeferred();
  let extractCalls = 0;
  let extractUnpackCalls = 0;

  const { bindProjectsWorkbenchEvents } = loadTs('src/zones/projectsWorkbench.ts', {
    '../bridge/backend': {
      Backend: {
        extractRemotePayloadPartitions: async () => {
          extractCalls++;
          await gate.promise;
          return { ok: true, data: {} };
        },
        extractAndUnpackRemotePayload: async () => {
          extractUnpackCalls++;
          await gate.promise;
          return { ok: true, data: {} };
        },
      },
    },
    '../ui/format': {
      esc: (s) => String(s ?? ''),
      formatBytes: (n) => String(n),
      renderLiveTaskBanner: () => '',
      renderROMInfoSummary: () => '',
      taskStatusLabel: (s) => s,
    },
    '../ui/avbRenderers': {
      renderAVBOverview: () => '',
      renderFastbootBaseline: () => '',
      renderFastbootProjectBaseline: () => '',
      renderHashAudit: () => '',
      renderTrustAudit: () => '',
    },
    '../ui/components': {
      renderEmptyState: () => '',
      renderTaskProgressBar: () => '',
    },
  });

  const busyOps = new ExclusiveOpGuard();
  const listeners = {};
  const fakeRoot = {
    querySelector: (sel) => ({
      addEventListener: (ev, fn) => {
        listeners[sel + ':' + ev] = fn;
      },
    }),
    querySelectorAll: () => [],
  };

  let busySeenDuringRender = false;
  const fakeApp = {
    busyOps,
    payloadRemoteUrl: 'https://example.com/ota.zip',
    payloadRemoteSelectedParts: new Set(['boot']),
    payloadXZToolPath: '',
    unpackOutputRoot: 'C:/out',
    state: { settings: { paths: { projectsDir: 'C:/out' } } },
    showError: () => {},
    showNotice: () => {},
    render: () => {
      if (busyOps.isBusy('payload:remote-extract')) {
        busySeenDuringRender = true;
      }
    },
  };

  bindProjectsWorkbenchEvents(fakeApp, fakeRoot);
  const p1 = listeners['[data-action="payload-remote-extract"]:click']();
  await Promise.resolve();
  assert.equal(busyOps.isBusy('payload:remote-extract'), true, 'payload:remote-extract must be marked busy in flight');
  assert.equal(busySeenDuringRender, true, 'render() should observe busyOps.isBusy for button disabled state');

  // Re-click both extract and extract-unpack while first request is still in flight (simulating rapid clicks / re-render).
  const p2 = listeners['[data-action="payload-remote-extract"]:click']();
  const p3 = listeners['[data-action="payload-remote-extract-unpack"]:click']();
  gate.resolve();
  await Promise.all([p1, p2, p3]);

  assert.equal(extractCalls, 1, 'rapid re-clicks must NOT submit duplicate remote extract RPCs');
  assert.equal(extractUnpackCalls, 0, 'mutual exclusion must block extract-unpack while extract is submitting');
  assert.equal(busyOps.isBusy('payload:remote-extract'), false, 'busy flag must clear after completion');

  // Verify main.ts source uses busyOps.run('porting:delete-board') and markDeleted, and no direct activeZone= outside switchZone.
  const mainSrc = fs.readFileSync(__dirname + '/src/main.ts', 'utf8');
  assert.ok(mainSrc.includes("this.busyOps.run('porting:delete-board'"), 'deleteActivePortingBoard must use busyOps');
  assert.ok(
    mainSrc.includes('this.portingSync.markDeleted(active.id)'),
    'deleteActivePortingBoard must record tombstone',
  );
  const directActiveZoneWrites = (mainSrc.match(/this\.activeZone\s*=(?!=)/g) || []).length;
  // Exactly 2 occurrences: field initializer (`public activeZone: NavZone = 'projects'`) is not matched by `this.activeZone =`,
  // so only `this.activeZone = zone;` inside switchZone() should exist!
  assert.equal(
    directActiveZoneWrites,
    1,
    `expected exactly 1 'this.activeZone =' assignment (inside switchZone), found ${directActiveZoneWrites}`,
  );
}

(async () => {
  await test4_1_DeletedBoardTombstonePreventsResurrection();
  await test4_2_IdeJumpToolAwaitsPortingSaveAndBlocksOnFailure();
  await test4_3_RemotePayloadExtractAndDeleteBoardBusyGuard();
  console.log('v2.0.13 Batch 4 frontend regression tests PASSED (4.1 - 4.3)');
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
