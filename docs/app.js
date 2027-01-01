(() => {
  "use strict";

  const DATA = window.COMPARISON_DATA;
  if (!DATA) {
    document.body.innerHTML =
      '<div style="padding:32px;font-family:monospace;color:#f87171;">Missing window.COMPARISON_DATA (run `cd demo && go run ./tools/gencompare` to generate docs/data.js).</div>';
    return;
  }

  // =========================================================================
  // STATE
  // =========================================================================
  const state = {
    activeTab: "evolution",
    stepIndex: 0,
    fileFilter: "all", // "all" | "changed" | "prod" | "test"
    diffLayout: "split", // "split" | "conventional" | "godi"
    diffMode: "single", // "single" | "all"
    selectedFile: {
      conventional: null,
      godi: null,
    },
    fullFile: {}, // `${stepIndex}:${side}:${path}` -> boolean
    expandedGaps: {}, // `${stepIndex}:${side}:${path}` -> Set<string>
    featureTestIdx: 0, // 0..6 -> Steps 1..7
    traceIndex: 0, // default to webhook-git-tag
    selectedDagNode: null,
  };

  const IO_CARDS = [
    { key: "artifactsLookup", kind: "HTTP+JSON", name: "Artifacts API" },
    { key: "vulnLookup", kind: "HTTP+JSON", name: "Vuln Scanner" },
    { key: "keystoreVerify", kind: "fs.FS + Ed25519", name: "Keystore Verify" },
    { key: "directoryAuthor", kind: "HTTP+JSON", name: "Dir: Author" },
    { key: "directoryEmail", kind: "HTTP+JSON", name: "Dir: Email" },
    { key: "directoryTicket", kind: "HTTP+JSON", name: "Dir: Ticket Env" },
    { key: "gitCommit", kind: "exec: git show", name: "Git Repo CLI" },
    { key: "freezeFileRead", kind: "fs.FS (live)", name: "freeze.json" },
    { key: "ledgerCommit", kind: "JSONL append", name: "Promo Ledger" },
  ];

  // =========================================================================
  // HELPERS
  // =========================================================================
  function esc(str) {
    return String(str)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function currentStep() {
    return DATA.steps[state.stepIndex];
  }

  function currentTrace() {
    return DATA.traces[state.traceIndex];
  }

  function switchTab(target) {
    state.activeTab = target;
    document.querySelectorAll(".nav-tab").forEach((b) => {
      const isAct = b.getAttribute("data-tab") === target;
      b.classList.toggle("active", isAct);
      b.setAttribute("aria-selected", String(isAct));
    });
    document.querySelectorAll(".tab-panel").forEach((p) => {
      p.classList.toggle("active", p.id === "tab-" + target);
    });
  }

  function pickDefaultFile(track) {
    const changed = track.files.filter((f) => f.status !== "untouched");
    if (changed.length === 0) return null;
    const modProd = changed.find((f) => !f.isTest && f.status === "modified");
    if (modProd) return modProd.path;
    const addProd = changed.find((f) => !f.isTest && f.status === "added");
    if (addProd) return addProd.path;
    return changed[0].path;
  }

  function selectStep(idx) {
    state.stepIndex = Math.max(0, Math.min(DATA.steps.length - 1, idx));
    const step = currentStep();
    state.selectedFile.conventional = pickDefaultFile(step.conventional);
    state.selectedFile.godi = pickDefaultFile(step.godi);
    renderEvolution();
  }

  // =========================================================================
  // THEME & TABS
  // =========================================================================
  function initTheme() {
    const btn = document.getElementById("theme-toggle");
    let saved = "dark";
    try {
      saved = localStorage.getItem("godi-compare-theme") || "dark";
    } catch (_) {}
    applyTheme(saved);

    btn.addEventListener("click", () => {
      const next = document.documentElement.getAttribute("data-theme") === "dark" ? "light" : "dark";
      applyTheme(next);
      try {
        localStorage.setItem("godi-compare-theme", next);
      } catch (_) {}
    });
  }

  function applyTheme(theme) {
    document.documentElement.setAttribute("data-theme", theme);
    const btn = document.getElementById("theme-toggle");
    btn.textContent = theme === "dark" ? "Light mode" : "Dark mode";
  }

  function initTabs() {
    document.querySelectorAll(".nav-tab").forEach((btn) => {
      btn.addEventListener("click", () => switchTab(btn.getAttribute("data-tab")));
    });

    document.addEventListener("keydown", (e) => {
      if (state.activeTab !== "evolution") return;
      if (e.target && (e.target.tagName === "INPUT" || e.target.tagName === "TEXTAREA")) return;
      if (e.key === "ArrowRight") selectStep(state.stepIndex + 1);
      if (e.key === "ArrowLeft") selectStep(state.stepIndex - 1);
    });
  }

  // =========================================================================
  // TAB 1: STEP-BY-STEP EVOLUTION
  // =========================================================================
  function initEvolutionControls() {
    const filterBar = document.getElementById("file-filter-pills");
    filterBar.addEventListener("click", (e) => {
      const btn = e.target.closest("button[data-filter]");
      if (!btn) return;
      state.fileFilter = btn.getAttribute("data-filter");
      filterBar.querySelectorAll("button").forEach((b) => {
        b.classList.toggle("active", b === btn);
      });
      renderEvolution();
    });

    const layoutCtrl = document.getElementById("diff-layout-controls");
    layoutCtrl.addEventListener("click", (e) => {
      const btn = e.target.closest("button[data-layout]");
      if (!btn) return;
      state.diffLayout = btn.getAttribute("data-layout");
      renderDiffWorkspace();
    });

    const modeCtrl = document.getElementById("diff-mode-controls");
    modeCtrl.addEventListener("click", (e) => {
      const btn = e.target.closest("button[data-mode]");
      if (!btn) return;
      state.diffMode = btn.getAttribute("data-mode");
      renderDiffWorkspace();
    });
  }

  function renderEvolution() {
    renderTimeline();
    renderStepBrief();
    renderTrackPanel("conventional", "panel-conv", "Conventional Go (demo/conventional/)");
    renderTrackPanel("godi", "panel-godi", "godi Data Graph (demo/gatekeeper/)");
    renderDiffWorkspace();
  }

  function renderDiffWorkspace() {
    const step = currentStep();
    const titleEl = document.getElementById("diff-workspace-title");
    if (titleEl) {
      titleEl.textContent = `Real Git Diffs — ${step.shortTitle}`;
    }

    document.querySelectorAll("#diff-layout-controls button[data-layout]").forEach((b) => {
      b.classList.toggle("active", b.getAttribute("data-layout") === state.diffLayout);
    });
    document.querySelectorAll("#diff-mode-controls button[data-mode]").forEach((b) => {
      b.classList.toggle("active", b.getAttribute("data-mode") === state.diffMode);
    });

    const splitEl = document.getElementById("diff-split");
    splitEl.classList.toggle("layout-single", state.diffLayout !== "split");

    const convBox = document.getElementById("diff-conv");
    const godiBox = document.getElementById("diff-godi");
    convBox.classList.toggle("is-hidden", state.diffLayout === "godi");
    godiBox.classList.toggle("is-hidden", state.diffLayout === "conventional");

    renderDiffBox("conventional", "diff-conv", "Conventional Go");
    renderDiffBox("godi", "diff-godi", "godi");
  }

  function focusDiffPane(side, shouldScroll) {
    const targetId = window.innerWidth <= 700 || state.diffLayout !== "split" ? (side === "godi" ? "diff-godi" : "diff-conv") : "diff-workspace";
    const paneEl = document.getElementById(side === "godi" ? "diff-godi" : "diff-conv");
    const scrollEl = document.getElementById(targetId);

    if (shouldScroll && scrollEl) {
      const rect = scrollEl.getBoundingClientRect();
      if (rect.top > window.innerHeight * 0.65 || rect.bottom < 80) {
        scrollEl.scrollIntoView({ behavior: "smooth", block: "start" });
      }
    }
    if (paneEl) {
      paneEl.classList.remove("pulse-focus");
      void paneEl.offsetWidth;
      paneEl.classList.add("pulse-focus");
      setTimeout(() => paneEl.classList.remove("pulse-focus"), 700);
    }
  }

  function renderTimeline() {
    const el = document.getElementById("step-timeline");
    el.innerHTML = DATA.steps
      .map((s, idx) => {
        const active = idx === state.stepIndex ? "active" : "";
        const badgeCls = s.winnerSide === "conventional" ? "badge-conv" : "badge-godi";
        const label = s.stepLabel || `Step ${s.index}`;
        return `
          <button class="step-btn ${active}" data-step="${idx}" type="button">
            <div class="step-kicker">
              <span>${esc(label)}</span>
              <span>${s.godi.commitSHA} / ${s.conventional.commitSHA}</span>
            </div>
            <div class="step-name">${esc(s.shortTitle.replace(/^Step [\d.]+:\s*/, ""))}</div>
            <div class="step-badge ${badgeCls}">${esc(s.winnerBadge)}</div>
          </button>
        `;
      })
      .join("");

    el.querySelectorAll("button[data-step]").forEach((btn) => {
      btn.addEventListener("click", () => selectStep(Number(btn.getAttribute("data-step"))));
    });
  }

  function renderStepBrief() {
    const s = currentStep();
    const takeawayCls = s.winnerSide === "conventional" ? "conv-wins" : "godi-wins";
    const stepLabel = s.stepLabel || `Step ${s.index}`;
    const ftIdx = (DATA.testability?.featureTests || []).findIndex(
      (ft) => (ft.stepLabel || `Step ${ft.stepIndex}`) === stepLabel,
    );
    const jumpBtn =
      ftIdx >= 0
        ? `<div style="margin-top:10px;"><button class="btn btn-sm active" id="jump-to-step-test" type="button">Compare how ${esc(stepLabel)} is unit-tested &rarr;</button></div>`
        : "";
    const el = document.getElementById("step-brief");
    el.innerHTML = `
      <div>
        <h2>${esc(s.title)}</h2>
        <p class="step-req"><strong>Requirement:</strong> ${esc(s.requirement)}</p>
        <div class="takeaway-box ${takeawayCls}">
          <strong>Honest Engineering Takeaway</strong>
          ${esc(s.honestTakeaway)}
        </div>
        ${jumpBtn}
      </div>
      <div class="highlights-grid">
        <div class="highlight-card">
          <h4><i class="dot dot-conv"></i> Conventional Go</h4>
          <ul>${s.highlightsConv.map((h) => `<li>${esc(h)}</li>`).join("")}</ul>
        </div>
        <div class="highlight-card">
          <h4><i class="dot dot-godi"></i> godi</h4>
          <ul>${s.highlightsGodi.map((h) => `<li>${esc(h)}</li>`).join("")}</ul>
        </div>
      </div>
    `;

    const jumpEl = document.getElementById("jump-to-step-test");
    if (jumpEl && ftIdx >= 0) {
      jumpEl.addEventListener("click", () => {
        state.featureTestIdx = ftIdx;
        renderTestingTab();
        switchTab("testing");
      });
    }
  }

  function filterFiles(files) {
    switch (state.fileFilter) {
      case "changed":
        return files.filter((f) => f.status !== "untouched");
      case "prod":
        return files.filter((f) => !f.isTest);
      case "test":
        return files.filter((f) => f.isTest);
      default:
        return files;
    }
  }

  function renderTrackPanel(side, containerId, heading) {
    const step = currentStep();
    const track = step[side];
    const m = track.metrics;
    const isBaseline = step.index === 0;

    const prevUnitTests = Math.max(1, m.totalUnitTestFiles - m.newUnitTestFiles);
    const untouchedUnit = Math.max(0, prevUnitTests - m.existingUnitTestsModified);
    const untouchedPct = Math.round((untouchedUnit / prevUnitTests) * 100);

    const unitPreservedVal = isBaseline
      ? `${m.newUnitTestFiles} isolated`
      : `${untouchedUnit} / ${prevUnitTests}`;
    const unitPreservedSub = isBaseline
      ? "initial test suite"
      : `${untouchedPct}% untouched (${m.existingUnitTestsModified} mod)`;

    const unitKpiClass = isBaseline
      ? ""
      : untouchedPct >= 90
        ? "kpi-good"
        : untouchedPct === 0
          ? "kpi-warn"
          : "";

    const collabText = side === "godi" ? step.collabTestGodi : step.collabTestConv;
    const collabKpiClass = side === "godi" ? "kpi-good" : "kpi-warn";

    const visibleFiles = filterFiles(track.files);
    const changedVisible = visibleFiles.filter((f) => f.status !== "untouched");
    const untouchedVisible = visibleFiles.filter((f) => f.status === "untouched");
    const selectedPath = state.selectedFile[side];

    const renderChip = (f) => {
      const clickable = f.status !== "untouched";
      const isSel = clickable && selectedPath === f.path ? "selected" : "";
      const tag =
        f.status === "added"
          ? `+${f.added}`
          : f.status === "modified"
            ? `+${f.added}/-${f.removed}`
            : `${f.lines}L`;
      return `
        <span class="file-chip status-${f.status} ${clickable ? "clickable" : ""} ${isSel}"
              data-side="${side}" data-path="${esc(f.path)}"
              title="${esc(f.path)} (${f.status}, ${f.lines} lines)">
          ${esc(f.name)}
          <span class="tag">${tag}</span>
        </span>
      `;
    };

    const changedHTML = changedVisible.map(renderChip).join("");
    const untouchedHTML = untouchedVisible.map(renderChip).join("");

    let filesSectionsHTML = "";
    if (visibleFiles.length === 0) {
      filesSectionsHTML = '<span style="color:var(--text-dim);font-size:0.82rem;">No files match filter.</span>';
    } else {
      const parts = [];
      if (changedVisible.length > 0) {
        parts.push(`
          <div>
            <div class="file-section-label">
              <span>Changed (${changedVisible.length})</span>
              <span style="font-weight:500;text-transform:none;letter-spacing:0;">click to view diff &darr;</span>
            </div>
            <div class="file-grid">${changedHTML}</div>
          </div>
        `);
      }
      if (untouchedVisible.length > 0) {
        parts.push(`
          <div class="${changedVisible.length > 0 ? "file-section-divider" : ""}">
            <div class="file-section-label">
              <span>Untouched (${untouchedVisible.length} &middot; 0 lines changed)</span>
            </div>
            <div class="file-grid file-grid-untouched">${untouchedHTML}</div>
          </div>
        `);
      }
      filesSectionsHTML = `<div class="file-sections">${parts.join("")}</div>`;
    }

    const dotCls = side === "godi" ? "dot-godi" : "dot-conv";
    const el = document.getElementById(containerId);
    el.innerHTML = `
      <div class="track-head">
        <h3><i class="dot ${dotCls}"></i> ${esc(heading)}</h3>
        <span class="commit-pill" title="${esc(track.commitMessage)}">${esc(track.commitSHA)} &middot; cov ${esc(m.coverage)}</span>
      </div>
      <div class="kpi-grid">
        <div class="kpi ${unitKpiClass}">
          <div class="kpi-label">${isBaseline ? "Unit Test Files" : "Unit Tests Preserved"}</div>
          <div class="kpi-val">${unitPreservedVal}</div>
          <div class="kpi-sub">${unitPreservedSub}</div>
        </div>
        <div class="kpi ${collabKpiClass}">
          <div class="kpi-label">Collaborators / Test</div>
          <div class="kpi-val" style="font-size:0.86rem;line-height:1.25;">${esc(collabText)}</div>
          <div class="kpi-sub">${side === "godi" ? "mock-free fx unit test" : step.index >= 7 ? "mock interfaces & stubs" : "full service harness"}</div>
        </div>
        <div class="kpi">
          <div class="kpi-label">Prod Diff</div>
          <div class="kpi-val">+${m.prodLinesAdded} / -${m.prodLinesRemoved}</div>
          <div class="kpi-sub">${isBaseline ? `${m.newProdFiles} baseline files` : `${m.existingProdModified} existing mod · ${m.newProdFiles} new`}</div>
        </div>
        <div class="kpi">
          <div class="kpi-label">Package Size</div>
          <div class="kpi-val">${m.totalProdLines} LOC</div>
          <div class="kpi-sub">${m.totalProdFiles} prod &middot; ${m.totalTestFiles} test</div>
        </div>
      </div>
      ${filesSectionsHTML}
    `;

    el.querySelectorAll(".file-chip.clickable").forEach((chip) => {
      chip.addEventListener("click", () => {
        const clickedPath = chip.getAttribute("data-path");
        state.selectedFile[side] = clickedPath;
        if (state.diffLayout !== "split" && state.diffLayout !== side) {
          state.diffLayout = side;
        }
        renderEvolution();
        if (state.diffMode === "all") {
          scrollPaneToFile(side, clickedPath);
        }
        focusDiffPane(side, true);
      });
    });
  }

  function changedFilesForDiff(track) {
    const filteredChanged = filterFiles(track.files).filter((f) => f.status !== "untouched");
    if (filteredChanged.length > 0) return filteredChanged;
    return track.files.filter((f) => f.status !== "untouched");
  }

  function diffFileKey(side, path) {
    return `${state.stepIndex}:${side}:${path}`;
  }

  function parseUnifiedDiff(diffText) {
    const rawLines = (diffText || "").split("\n");
    if (rawLines.length > 0 && rawLines[rawLines.length - 1] === "") {
      rawLines.pop();
    }

    let oldLn = 0;
    let newLn = 0;
    const rows = [];

    for (const line of rawLines) {
      if (
        line.startsWith("diff --git") ||
        line.startsWith("index ") ||
        line.startsWith("new file mode") ||
        line.startsWith("deleted file mode") ||
        line.startsWith("--- ") ||
        line.startsWith("+++ ")
      ) {
        continue;
      }
      if (line.startsWith("@@")) {
        const m = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
        if (m) {
          oldLn = Number(m[1]);
          newLn = Number(m[2]);
        }
        rows.push({ type: "hunk", text: line });
        continue;
      }
      if (line.startsWith("\\ No newline")) {
        rows.push({ type: "meta", text: line });
        continue;
      }
      if (line.startsWith("+")) {
        rows.push({ type: "add", oldLn: null, newLn: newLn++, text: line.slice(1) });
        continue;
      }
      if (line.startsWith("-")) {
        rows.push({ type: "del", oldLn: oldLn++, newLn: null, text: line.slice(1) });
        continue;
      }
      const text = line.startsWith(" ") ? line.slice(1) : line;
      rows.push({ type: "ctx", oldLn: oldLn++, newLn: newLn++, text });
    }

    return rows;
  }

  function renderDiffRow(r) {
    if (r.type === "hunk" || r.type === "meta") {
      return `<div class="diff-row hunk">${esc(r.text)}</div>`;
    }
    if (r.type === "add") {
      return `<div class="diff-row add"><span class="diff-ln"></span><span class="diff-ln">${r.newLn}</span><span class="diff-sign">+</span><span class="diff-code">${esc(r.text)}</span></div>`;
    }
    if (r.type === "del") {
      return `<div class="diff-row del"><span class="diff-ln">${r.oldLn}</span><span class="diff-ln"></span><span class="diff-sign">-</span><span class="diff-code">${esc(r.text)}</span></div>`;
    }
    return `<div class="diff-row"><span class="diff-ln">${r.oldLn}</span><span class="diff-ln">${r.newLn}</span><span class="diff-sign"> </span><span class="diff-code">${esc(r.text)}</span></div>`;
  }

  function renderFileDiff(file, fileKey) {
    const rows = parseUnifiedDiff(file.diff);

    // Added files already show 100% of lines; no context folding needed.
    if (file.status !== "modified") {
      return {
        html: rows.map(renderDiffRow).join(""),
        canExpandFull: false,
        isFullyExpanded: true,
      };
    }

    // For modified files (stored with full -U99999 context), fold unchanged
    // runs outside ±3 lines of any edit into clickable GitHub-style expanders.
    const codeRows = rows.filter((r) => r.type !== "hunk");
    const CONTEXT = 3;
    const keep = new Array(codeRows.length).fill(false);

    for (let i = 0; i < codeRows.length; i++) {
      if (codeRows[i].type === "add" || codeRows[i].type === "del" || codeRows[i].type === "meta") {
        const lo = Math.max(0, i - CONTEXT);
        const hi = Math.min(codeRows.length - 1, i + CONTEXT);
        for (let j = lo; j <= hi; j++) {
          keep[j] = true;
        }
      }
    }

    // Group contiguous hidden context ranges; avoid collapsing tiny 1–2 line gaps.
    const gaps = [];
    let i = 0;
    while (i < codeRows.length) {
      if (!keep[i]) {
        let j = i;
        while (j < codeRows.length && !keep[j]) j++;
        if (j - i >= 3) {
          gaps.push({ start: i, end: j - 1, id: `${i}-${j - 1}` });
        } else {
          for (let k = i; k < j; k++) keep[k] = true;
        }
        i = j;
      } else {
        i++;
      }
    }

    const canExpandFull = gaps.length > 0;
    const expandedSet = state.expandedGaps[fileKey] || new Set();
    const allGapsOpened = canExpandFull && gaps.every((g) => expandedSet.has(g.id));
    const isFullyExpanded = !canExpandFull || Boolean(state.fullFile[fileKey]) || allGapsOpened;

    if (isFullyExpanded) {
      return {
        html: codeRows.map(renderDiffRow).join(""),
        canExpandFull,
        isFullyExpanded: true,
      };
    }

    const gapByStart = new Map(gaps.map((g) => [g.start, g]));
    const htmlParts = [];
    for (let idx = 0; idx < codeRows.length; ) {
      const gap = gapByStart.get(idx);
      if (gap && !expandedSet.has(gap.id)) {
        const count = gap.end - gap.start + 1;
        const firstLn = codeRows[gap.start].newLn || codeRows[gap.start].oldLn;
        const lastLn = codeRows[gap.end].newLn || codeRows[gap.end].oldLn;
        const rangeLabel = firstLn && lastLn ? `lines ${firstLn}–${lastLn}` : "";
        htmlParts.push(`
          <button type="button" class="diff-expander" data-expand-file="${esc(fileKey)}" data-expand-gap="${esc(gap.id)}" title="Show these ${count} unchanged lines">
            <span class="diff-expander-icon">&#8597;</span>
            <span>Expand ${count} unchanged lines</span>
            ${rangeLabel ? `<span class="diff-expander-range">(${esc(rangeLabel)})</span>` : ""}
          </button>
        `);
        idx = gap.end + 1;
        continue;
      }
      htmlParts.push(renderDiffRow(codeRows[idx]));
      idx++;
    }

    return {
      html: htmlParts.join(""),
      canExpandFull,
      isFullyExpanded: false,
    };
  }

  function scrollPaneToFile(side, path) {
    const box = document.getElementById(side === "godi" ? "diff-godi" : "diff-conv");
    if (!box) return;
    const section = Array.from(box.querySelectorAll("[data-file-section]")).find(
      (el) => el.getAttribute("data-file-section") === path,
    );
    const body = box.querySelector(".diff-body");
    if (section && body) {
      const top = section.getBoundingClientRect().top - body.getBoundingClientRect().top + body.scrollTop;
      body.scrollTo({ top, behavior: "smooth" });
    }
  }

  function renderDiffBox(side, containerId, label) {
    const step = currentStep();
    const track = step[side];
    const changed = changedFilesForDiff(track);
    const box = document.getElementById(containerId);
    const dotCls = side === "godi" ? "dot-godi" : "dot-conv";
    const isExpanded = state.diffLayout === side;

    if (changed.length === 0) {
      const emptyNote =
        side === "godi" && step.id === "step-6-5"
          ? "0 files changed in godi — every Source node was already an isolated, unit-testable fx module from Step 0."
          : `No changed files in ${label} for this step.`;
      box.innerHTML = `
        <div class="diff-pane-bar">
          <div class="diff-pane-id">
            <i class="dot ${dotCls}"></i>
            <span>${esc(label)}</span>
            <span class="diff-pane-sha">${esc(track.commitSHA)}</span>
            <span style="font-size:0.74rem;font-weight:500;color:#94a3b8;">0 changed files</span>
          </div>
        </div>
        <div class="diff-empty">${esc(emptyNote)}</div>
      `;
      return;
    }

    let idx = changed.findIndex((f) => f.path === state.selectedFile[side]);
    if (idx < 0) {
      idx = 0;
      state.selectedFile[side] = changed[0].path;
    }
    const file = changed[idx];

    const tabsHTML = changed
      .map((f) => {
        const isAct = f.path === file.path ? "active" : "";
        const stat = f.status === "added" ? `+${f.added}` : `+${f.added}/-${f.removed}`;
        return `
          <button type="button" class="diff-file-tab ${isAct}" data-tab-path="${esc(f.path)}" title="${esc(f.path)}">
            <span class="tab-dot ${esc(f.status)}"></span>
            <span>${esc(f.name)}</span>
            <span class="tab-stat">${stat}</span>
          </button>
        `;
      })
      .join("");

    let bodyHTML = "";
    if (state.diffMode === "all") {
      const sections = changed
        .map((f) => {
          const fKey = diffFileKey(side, f.path);
          const rendered = renderFileDiff(f, fKey);
          const fullBtn = rendered.canExpandFull
            ? `<button type="button" class="${rendered.isFullyExpanded ? "is-active" : ""}" data-toggle-full="${esc(fKey)}" title="${rendered.isFullyExpanded ? "Collapse unchanged context back to diff hunks" : "Expand entire file with diff highlights"}">${rendered.isFullyExpanded ? "Diff only" : "Full file"}</button>`
            : "";
          return `
            <div data-file-section="${esc(f.path)}">
              <div class="diff-box-head sticky-file-head">
                <div class="diff-file-title">
                  <span class="diff-status-pill ${esc(f.status)}">${esc(f.status)}</span>
                  <span>${esc(f.path)}</span>
                  <span class="diff-stat-add">+${f.added}</span>
                  <span class="diff-stat-del">-${f.removed}</span>
                </div>
                ${fullBtn ? `<div class="diff-nav">${fullBtn}</div>` : ""}
              </div>
              ${rendered.html}
            </div>
          `;
        })
        .join("");
      bodyHTML = `<div class="diff-body diff-body-all">${sections}</div>`;
    } else {
      const fKey = diffFileKey(side, file.path);
      const rendered = renderFileDiff(file, fKey);
      const fullBtn = rendered.canExpandFull
        ? `<button type="button" class="${rendered.isFullyExpanded ? "is-active" : ""}" data-toggle-full="${esc(fKey)}" title="${rendered.isFullyExpanded ? "Collapse unchanged context back to diff hunks" : "Expand entire file with diff highlights"}">${rendered.isFullyExpanded ? "Diff only" : "Full file"}</button>`
        : "";
      bodyHTML = `
        <div class="diff-box-head">
          <div class="diff-file-title">
            <span class="diff-status-pill ${esc(file.status)}">${esc(file.status)}</span>
            <span>${esc(file.path)}</span>
            <span class="diff-stat-add">+${file.added}</span>
            <span class="diff-stat-del">-${file.removed}</span>
          </div>
          <div class="diff-nav">
            ${fullBtn}
            <span style="font-size:0.72rem;color:#94a3b8;font-family:var(--font-mono);">${idx + 1}/${changed.length}</span>
            <button type="button" data-dir="-1" title="Previous changed file">&larr;</button>
            <button type="button" data-dir="1" title="Next changed file">&rarr;</button>
          </div>
        </div>
        <div class="diff-body">${rendered.html}</div>
      `;
    }

    box.innerHTML = `
      <div class="diff-pane-bar">
        <div class="diff-pane-id">
          <i class="dot ${dotCls}"></i>
          <span>${esc(label)}</span>
          <span class="diff-pane-sha">${esc(track.commitSHA)}</span>
          <span style="font-size:0.74rem;font-weight:500;color:#94a3b8;">${changed.length} changed file${changed.length === 1 ? "" : "s"}</span>
        </div>
        <div class="diff-nav">
          <button type="button" data-action="toggle-expand" title="${isExpanded ? "Return to side-by-side view" : "Expand this track to full width"}">
            ${isExpanded ? "Side-by-Side" : "Expand"}
          </button>
        </div>
      </div>
      <div class="diff-file-tabs">${tabsHTML}</div>
      ${bodyHTML}
    `;

    const rerenderPreservingScroll = () => {
      const curBody = box.querySelector(".diff-body");
      const top = curBody ? curBody.scrollTop : 0;
      const left = curBody ? curBody.scrollLeft : 0;
      renderDiffBox(side, containerId, label);
      const nextBody = box.querySelector(".diff-body");
      if (nextBody) {
        nextBody.scrollTop = top;
        nextBody.scrollLeft = left;
      }
    };

    box.querySelectorAll("button[data-toggle-full]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const key = btn.getAttribute("data-toggle-full");
        const isCurrentlyFull = btn.classList.contains("is-active");
        state.fullFile[key] = !isCurrentlyFull;
        if (isCurrentlyFull) {
          delete state.expandedGaps[key];
        }
        rerenderPreservingScroll();
      });
    });

    box.querySelectorAll("button[data-expand-gap]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const key = btn.getAttribute("data-expand-file");
        const gapId = btn.getAttribute("data-expand-gap");
        if (!state.expandedGaps[key]) {
          state.expandedGaps[key] = new Set();
        }
        state.expandedGaps[key].add(gapId);
        rerenderPreservingScroll();
      });
    });

    box.querySelectorAll(".diff-file-tab").forEach((tab) => {
      tab.addEventListener("click", () => {
        const nextPath = tab.getAttribute("data-tab-path");
        state.selectedFile[side] = nextPath;
        renderTrackPanel(
          side,
          side === "godi" ? "panel-godi" : "panel-conv",
          side === "godi" ? "godi Data Graph (demo/gatekeeper/)" : "Conventional Go (demo/conventional/)",
        );
        renderDiffBox(side, containerId, label);
        if (state.diffMode === "all") {
          scrollPaneToFile(side, nextPath);
        }
      });
    });

    box.querySelectorAll(".diff-nav button[data-dir]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const delta = Number(btn.getAttribute("data-dir"));
        const nextIdx = (idx + delta + changed.length) % changed.length;
        state.selectedFile[side] = changed[nextIdx].path;
        renderEvolution();
      });
    });

    const expandBtn = box.querySelector('button[data-action="toggle-expand"]');
    if (expandBtn) {
      expandBtn.addEventListener("click", () => {
        state.diffLayout = isExpanded ? "split" : side;
        renderDiffWorkspace();
      });
    }
  }

  // =========================================================================
  // TAB 2: UNIT & INTEGRATION TESTING
  // =========================================================================
  function isConvNoiseLine(line, stepIndex) {
    const t = line.trim();
    if (!t) return false;
    if (
      t.includes("newIntegrationEnv(") ||
      t.includes("newUnitFixture(") ||
      t.includes("f.seedSigned(") ||
      t.includes("f.commits.") ||
      t.includes("f.dir.emails") ||
      t.includes("f.dir.ticketRoutes") ||
      t.includes("f.ledger.") ||
      t.includes("env.sign(") ||
      t.includes("env.seedArtifact(") ||
      t.includes("env.seedVuln(") ||
      t.includes("artifactstest.New") ||
      t.includes("keystoretest.New") ||
      t.includes("ledgertest.New") ||
      t.includes("clocktest.New") ||
      t.includes("SeedArtifact") ||
      t.includes("SeedVulnReport") ||
      t.includes("ksCtrl.Sign") ||
      t.includes("seedSignedBundle")
    ) {
      return true;
    }
    if (stepIndex !== 4 && t.includes("gitrepotest.New")) return true;
    if (stepIndex !== 1 && t.includes("policyfiletest.New")) return true;
    if ((stepIndex === 1 || stepIndex === 3) && (t.includes("SeedAuthor") || t.includes("env.seedAuthor("))) return true;
    return false;
  }

  function isHarnessConvLine(line) {
    const t = line.trim();
    return (
      t.includes("http.NewServeMux") ||
      t.includes("mux.HandleFunc(") ||
      t.includes("initGitRepo(") ||
      t.includes("os.DirFS(") ||
      t.includes("ledger.Open(") ||
      t.includes("httptest.NewServer(")
    );
  }

  function isHarnessGodiLine(line) {
    const t = line.trim();
    return (
      t.includes("artifactstest.Module(") ||
      t.includes("directorytest.Module(") ||
      t.includes("gitrepotest.Module(") ||
      t.includes("keystoretest.Module(") ||
      t.includes("policyfiletest.Module(") ||
      t.includes("ledgertest.Module(") ||
      t.includes("clocktest.Module(") ||
      t.includes("ServiceModule()")
    );
  }

  function isGodiCleanLine(line) {
    const t = line.trim();
    return (
      t.includes("fakesource.Producing") ||
      t.includes("fakesource.Ambient") ||
      t.includes("buildGatePolicyWithFx") ||
      t.includes("buildPolicyWithFx") ||
      t.includes("buildWithFx[")
    );
  }

  function renderTestingTab() {
    const T = DATA.testability;
    if (!T) return;

    const preservedEl = document.getElementById("preserved-strip");
    preservedEl.innerHTML = `
      <div class="section-header" style="margin-bottom:4px;">
        <h3 class="section-title">
          Behavior Preservation Proof: <span style="color:var(--godi);">${T.preservedGodiUnitTests.length} / ${T.totalStep0GodiUnitTests}</span> Step-0 <code class="mono">godi</code> unit test files had <strong>0 lines changed</strong> across Steps 1 &rarr; 7
        </h3>
        <span class="meta-chip">Step 6.5 modular refactor: <strong>0 files changed in godi</strong></span>
      </div>
      <p style="margin:0;font-size:0.84rem;color:var(--text-muted);">
        Passing these ${T.preservedGodiUnitTests.length} untouched unit test files after adding a live freeze policy, extracting <code class="mono">AuthorRiskScore</code>, making <code class="mono">destination.env</code> async, adding <code class="mono">POST /webhooks/git-tag</code>, introducing 3-lifetime <code class="mono">POST /v1/deployments/batch-check</code>, adding the post-write <code class="mono">PromotedScope</code> receipt audit, and adding keyed <code class="mono">AuthorEntityScope</code> + <code class="mono">artifact-builder-risk</code> proves existing leaf module contracts never broke.
      </p>
      <div class="preserved-grid">
        ${T.preservedGodiUnitTests.map((name) => `<span class="shield-chip">&#10003; ${esc(name)}</span>`).join("")}
      </div>
    `;

    const tabsEl = document.getElementById("feature-test-tabs");
    tabsEl.innerHTML = T.featureTests
      .map((ft, idx) => {
        const act = idx === state.featureTestIdx ? "active" : "";
        const kicker = ft.stepLabel || `Step ${ft.stepIndex}`;
        const convCount = ft.conventional.shortCountLabel || `${ft.conventional.collaborators} collabs`;
        const godiCount = ft.godi.shortCountLabel || `${ft.godi.collaborators} collab${ft.godi.collaborators === 1 ? "" : "s"}`;
        return `
          <button class="ft-btn ${act}" data-ft="${idx}" type="button">
            <div class="ft-kicker">${esc(kicker)}</div>
            <div class="ft-title">${esc(ft.title.replace(/^Step [\d.]+:\s*Verifying\s*/i, ""))}</div>
            <div class="ft-counts">
              Conv: <strong style="color:var(--removed);">${esc(convCount)}</strong> &middot;
              godi: <strong style="color:var(--godi);">${esc(godiCount)}</strong>
            </div>
          </button>
        `;
      })
      .join("");

    tabsEl.querySelectorAll("button[data-ft]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.featureTestIdx = Number(btn.getAttribute("data-ft"));
        renderTestingTab();
      });
    });

    const ft = T.featureTests[state.featureTestIdx];
    document.getElementById("feature-test-summary").innerHTML = `
      <h3 style="margin:0 0 6px;font-size:1.05rem;">${esc(ft.title)}</h3>
      <p style="margin:0;font-size:0.89rem;color:var(--text-muted);">${esc(ft.summary)}</p>
    `;

    const renderCode = (code, sideKey) =>
      code
        .split("\n")
        .map((line) => {
          let cls = "code-line";
          if (sideKey === "conv" && isConvNoiseLine(line, ft.stepIndex)) cls += " hl-noise";
          if (sideKey === "godi" && isGodiCleanLine(line)) cls += " hl-clean";
          return `<div class="${cls}">${esc(line)}</div>`;
        })
        .join("");

    const gridEl = document.getElementById("test-compare-grid");
    gridEl.innerHTML = `
      <div class="test-side-card side-conv">
        <div class="test-side-meta">
          <div class="test-side-head">
            <h3><i class="dot dot-conv"></i> Conventional Go</h3>
            <span class="collab-badge heavy">${esc(ft.conventional.badgeLabel || `${ft.conventional.collaborators} collaborators wired`)}</span>
          </div>
          <div class="mono" style="font-size:0.78rem;color:var(--text-muted);">
            ${esc(ft.conventional.file)} &middot; <strong>${esc(ft.conventional.funcName)}</strong>
          </div>
          <div style="font-size:0.81rem;color:var(--text-muted);"><strong>Verifies:</strong> ${esc(ft.conventional.verifies)}</div>
          <div>
            <div style="font-size:0.72rem;text-transform:uppercase;letter-spacing:0.04em;color:var(--text-dim);margin-bottom:5px;">Unrelated fixtures required to run this test:</div>
            <div class="fixture-list">
              ${ft.conventional.unrelatedFixtures.map((u) => `<span class="fixture-pill noise">${esc(u)}</span>`).join("")}
            </div>
          </div>
        </div>
        <div class="code-block-go">${renderCode(ft.conventional.code, "conv")}</div>
      </div>

      <div class="test-side-card side-godi">
        <div class="test-side-meta">
          <div class="test-side-head">
            <h3><i class="dot dot-godi"></i> godi</h3>
            <span class="collab-badge lean">${ft.godi.collaborators} collaborator${ft.godi.collaborators === 1 ? "" : "s"} wired</span>
          </div>
          <div class="mono" style="font-size:0.78rem;color:var(--text-muted);">
            ${esc(ft.godi.file)} &middot; <strong>${esc(ft.godi.funcName)}</strong>
          </div>
          <div style="font-size:0.81rem;color:var(--text-muted);"><strong>Verifies:</strong> ${esc(ft.godi.verifies)}</div>
          <div>
            <div style="font-size:0.72rem;text-transform:uppercase;letter-spacing:0.04em;color:var(--text-dim);margin-bottom:5px;">Unrelated fixtures required:</div>
            <div class="fixture-list">
              ${ft.godi.unrelatedFixtures.map((u) => `<span class="fixture-pill clean">${esc(u)}</span>`).join("")}
            </div>
          </div>
        </div>
        <div class="code-block-go">${renderCode(ft.godi.code, "godi")}</div>
      </div>
    `;

    // Tier 2: Side-by-side integration harness comparison + reusable outside-world test fakes
    const H = T.integrationHarness;
    const renderHarnessCode = (code, sideKey) =>
      code
        .split("\n")
        .map((line) => {
          let cls = "code-line";
          if (sideKey === "conv" && isHarnessConvLine(line)) cls += " hl-noise";
          if (sideKey === "godi" && isHarnessGodiLine(line)) cls += " hl-clean";
          return `<div class="${cls}">${esc(line)}</div>`;
        })
        .join("");

    const harnessGridEl = document.getElementById("integration-harness-grid");
    if (H && harnessGridEl) {
      harnessGridEl.innerHTML = `
        <div class="test-side-card side-conv">
          <div class="test-side-meta">
            <div class="test-side-head">
              <h3><i class="dot dot-conv"></i> Conventional Go Shared Harness (<code class="mono">newIntegrationEnv</code>)</h3>
              <span class="collab-badge heavy">${H.conventional.harnessLOC} LOC bespoke harness</span>
            </div>
            <div class="mono" style="font-size:0.78rem;color:var(--text-muted);">${esc(H.conventional.file)}</div>
            <div style="font-size:0.82rem;color:var(--text-muted);">${esc(H.conventional.summary)}</div>
            <ul class="harness-bullets">
              ${(H.conventional.bullets || []).map((b) => `<li>${esc(b)}</li>`).join("")}
            </ul>
          </div>
          <div class="code-block-go">${renderHarnessCode(H.conventional.code, "conv")}</div>
        </div>

        <div class="test-side-card side-godi">
          <div class="test-side-meta">
            <div class="test-side-head">
              <h3><i class="dot dot-godi"></i> godi Shared Setup (<code class="mono">setUpIntegration</code>)</h3>
              <span class="collab-badge lean">${H.godi.harnessLOC} LOC shared setup</span>
            </div>
            <div class="mono" style="font-size:0.78rem;color:var(--text-muted);">${esc(H.godi.file)}</div>
            <div style="font-size:0.82rem;color:var(--text-muted);">${esc(H.godi.summary)}</div>
            <ul class="harness-bullets">
              ${(H.godi.bullets || []).map((b) => `<li>${esc(b)}</li>`).join("")}
            </ul>
          </div>
          <div class="code-block-go">${renderHarnessCode(H.godi.code, "godi")}</div>
        </div>
      `;
    }

    const edgeEl = document.getElementById("edge-fakes-card");
    edgeEl.innerHTML = `
      <div class="section-header">
        <h3 class="section-title">Outside-World Collaborator Test Fakes: 1-Node Unit Tests &rarr; Full Integration Tests</h3>
        <span class="meta-chip">Zero internal edge cutoffs &middot; Zero mocks</span>
      </div>
      <p style="margin:0 0 12px;font-size:0.86rem;color:var(--text-muted);">
        Integration tests should test the <strong>entire unmodified production graph</strong> (<code class="mono">ServiceModule()</code>), not prune internal edges with <code class="mono">fx.Replace</code>.
        Because each package that interfaces directly with the outside world owns ONE behavioral <code class="mono">*test</code> fake wrapping the real client, the exact same fake scales unchanged from 1-node unit tests to full-service integration tests.
        <em>(In this repo, <code class="mono">demo/conventional/integration_test.go</code> builds its own idiomatic conventional harness shown above; only the shared black-box <code class="mono">demo/contracttest</code> equivalence suite shares <code class="mono">collab/*/*test</code> to verify both implementations behave identically.)</em>
      </p>
      <div class="trace-table-wrap" style="max-height:none;">
        <table class="data-table">
          <thead>
            <tr>
              <th>Outside-World Package</th>
              <th>Reusable Behavioral Fake</th>
              <th>I/O Modality</th>
              <th>Real Production Code Exercised</th>
              <th>1-Node Unit Test &rarr; Full Integration Reuse</th>
            </tr>
          </thead>
          <tbody>
            ${(T.reusableEdgeFakes || [])
              .map(
                (item) => `
              <tr>
                <td class="mono"><strong>${esc(item.collaborator)}</strong></td>
                <td class="mono" style="color:var(--godi);">${esc(item.fakePackage)}</td>
                <td>${esc(item.ioModality)}</td>
                <td style="color:var(--text-muted);">${esc(item.realCodeTested)}</td>
                <td class="mono" style="font-size:0.75rem;">${esc(item.unitTestFile)} &rarr; <strong>${esc(item.integrationUsed)}</strong></td>
              </tr>
            `,
              )
              .join("")}
          </tbody>
        </table>
      </div>
    `;
  }

  // =========================================================================
  // TAB 3: LIVE DAG & SINGLEFLIGHT TRACE EXPLORER (PURE PRODUCTION RUNS)
  // =========================================================================
  function renderDagTab() {
    renderScenarioPicker();
    renderIoCounters();
    renderDagSvg();
    renderTraceTableAndHttp();
  }

  function renderScenarioPicker() {
    const el = document.getElementById("scenario-list");
    el.innerHTML = DATA.traces
      .map((tr, idx) => {
        const act = idx === state.traceIndex ? "active" : "";
        const shortLabel = tr.label.replace(/^POST\s+/, "");
        return `
          <button class="scenario-btn ${act}" data-trace="${idx}" type="button">
            <div class="sc-method">${esc(tr.method)} ${esc(tr.path)}</div>
            <div class="sc-title">${esc(shortLabel)}</div>
          </button>
        `;
      })
      .join("");
    el.querySelectorAll("button[data-trace]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.traceIndex = Number(btn.getAttribute("data-trace"));
        state.selectedDagNode = null;
        renderDagTab();
      });
    });
    document.getElementById("scenario-desc").textContent = currentTrace().description;
  }

  function renderIoCounters() {
    const tr = currentTrace();
    const calls = tr.collaboratorCalls;
    const el = document.getElementById("io-strip");

    el.innerHTML = IO_CARDS.map((card) => {
      const val = calls[card.key] || 0;
      const cls = val === 0 ? "io-zero" : "";
      return `
        <div class="io-card ${cls}">
          <div class="io-kind">${esc(card.kind)}</div>
          <div class="io-name">${esc(card.name)}</div>
          <div class="io-count"><span>${val}</span></div>
        </div>
      `;
    }).join("");
  }

  function buildDagModel(traceId) {
    const isDry = traceId.startsWith("dry-run");
    const isProm = traceId === "promote-routed";
    const isHook = traceId === "webhook-git-tag";
    const isBatch = traceId === "batch-check";

    const nodes = [
      {
        id: "inbound",
        x: 20, y: 185, w: 175, h: 72,
        title: isDry ? "DryRunScope" : isProm ? "PromoteScope" : isBatch ? "BatchCheckScope" : "CommitPromoteScope",
        sub: isDry ? "strict JSON body" : isProm ? "JSON + {ticket_id}" : isBatch ? "strict batch JSON" : "permissive JSON + header",
        matchNodes: isDry ? ["dryRunPayload"] : isProm ? ["promotePayload"] : isBatch ? ["batchCheckPayload", "batchCheckDeployments"] : ["commitPromotePayload"],
        io: "Inbound HTTP+JSON",
      },
      {
        id: "gitChain",
        x: 235, y: 24, w: 180, h: 66,
        title: "commitAuthor",
        sub: "git show -> HTTP Dir email",
        matchNodes: ["commitPromoteSHA", "commitAuthor"],
        endpointOnly: isHook,
        io: "exec git + HTTP Directory",
      },
      {
        id: "authorHandle",
        x: 235, y: 108, w: 180, h: 64,
        title: "AuthorHandle",
        sub: isHook ? "AuthorScope (async)" : "AuthorScope (sync JSON)",
        matchNodes: isDry ? ["dryRunAuthor"] : isProm ? ["promoteAuthor"] : isBatch ? ["batchCheckAuthor"] : ["commitAuthor"],
        io: "Polymorphic AuthorScope",
      },
      {
        id: "targetEnv",
        x: 235, y: 190, w: 180, h: 66,
        title: isProm ? "promoteEnv" : isDry ? "dryRunEnv" : isBatch ? "deploymentEnv (x2)" : "commitPromoteEnv",
        sub: isProm ? "lazy HTTP LookupTicketEnv" : isDry ? "target_track parse" : isBatch ? "DeploymentScope EnvScope" : "refs/tags/<env>/<tag>",
        matchNodes: isDry ? ["dryRunEnv"] : isProm ? ["promoteRequestedEnv", "promoteTicket", "promoteEnv"] : isBatch ? ["deploymentEnv", "deploymentArtifacts"] : ["commitPromoteEnv"],
        io: isProm ? "HTTP Directory Ticket" : isBatch ? "Per-deployment EnvScope" : "Boundary parse",
      },
      {
        id: "freezeWindow",
        x: 235, y: 274, w: 180, h: 64,
        title: "freezeWindow",
        sub: "fs.FS live freeze.json",
        matchNodes: ["freezeWindow"],
        io: "fs.FS disk read (1x/req)",
      },
      {
        id: "artifactRecord",
        x: 235, y: 356, w: 180, h: 68,
        title: "artifactRecord (x3)",
        sub: isBatch ? "Keyed EntityScope (dedup!)" : "ArtifactEntityScope RPC",
        matchNodes: ["artifactRecord"],
        io: "HTTP Artifacts API",
      },
      {
        id: "authorProfile",
        x: 460, y: 40, w: 176, h: 64,
        title: "authorProfile",
        sub: "AuthorEntityScope (keyed!)",
        matchNodes: ["authorProfile"],
        io: "HTTP Directory Author (EnterKeyed)",
      },
      {
        id: "authorRiskScore",
        x: 460, y: 122, w: 176, h: 64,
        title: "authorRiskScore",
        sub: "AuthorEntityScope + bridge",
        matchNodes: ["authorRiskScore", "initiatorRiskScore"],
        io: "Pure memoized node + AuthorScope bridge",
      },
      {
        id: "authorTrust",
        x: 460, y: 204, w: 176, h: 64,
        title: "authorTrust",
        sub: isBatch ? "1x across 2 deployments" : "TrustLevel (9 consumers)",
        matchNodes: ["authorTrust"],
        io: "Pure memoized node",
      },
      {
        id: "signatureCheck",
        x: 460, y: 294, w: 176, h: 64,
        title: "signatureCheck (x3)",
        sub: "fs.FS PEM + Ed25519",
        matchNodes: ["signatureCheck"],
        io: "Ed25519 crypto verify",
      },
      {
        id: "vulnReport",
        x: 460, y: 374, w: 176, h: 64,
        title: "vulnReport (x3)",
        sub: "HTTP Scanner RPC",
        matchNodes: ["vulnReport"],
        io: "HTTP Vuln Scanner",
      },
      {
        id: "gatePolicies",
        x: 685, y: 95, w: 190, h: 92,
        title: "group: gate_policies",
        sub: "freeze, author-risk, trust",
        matchNodes: ["plugin.freeze-window", "plugin.author-risk", "plugin.author-trust"],
        io: "3x pure GateScope plugins",
      },
      {
        id: "artifactPolicies",
        x: 685, y: 285, w: 190, h: 96,
        title: "group: artifact_policies",
        sub: "sig, vuln, fresh, wip, dev, builder",
        matchNodes: [
          "plugin.signature",
          "plugin.vulnerabilities",
          "plugin.freshness",
          "plugin.no-wip-commits",
          "plugin.no-dev-artifacts",
          "plugin.artifact-builder-risk",
        ],
        io: "6x pure ArtifactScope plugins",
      },
      {
        id: "gateDecision",
        x: 920, y: 120, w: 180, h: 80,
        title: isBatch ? "batchCheck" : "gateDecision",
        sub: isBatch ? "3-lifetime fan-in" : "source.Group fan-in",
        matchNodes: isBatch ? ["batchCheck"] : ["gateDecision"],
        io: isBatch ? "BatchCheckScope root" : "GateScope root",
      },
      {
        id: "artifactAssessments",
        x: 920, y: 240, w: 180, h: 72,
        title: isBatch ? "deploymentCheck (x2)" : "artifactAssessments",
        sub: isBatch ? "Deployment -> Artifact x2" : "parallel x3 fan-out",
        matchNodes: isBatch ? ["deploymentCheck", "artifactAssessment"] : ["artifactAssessments", "artifactAssessment"],
        io: isBatch ? "Deployment -> ArtifactScope" : "GateScope -> ArtifactScope",
      },
      {
        id: "ledger",
        x: 920, y: 348, w: 180, h: 72,
        title: "promotionWriter",
        sub: "append promotions.jsonl",
        matchNodes: [],
        isLedger: true,
        io: "Durable JSONL file",
      },
      {
        id: "promotionAudit",
        x: 1135, y: 344, w: 175, h: 80,
        title: "promotionAudit",
        sub: "PromotedScope (post-write)",
        matchNodes: ["promotionReceipt", "promotionAudit"],
        io: "PromotedScope + Ledger read",
      },
    ];

    const edges = [
      ["inbound", "authorHandle"],
      ["inbound", "targetEnv"],
      ["inbound", "artifactRecord"],
      ...(isHook ? [["inbound", "gitChain"], ["gitChain", "authorHandle"]] : []),
      ["authorHandle", "authorProfile"],
      ["authorProfile", "authorRiskScore"],
      ["authorRiskScore", "authorTrust"],
      ...(!isBatch ? [
        ["authorRiskScore", "gatePolicies"],
        ["authorTrust", "gatePolicies"],
        ["targetEnv", "gatePolicies"],
        ["freezeWindow", "gatePolicies"],
        ["gatePolicies", "gateDecision"],
        ["gateDecision", "ledger"],
        ["ledger", "promotionAudit"],
      ] : []),
      ["authorRiskScore", "artifactPolicies"],
      ["authorTrust", "artifactPolicies"],
      ["targetEnv", "artifactPolicies"],
      ["artifactRecord", "signatureCheck"],
      ["artifactRecord", "vulnReport"],
      ["artifactRecord", "artifactPolicies"],
      ["signatureCheck", "artifactPolicies"],
      ["vulnReport", "artifactPolicies"],
      ["artifactPolicies", "artifactAssessments"],
      ["artifactAssessments", "gateDecision"],
    ];

    return { nodes, edges };
  }

  function renderDagSvg() {
    const tr = currentTrace();
    const statsByNode = new Map();
    for (const st of tr.stats) {
      const prev = statsByNode.get(st.node);
      if (prev) {
        prev.computes += st.computes;
        prev.cacheHits += st.cacheHits;
        prev.coalesced += st.coalesced;
        prev.errors += st.errors;
      } else {
        statsByNode.set(st.node, { ...st });
      }
    }

    const { nodes, edges } = buildDagModel(tr.id);
    const nodeMap = new Map(nodes.map((n) => [n.id, n]));

    const nodeState = new Map();
    for (const n of nodes) {
      let computes = 0;
      let hits = 0;
      let coalesced = 0;
      let errors = 0;
      for (const mName of n.matchNodes) {
        const s = statsByNode.get(mName);
        if (s) {
          computes += s.computes;
          hits += s.cacheHits;
          coalesced += s.coalesced;
          errors += s.errors;
        }
      }

      let st = "inactive";
      let badge = "unused / idle";
      let badgeColor = "var(--text-dim)";

      if (n.isLedger) {
        const c = tr.collaboratorCalls.ledgerCommit || 0;
        if (c > 0) {
          st = "active";
          badge = `${c}x JSONL append`;
          badgeColor = "var(--godi)";
        } else {
          badge = "0 writes";
        }
      } else if (errors > 0) {
        st = "error";
        badge = `${computes}x run · ${errors} err`;
        badgeColor = "var(--removed)";
      } else if (computes > 0 || hits > 0) {
        st = "active";
        badge = hits > 0 ? `${computes}x compute · ${hits}x hit` : `${computes}x compute`;
        badgeColor = "var(--godi)";
      } else if (n.endpointOnly === false) {
        st = "inactive";
        badge = "webhook only";
      }

      nodeState.set(n.id, { state: st, badge, badgeColor, computes, hits, coalesced, errors });
    }

    const layerHeaders = [
      { x: 20, label: "1. Inbound Wire" },
      { x: 235, label: "2. Boundary & I/O" },
      { x: 460, label: "3. Shared Graph" },
      { x: 685, label: "4. Pure Policies" },
      { x: 920, label: "5. Fan-In & Write" },
      { x: 1135, label: "6. Post-Write Scope" },
    ];

    const headerSVG = layerHeaders
      .map((h) => `<text class="dag-layer-label" x="${h.x}" y="14">${esc(h.label)}</text>`)
      .join("");

    const edgesSVG = edges
      .map(([fromId, toId]) => {
        const a = nodeMap.get(fromId);
        const b = nodeMap.get(toId);
        if (!a || !b) return "";
        const sa = nodeState.get(fromId).state;
        const sb = nodeState.get(toId).state;
        const isActive = sa === "active" && (sb === "active" || sb === "error");
        const x1 = a.x + a.w;
        const y1 = a.y + a.h / 2;
        const x2 = b.x;
        const y2 = b.y + b.h / 2;
        const cx = (x1 + x2) / 2;
        return `<path class="dag-edge ${isActive ? "edge-active" : "edge-pruned"}" d="M ${x1} ${y1} C ${cx} ${y1}, ${cx} ${y2}, ${x2} ${y2}" />`;
      })
      .join("");

    const nodesSVG = nodes
      .map((n) => {
        const info = nodeState.get(n.id);
        const selectedStroke =
          state.selectedDagNode === n.id ? ' style="filter:drop-shadow(0 0 6px var(--accent));"' : "";
        return `
          <g class="dag-node state-${info.state}" data-node="${n.id}"${selectedStroke}>
            <rect x="${n.x}" y="${n.y}" width="${n.w}" height="${n.h}" rx="9" ry="9" />
            <text class="dag-node-title" x="${n.x + 11}" y="${n.y + 21}">${esc(n.title)}</text>
            <text class="dag-node-sub" x="${n.x + 11}" y="${n.y + 37}">${esc(n.sub)}</text>
            <text class="dag-node-stat" x="${n.x + 11}" y="${n.y + n.h - 11}" fill="${info.badgeColor}">${esc(info.badge)}</text>
          </g>
        `;
      })
      .join("");

    const svg = document.getElementById("dag-svg");
    svg.innerHTML = headerSVG + edgesSVG + nodesSVG;

    svg.querySelectorAll(".dag-node").forEach((g) => {
      g.addEventListener("click", () => {
        const id = g.getAttribute("data-node");
        state.selectedDagNode = id;
        const n = nodeMap.get(id);
        const info = nodeState.get(id);
        document.getElementById("node-inspector").innerHTML = `
          <strong class="mono">${esc(n.title)}</strong> &mdash;
          <span>${esc(n.io)}</span> &middot;
          <span>Mapped nodes: <code class="mono">${esc(n.matchNodes.join(", ") || "promotionWriter (side effect)")}</code></span> &middot;
          <span>Computes: <strong class="mono">${info.computes}</strong>, Cache hits: <strong class="mono">${info.hits}</strong>, Coalesced: <strong class="mono">${info.coalesced}</strong>, Errors: <strong class="mono">${info.errors}</strong></span>
        `;
        renderDagSvg();
      });
    });
  }

  function renderTraceTableAndHttp() {
    const tr = currentTrace();

    let totalComputes = 0;
    let totalHits = 0;
    let totalCoalesced = 0;
    for (const st of tr.stats) {
      totalComputes += st.computes;
      totalHits += st.cacheHits;
      totalCoalesced += st.coalesced;
    }

    document.getElementById("trace-totals").innerHTML =
      `Nodes: <strong>${tr.stats.length}</strong> &middot; Computes: <strong>${totalComputes}</strong> &middot; Memoized hits: <strong>${totalHits}</strong> (<strong>${totalCoalesced}</strong> coalesced)`;

    const tbody = document.getElementById("trace-tbody");
    tbody.innerHTML = tr.stats
      .map((st) => {
        const hitCell = st.cacheHits > 0 ? `<span class="hit-badge">${st.cacheHits}</span>` : "0";
        const errCell = st.errors > 0 ? `<span class="err-badge">${st.errors}</span>` : "0";
        return `
          <tr>
            <td class="mono"><strong>${esc(st.node)}</strong></td>
            <td class="mono" style="color:var(--text-muted);font-size:0.74rem;">${esc(st.scope.replace(/^gatekeeper\./, ""))}</td>
            <td class="num">${st.computes}</td>
            <td class="num">${hitCell}</td>
            <td class="num">${st.coalesced}</td>
            <td class="num">${errCell}</td>
          </tr>
        `;
      })
      .join("");

    const statusPill = document.getElementById("http-status-pill");
    statusPill.textContent = `${tr.httpStatus} ${tr.httpStatus === 200 ? "OK" : "Bad Request"}`;
    statusPill.className = "status-pill " + (tr.httpStatus === 200 ? "status-200" : "status-400");

    const hdrLines = Object.entries(tr.requestHeaders || {})
      .map(([k, v]) => `${k}: ${v}`)
      .join("\n");
    const httpBox = document.getElementById("http-inspector");
    httpBox.textContent =
      `>>> ${tr.method} ${tr.path} HTTP/1.1\n` +
      `${hdrLines}\n\n` +
      `${tr.requestBody}\n\n` +
      `<<< HTTP/1.1 ${tr.httpStatus}\n` +
      `${tr.responseBody}`;
  }

  // =========================================================================
  // TAB 4: HONEST TRADEOFFS & STEADY-STATE SUMMARY
  // =========================================================================
  function renderSteadyState() {
    const s = DATA.steadyState;
    const el = document.getElementById("steady-grid");
    el.innerHTML = `
      <div class="card" style="border-top:3px solid var(--conv);">
        <div class="track-head">
          <h3><i class="dot dot-conv"></i> Conventional Go — Step 7 Steady State</h3>
          <span class="commit-pill">demo/conventional/</span>
        </div>
        <div class="kpi-grid" style="margin-top:12px;">
          <div class="kpi">
            <div class="kpi-label">Prod Files</div>
            <div class="kpi-val">${s.conventional.prodFiles}</div>
            <div class="kpi-sub">modularized (Step 6.5)</div>
          </div>
          <div class="kpi">
            <div class="kpi-label">Prod LOC</div>
            <div class="kpi-val">${s.conventional.prodLines}</div>
            <div class="kpi-sub">11 mock interfaces</div>
          </div>
          <div class="kpi">
            <div class="kpi-label">Test Files / LOC</div>
            <div class="kpi-val">${s.conventional.testFiles} / ${s.conventional.testLines}</div>
            <div class="kpi-sub">mock stubs + harness</div>
          </div>
          <div class="kpi kpi-good">
            <div class="kpi-label">Coverage</div>
            <div class="kpi-val">${esc(s.conventional.coverage)}</div>
            <div class="kpi-sub">-race verified</div>
          </div>
        </div>
      </div>
      <div class="card" style="border-top:3px solid var(--godi);">
        <div class="track-head">
          <h3><i class="dot dot-godi"></i> godi Data Graph — Step 7 Steady State</h3>
          <span class="commit-pill">demo/gatekeeper/</span>
        </div>
        <div class="kpi-grid" style="margin-top:12px;">
          <div class="kpi">
            <div class="kpi-label">Prod Files</div>
            <div class="kpi-val">${s.godi.prodFiles}</div>
            <div class="kpi-sub">1 file per node</div>
          </div>
          <div class="kpi">
            <div class="kpi-label">Prod LOC</div>
            <div class="kpi-val">${s.godi.prodLines}</div>
            <div class="kpi-sub">explicit boundaries</div>
          </div>
          <div class="kpi">
            <div class="kpi-label">Test Files / LOC</div>
            <div class="kpi-val">${s.godi.testFiles} / ${s.godi.testLines}</div>
            <div class="kpi-sub">direct collabs + data</div>
          </div>
          <div class="kpi kpi-good">
            <div class="kpi-label">Coverage</div>
            <div class="kpi-val">${esc(s.godi.coverage)}</div>
            <div class="kpi-sub">-race verified</div>
          </div>
        </div>
      </div>
    `;
  }

  // =========================================================================
  // BOOT
  // =========================================================================
  function boot() {
    document.getElementById("meta-go-version").innerHTML =
      `Verified on <strong>${esc(DATA.generatedFrom.goVersion)}</strong>`;

    initTheme();
    initTabs();
    initEvolutionControls();
    renderSteadyState();
    renderTestingTab();
    selectStep(0);
    renderDagTab();
  }

  boot();
})();
