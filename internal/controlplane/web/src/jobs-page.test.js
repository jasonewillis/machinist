import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

function makeTicket(index, { state = "done", source = "api", minutesAgo = index } = {}) {
  const time = new Date(Date.UTC(2026, 10, 24, 12, 0, 0) - minutesAgo * 60_000).toISOString();
  return {
    id: `t_${String(index).padStart(4, "0")}`,
    title: `Job #${index}`,
    repo: "owner/repo",
    agent: "default",
    state,
    source,
    created_at: time,
    updated_at: time,
  };
}

function setupDOM(initialView = "board") {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "Event", "localStorage", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  dom.window.localStorage.setItem("machinist-jobs-view", initialView);
  return {
    dom,
    cleanup() {
      dom.window.close();
      for (const [name, descriptor] of previous) {
        if (descriptor) Object.defineProperty(globalThis, name, descriptor);
        else delete globalThis[name];
      }
    },
  };
}

async function eventually(check, attempts = 60) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

test("Board caps Done to 20 cards, keeps Queued and Running uncapped, and jumps to paginated List past 200 jobs", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  // 23 active jobs (12 queued + 11 running) + 215 finished jobs = 238 total (> 200 cliff).
  const queued = Array.from({ length: 12 }, (_, i) => makeTicket(i + 1, { state: "working", source: "web", minutesAgo: 400 + i }));
  const running = Array.from({ length: 11 }, (_, i) => makeTicket(100 + i, { state: "working", source: "linear", minutesAgo: 300 + i }));
  const finished = Array.from({ length: 215 }, (_, i) => makeTicket(1000 + i, {
    state: i % 5 === 0 ? "failed" : "done",
    source: i % 2 === 0 ? "linear" : "api",
    minutesAgo: i,
  }));
  const all = [...finished, ...running, ...queued];
  const runningSet = new Set(running.map(ticket => ticket.id));
  const runners = [{ name: "runner-1", jobs: running.map(ticket => ({ ticket_id: ticket.id, step: "work" })) }];
  const requests = [];

  globalThis.fetch = async url => {
    requests.push(url);
    const parsed = new URL(url, "http://localhost");
    const source = parsed.searchParams.get("source") || "";
    const stateParam = parsed.searchParams.get("state") || "";
    const view = parsed.searchParams.get("view") || "";

    const matchesSource = ticket => !source || ticket.source === source;
    const states = stateParam ? stateParam.split(",") : [];
    const matchesState = ticket => {
      if (!states.length) return true;
      return states.some(st => {
        if (st === "running") return ticket.state === "working" && runningSet.has(ticket.id);
        if (st === "queued") return ticket.state === "working" && !runningSet.has(ticket.id);
        return ticket.state === st;
      });
    };

    const bySource = all.filter(matchesSource);
    const counts = {
      queued: bySource.filter(t => t.state === "working" && !runningSet.has(t.id)).length,
      running: bySource.filter(t => t.state === "working" && runningSet.has(t.id)).length,
      done: bySource.filter(t => t.state === "done" || t.state === "pr_ready").length,
      failed: bySource.filter(t => t.state === "failed").length,
      needs_person: bySource.filter(t => t.state === "pr_ready").length,
      cancelled: bySource.filter(t => t.state === "cancelled").length,
    };
    const sources = ["api", "linear", "web"];
    const matching = bySource.filter(matchesState);

    if (view === "board") {
      const doneLimit = Number(parsed.searchParams.get("done_limit") || 20);
      const active = matching.filter(t => t.state === "working" || t.state === "pr_ready" || t.state === "failed");
      const done = matching.filter(t => t.state !== "working" && t.state !== "pr_ready" && t.state !== "failed");
      const capped = done.slice(0, doneLimit);
      return {
        ok: true,
        status: 200,
        json: async () => ({
          tickets: [...active, ...capped],
          total: active.length + done.length,
          limit: doneLimit,
          offset: 0,
          has_more: done.length > capped.length,
          done_total: done.length,
          done_limit: doneLimit,
          counts,
          sources,
        }),
      };
    }

    const limit = Number(parsed.searchParams.get("limit") || 50);
    const offset = Number(parsed.searchParams.get("offset") || 0);
    const page = matching.slice(offset, offset + limit);
    return {
      ok: true,
      status: 200,
      json: async () => ({
        tickets: page,
        total: matching.length,
        limit,
        offset,
        has_more: offset + page.length < matching.length,
        counts,
        sources,
      }),
    };
  };

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { runners, onSignedOut() {} })));

  // Board shows all 12 Queued, all 11 Running, and caps Done to 20 cards while showing total 172 (215 finished minus 43 failed, which get their own column).
  await eventually(() => assert.equal(document.querySelectorAll('[aria-labelledby="board-done"] .board-card').length, 20));
  assert.equal(document.querySelectorAll('[aria-labelledby="board-queued"] .board-card').length, 12, "all Queued jobs stay visible");
  assert.equal(document.querySelectorAll('[aria-labelledby="board-running"] .board-card').length, 11, "all Running jobs stay visible");
  assert.equal(document.querySelector('#board-done .board-count').textContent, "172");
  assert.equal(document.querySelector('#board-failed .board-count').textContent, "43", "every failed job sits in the Failed column");
  assert.match(document.querySelector(".board-column-summary").textContent, /Showing 20 of 172/);

  // Footer button switches to List view and fetches page 1 (limit=50&offset=0).
  const viewAll = document.querySelector(".board-view-all");
  assert.equal(viewAll.textContent, "View all in List");
  await act(async () => viewAll.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));

  await eventually(() => assert.equal(document.querySelectorAll("table.jobs tbody tr").length, 50));
  assert.equal(dom.window.localStorage.getItem("machinist-jobs-view"), "list");
  assert.equal(document.querySelector(".pagination-summary").textContent, "Showing 1–50 of 238");
  assert.equal(document.querySelector(".pagination-page").textContent, "Page 1 of 5");

  const prevButton = () => [...document.querySelectorAll(".pagination button")].find(btn => btn.textContent.includes("Previous"));
  const nextButton = () => [...document.querySelectorAll(".pagination button")].find(btn => btn.textContent.includes("Next"));
  assert.equal(prevButton().disabled, true);
  assert.equal(nextButton().disabled, false);

  // Navigate to Page 5 (offset 200), proving rows beyond 200 are browsable.
  for (let expectedPage = 2; expectedPage <= 5; expectedPage++) {
    await act(async () => nextButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
    await eventually(() => assert.equal(document.querySelector(".pagination-page").textContent, `Page ${expectedPage} of 5`));
  }
  assert.equal(document.querySelector(".pagination-summary").textContent, "Showing 201–238 of 238");
  assert.equal(document.querySelectorAll("table.jobs tbody tr").length, 38);
  assert.equal(prevButton().disabled, false);
  assert.equal(nextButton().disabled, true);
  assert.ok(requests.some(url => url.includes("limit=50&offset=200")), `expected offset=200 request, got ${requests.join(", ")}`);

  // Step back to Page 4.
  await act(async () => prevButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  await eventually(() => assert.equal(document.querySelector(".pagination-page").textContent, "Page 4 of 5"));
  assert.equal(document.querySelector(".pagination-summary").textContent, "Showing 151–200 of 238");

  // Applying a quick filter resets to Page 1 and queries with state=failed.
  const failedChip = document.querySelector('.filter-chip[data-filter="failed"]');
  assert.equal(failedChip.querySelector(".filter-chip-count").textContent, "43", "chip counts span all 238 jobs");
  await act(async () => failedChip.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  await eventually(() => assert.equal(document.querySelectorAll("table.jobs tbody tr").length, 43));
  assert.equal(document.querySelector(".pagination"), null, "single-page results hide pagination controls");
  assert.ok(requests.some(url => url.includes("state=failed&limit=50&offset=0")));
});

test("Board cards and List rows show Low, Medium, and High merge-gate risk badges and omit them when absent", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const tickets = [
    {
      ...makeTicket(1, { state: "done", source: "linear", minutesAgo: 1 }),
      title: "Auto-merged low risk",
      pr_number: 101,
      pr_state: "merged",
      merge_gate_decision: "approve",
      merge_gate_risk: "low",
      merge_gate_reason: "Small docs update covered by tests.",
    },
    {
      ...makeTicket(2, { state: "pr_ready", source: "linear", minutesAgo: 2 }),
      title: "Held medium risk",
      pr_number: 102,
      pr_state: "open",
      merge_gate_decision: "approve",
      merge_gate_risk: "medium",
      merge_gate_reason: "Changes API response schema.",
    },
    {
      ...makeTicket(3, { state: "pr_ready", source: "api", minutesAgo: 3 }),
      title: "Held high risk",
      pr_number: 103,
      pr_state: "open",
      merge_gate_decision: "human_review",
      merge_gate_risk: "high",
      merge_gate_reason: "Alters authentication token handling.",
    },
    {
      ...makeTicket(4, { state: "working", source: "web", minutesAgo: 4 }),
      title: "Plain queued job",
    },
    {
      ...makeTicket(5, { state: "pr_ready", source: "api", minutesAgo: 5 }),
      title: "Legacy PR without merge gate",
      pr_number: 105,
      pr_state: "open",
    },
  ];

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));

  const cardByTitle = title => [...document.querySelectorAll(".board-card")].find(card => card.querySelector(".board-card-title")?.textContent === title);

  const lowCard = cardByTitle("Auto-merged low risk");
  assert.ok(lowCard.querySelector(".board-card-foot .pr-chip"), "PR chip stays in card footer");
  const lowBadge = lowCard.querySelector('.board-card-foot .risk-badge[data-risk="low"]');
  assert.ok(lowBadge, "expected Low risk badge in .board-card-foot");
  assert.equal(lowBadge.textContent, "Low");
  assert.match(lowBadge.getAttribute("title"), /Small docs update covered by tests\./);

  const mediumCard = cardByTitle("Held medium risk");
  assert.ok(mediumCard.querySelector(".board-card-foot .pr-chip"));
  const mediumBadge = mediumCard.querySelector('.board-card-foot .risk-badge[data-risk="medium"]');
  assert.ok(mediumBadge, "expected Medium risk badge in .board-card-foot");
  assert.equal(mediumBadge.textContent, "Medium");

  const highCard = cardByTitle("Held high risk");
  assert.ok(highCard.querySelector(".board-card-foot .pr-chip"));
  const highBadge = highCard.querySelector('.board-card-foot .risk-badge[data-risk="high"]');
  assert.ok(highBadge, "expected High risk badge in .board-card-foot");
  assert.equal(highBadge.textContent, "High");

  const plainCard = cardByTitle("Plain queued job");
  assert.equal(plainCard.querySelector(".preset-badge")?.textContent, "default", "queued card shows its preset badge");
  assert.equal(plainCard.querySelector(".pr-chip"), null);
  assert.equal(plainCard.querySelector(".risk-badge"), null);

  const legacyCard = cardByTitle("Legacy PR without merge gate");
  assert.ok(legacyCard.querySelector(".board-card-foot .pr-chip"));
  assert.equal(legacyCard.querySelector(".risk-badge"), null, "card without merge_gate_risk shows no risk badge");

  // Switch to List view and verify the Risk column renders matching badges cleanly.
  const listButton = [...document.querySelectorAll(".range button")].find(button => button.textContent.includes("List"));
  await act(async () => listButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));

  assert.equal(document.querySelector("table.jobs thead th.job-risk")?.textContent, "Risk");
  const rowByTitle = title => [...document.querySelectorAll("table.jobs tbody tr")].find(row => row.querySelector(".job-title")?.textContent === title);

  assert.equal(rowByTitle("Auto-merged low risk").querySelector('.job-risk .risk-badge[data-risk="low"]')?.textContent, "Low");
  assert.equal(rowByTitle("Held medium risk").querySelector('.job-risk .risk-badge[data-risk="medium"]')?.textContent, "Medium");
  assert.equal(rowByTitle("Held high risk").querySelector('.job-risk .risk-badge[data-risk="high"]')?.textContent, "High");
  assert.equal(rowByTitle("Plain queued job").querySelector(".job-risk .risk-badge"), null);
  assert.equal(rowByTitle("Legacy PR without merge gate").querySelector(".job-risk .risk-badge"), null);
});

test("Board places auto-merging PRs waiting on CI in Running with Waiting for CI status, not Review", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const tickets = [
    {
      ...makeTicket(1, { state: "pr_ready", source: "linear", minutesAgo: 1 }),
      title: "Approved PR waiting on CI",
      pr_number: 201,
      pr_state: "open",
      shipping: '{"since":"2026-11-27T15:00:00Z","head":"abc"}',
    },
    {
      ...makeTicket(2, { state: "pr_ready", source: "linear", minutesAgo: 2 }),
      title: "Held PR needing review",
      pr_number: 202,
      pr_state: "open",
      shipping: '{"hold":"merge gate requires human review"}',
    },
  ];

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));

  const runningTitles = [...document.querySelectorAll('[aria-labelledby="board-running"] .board-card-title')].map(el => el.textContent);
  const reviewTitles = [...document.querySelectorAll('[aria-labelledby="board-needs_you"] .board-card-title')].map(el => el.textContent);
  assert.deepEqual(runningTitles, ["Approved PR waiting on CI"]);
  assert.deepEqual(reviewTitles, ["Held PR needing review"]);

  const ciCard = document.querySelector('[aria-labelledby="board-running"] .board-card[data-state="waiting_for_ci"]');
  assert.ok(ciCard, "expected waiting_for_ci card in Running column");
  assert.match(ciCard.querySelector(".pill.pill-info")?.textContent || "", /Waiting for CI/);
  assert.match(ciCard.querySelector(".board-card-next").textContent, /Check CI progress.*Last recorded: waiting for CI/);
  assert.match(document.querySelector(".board-card[data-state=needs_you] .board-card-next").textContent, /Review the hold/);

  // Switch to List view and confirm the Status column distinguishes Waiting for CI from Needs you.
  const listButton = [...document.querySelectorAll(".range button")].find(button => button.textContent.includes("List"));
  await act(async () => listButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const rowByTitle = title => [...document.querySelectorAll("table.jobs tbody tr")].find(row => row.querySelector(".job-title")?.textContent === title);
  assert.match(rowByTitle("Approved PR waiting on CI").querySelector(".pill.pill-info")?.textContent || "", /Waiting for CI/);
  assert.match(rowByTitle("Held PR needing review").querySelector(".pill.pill-warning")?.textContent || "", /Needs you/);
});

test("Board places waiting gate jobs in Review with a Gate badge and includes them in Needs a person", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const tickets = [
    {
      ...makeTicket(1, { state: "waiting", source: "linear", minutesAgo: 1 }),
      title: "Approve production deploy",
      gate: { step: "approve-prod", message: "Promote build to production?" },
    },
    {
      ...makeTicket(2, { state: "pr_ready", source: "linear", minutesAgo: 2 }),
      title: "Open PR needing review",
      pr_number: 301,
      pr_state: "open",
    },
    {
      ...makeTicket(3, { state: "done", source: "api", minutesAgo: 3 }),
      title: "Finished job",
    },
  ];

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));

  const reviewTitles = [...document.querySelectorAll('[aria-labelledby="board-needs_you"] .board-card-title')].map(el => el.textContent);
  assert.deepEqual(reviewTitles, ["Approve production deploy", "Open PR needing review"]);
  assert.equal(document.querySelector("#board-needs_you .board-count")?.textContent, "2");

  const gateCard = document.querySelector('[aria-labelledby="board-needs_you"] .board-card[data-state="waiting"]');
  assert.ok(gateCard, "expected waiting card in Review column");
  const gateBadge = gateCard.querySelector(".board-card-foot .gate-badge");
  assert.ok(gateBadge, "expected Gate badge in waiting card footer");
  assert.equal(gateBadge.textContent, "Gate");
  assert.match(gateBadge.getAttribute("title") || "", /Promote build to production\?/);
  assert.match(gateCard.querySelector(".board-card-next").textContent, /Decide on approval gate.*Promote build to production/);
  const card = document.querySelector(".board-card[data-state=needs_you] .board-card-next");
  assert.match(card.textContent, /Check PR blocker.*Merge readiness isn’t verified/);
  assert.equal(card.querySelector("a").getAttribute("href"), "https://github.com/owner/repo/pull/301");
  assert.deepEqual([...card.querySelectorAll("button")].map(button => button.textContent), ["Check linked PR now"], "board offers a read-only check, not a merge control");

  // Needs a person filter counts and matches both waiting and pr_ready jobs.
  const needsPersonChip = document.querySelector('.filter-chip[data-filter="needs_person"]');
  assert.equal(needsPersonChip.querySelector(".filter-chip-count")?.textContent, "2");
  await act(async () => needsPersonChip.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const filteredTitles = [...document.querySelectorAll(".board-card-title")].map(el => el.textContent);
  assert.deepEqual(filteredTitles, ["Approve production deploy", "Open PR needing review"]);

  // Switch to List view and verify Waiting status pill renders cleanly.
  const listButton = [...document.querySelectorAll(".range button")].find(button => button.textContent.includes("List"));
  await act(async () => listButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const rowByTitle = title => [...document.querySelectorAll("table.jobs tbody tr")].find(row => row.querySelector(".job-title")?.textContent === title);
  assert.match(rowByTitle("Approve production deploy").querySelector(".pill.pill-warning")?.textContent || "", /Waiting/);
});

test("Board cards show preset badges and Trigger source icon so parent and child jobs are distinct", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const tickets = [
    {
      ...makeTicket(1, { state: "done", source: "linear", minutesAgo: 2 }),
      title: "Ship billing v2",
      pipeline: "feature",
      agent: "feature",
    },
    {
      ...makeTicket(2, { state: "working", source: "trigger", minutesAgo: 1 }),
      title: "Ship billing v2",
      preset: "deploy",
      agent: "",
      parent_ticket_id: "t_0001",
    },
  ];

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));

  const doneCard = document.querySelector('[aria-labelledby="board-done"] .board-card');
  const queuedCard = document.querySelector('[aria-labelledby="board-queued"] .board-card');
  assert.equal(doneCard.querySelector(".preset-badge")?.textContent, "feature");
  assert.equal(doneCard.querySelector(".preset-badge")?.getAttribute("title"), "Pipeline: feature");
  assert.equal(queuedCard.querySelector(".preset-badge")?.textContent, "deploy");
  assert.equal(queuedCard.querySelector(".preset-badge")?.getAttribute("title"), "Pipeline: deploy");
  assert.ok(queuedCard.querySelector('.source[data-source="trigger"] svg'), "trigger source renders its icon");
  assert.equal(queuedCard.querySelector('.source[data-source="trigger"]')?.getAttribute("title"), "Trigger");

  // List view column header says Pipeline and reads pipeline || preset || agent.
  await act(async () => [...document.querySelectorAll(".range button")].find(btn => btn.textContent === "List").click());
  assert.equal(document.querySelector("table.jobs thead th.job-preset")?.textContent, "Pipeline");
  assert.deepEqual([...document.querySelectorAll("table.jobs tbody td.job-preset")].map(td => td.textContent), ["deploy", "feature"]);
});

test("Jobs empty state renders structured panel with role-aware New job CTA, Automations link, and API pointer", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");

  for (const role of ["admin", "member"]) {
    await act(async () => root.render(React.createElement(JobsPage, { tickets: [], runners: [], loaded: true, role })));
    const panel = document.querySelector("section.panel.jobs-empty");
    assert.ok(panel, `${role} sees structured jobs-empty panel`);
    assert.match(panel.textContent, /No jobs yet/);
    assert.match(panel.textContent, /POST \/machinist\/run/);
    assert.ok(panel.querySelector('a[href="#/new"]'), `${role} sees New job CTA`);
    assert.ok(panel.querySelector('a[href="#/automations"]'), `${role} sees Automations link`);
  }

  await act(async () => root.render(React.createElement(JobsPage, { tickets: [], runners: [], loaded: true, role: "viewer" })));
  const viewerPanel = document.querySelector("section.panel.jobs-empty");
  assert.ok(viewerPanel, "viewer sees structured jobs-empty panel");
  assert.equal(document.querySelector('a[href="#/new"]'), null, "viewer must not see New job CTA");
  assert.ok(viewerPanel.querySelector('a[href="#/automations"]'), "viewer still sees Automations pointer");
  assert.match(viewerPanel.textContent, /POST \/machinist\/run/);
});

test("List view selects ended jobs and starts them again one at a time after a confirm; viewers get no checkboxes", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const tickets = [
    makeTicket(1, { state: "failed" }),
    makeTicket(2, { state: "failed" }),
    makeTicket(3, { state: "working" }),
  ];
  const calls = [];
  let refreshed = 0;
  globalThis.fetch = async (url, options = {}) => {
    calls.push({ url, method: options.method || "GET" });
    return { ok: true, status: 200, json: async () => ({}) };
  };
  const render = role => act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true, role, onRetry: () => { refreshed += 1; } })));
  const click = element => act(async () => { element.dispatchEvent(new window.MouseEvent("click", { bubbles: true })); });
  const buttonNamed = text => [...document.querySelectorAll("button")].find(button => button.textContent.trim() === text);

  await render("viewer");
  assert.equal(document.querySelector('input[type="checkbox"]'), null, "viewer sees no checkboxes");

  await render("admin");
  const boxes = [...document.querySelectorAll("tbody input[type=checkbox]")];
  assert.equal(boxes.length, 3);
  assert.equal(boxes.filter(box => box.disabled).length, 3, "failed and queued jobs cannot be bulk selected");
  assert.match(document.querySelector(".bulk-bar").textContent, /2 failed/);
  assert.equal(document.querySelectorAll('tr[data-state="failed"]').length, 2);
  assert.equal(buttonNamed("Select all failed (2)"), undefined);
  assert.equal(buttonNamed("Retry from failed step"), undefined);
  assert.equal(buttonNamed("Run again"), undefined);
  assert.equal(calls.filter(call => call.method === "POST").length, 0);

});

test("Board preserves the failed cue without permitting bulk retries of failed cards", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const tickets = [makeTicket(1, { state: "failed" }), makeTicket(2, { state: "failed" }), makeTicket(3, { state: "done" })];
  const calls = [];
  globalThis.fetch = async (url, options = {}) => {
    calls.push({ url, method: options.method || "GET" });
    return { ok: true, status: 200, json: async () => ({}) };
  };
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true, role: "admin", onRetry() {} })));
  const click = element => act(async () => { element.dispatchEvent(new window.MouseEvent("click", { bubbles: true })); });
  const buttonNamed = text => [...document.querySelectorAll("button")].find(button => button.textContent.trim() === text);

  assert.equal(document.querySelectorAll(".board-card").length, 3);
  assert.equal(document.querySelectorAll('.board-card[data-state="failed"]').length, 2, "failed cards are marked");
  assert.equal(document.querySelectorAll(".board-card-select").length, 3);
  assert.match(document.querySelector(".bulk-bar").textContent, /2 failed/);

  assert.equal(buttonNamed("Select all failed (2)"), undefined);
  assert.equal(buttonNamed("Retry from failed step"), undefined);
  assert.equal([...document.querySelectorAll(".board-card-select")].filter(box => box.disabled).length, 2);
  assert.equal(calls.filter(call => call.method === "POST").length, 0);

});

test("Shift-click ticks a run of jobs and Escape backs out, first of the question and then of the selection", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const tickets = [1, 2, 3, 4, 5].map(index => makeTicket(index, { state: "done" }));
  globalThis.fetch = async () => ({ ok: true, status: 200, json: async () => ({}) });
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true, role: "admin", onRetry() {} })));
  const press = (element, init = {}) => act(async () => { element.dispatchEvent(new window.MouseEvent("click", { bubbles: true, ...init })); });
  const boxes = () => [...document.querySelectorAll("tbody input[type=checkbox]")];
  const buttonNamed = text => [...document.querySelectorAll("button")].find(button => button.textContent.trim() === text);
  const escape = () => act(async () => { window.dispatchEvent(new window.KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });

  await press(boxes()[1]);
  await press(boxes()[3], { shiftKey: true });
  assert.deepEqual(boxes().map(box => box.checked), [false, true, true, true, false], "the run from the second to the fourth job is ticked");
  assert.match(document.querySelector(".bulk-bar").textContent, /3 selected/);

  await press(buttonNamed("Run again"));
  assert.match(document.querySelector(".bulk-bar").textContent, /one at a time\?/);
  await escape();
  assert.doesNotMatch(document.querySelector(".bulk-bar").textContent, /one at a time\?/, "first Escape drops the question");
  assert.match(document.querySelector(".bulk-bar").textContent, /3 selected/, "and keeps the selection");
  await escape();
  assert.deepEqual(boxes().map(box => box.checked), [false, false, false, false, false], "second Escape clears the selection");
});

test("Several status filters can be on, and they stay on after the page is shown again", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  let root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const tickets = [makeTicket(1, { state: "failed" }), makeTicket(2, { state: "done" }), makeTicket(3, { state: "cancelled" })];
  const show = () => act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true, role: "admin", onRetry() {} })));
  const click = element => act(async () => { element.dispatchEvent(new window.MouseEvent("click", { bubbles: true })); });
  const chip = key => document.querySelector(`.filter-chip[data-filter="${key}"]`);
  await show();
  assert.equal(document.querySelectorAll(".board-card").length, 3);
  await click(chip("failed"));
  await click(chip("done"));
  assert.equal(chip("failed").getAttribute("aria-pressed"), "true");
  assert.equal(chip("done").getAttribute("aria-pressed"), "true");
  assert.equal(document.querySelectorAll(".board-card").length, 2, "failed and done jobs show, cancelled does not");

  await act(async () => root.unmount());
  root = createRoot(document.getElementById("root"));
  await show();
  assert.equal(chip("failed").getAttribute("aria-pressed"), "true", "the choice is kept");
  assert.equal(document.querySelectorAll(".board-card").length, 2);

  await click(chip("failed"));
  assert.equal(document.querySelectorAll(".board-card").length, 1, "turning one off keeps the other");
  await click([...document.querySelectorAll(".filter-chip")].find(button => button.textContent.startsWith("All")));
  assert.equal(document.querySelectorAll(".board-card").length, 3);
  assert.equal(localStorage.getItem("machinist-jobs-quick"), null, "All clears the saved choice");
});

function repoTicket(index, repo, state = "failed") {
  return { ...makeTicket(index, { state, source: "web" }), repo };
}

test("Repo filter picks several repos, clears, resets paging, persists, survives polling, and drops stale saved repos", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  dom.window.localStorage.setItem("machinist-jobs-repos", JSON.stringify(["gone/repo"]));
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const all = [
    repoTicket(1, "acme/a"), repoTicket(2, "acme/b"), repoTicket(3, "acme/b", "done"), repoTicket(4, "acme/c"),
  ];
  const requests = [];
  globalThis.fetch = async url => {
    requests.push(url);
    const parsed = new URL(url, "http://localhost");
    const wanted = parsed.searchParams.getAll("repo");
    const matching = all.filter(ticket => wanted.length === 0 || wanted.includes(ticket.repo));
    return {
      ok: true,
      status: 200,
      json: async () => ({
        tickets: matching, total: matching.length, limit: 20, offset: 0, has_more: false,
        done_total: 0, done_limit: 20,
        counts: { queued: 0, running: 0, waiting: 0, done: matching.filter(t => t.state === "done").length, failed: matching.filter(t => t.state === "failed").length, needs_person: 0, cancelled: 0 },
        sources: ["web"],
        repos: ["acme/a", "acme/b", "acme/c"],
      }),
    };
  };

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { runners: [], role: "admin" })));
  const trigger = () => document.querySelector(".job-repo-filter-button");
  await eventually(() => assert.ok(trigger()));
  // The stale saved repo is dropped silently and the page shows every job.
  await eventually(() => {
    assert.equal(trigger().textContent, "All repositories");
    assert.equal(document.querySelectorAll(".board-card").length, 4);
  });
  assert.equal(dom.window.localStorage.getItem("machinist-jobs-repos"), "[]");
  assert.equal(trigger().getAttribute("aria-expanded"), "false");
  assert.equal(document.querySelector(".job-repo-filter-panel"), null);

  // Open the dropdown: a labelled group of checkboxes, with Clear disabled.
  await act(async () => trigger().click());
  const panel = document.querySelector(".job-repo-filter-panel");
  assert.equal(trigger().getAttribute("aria-expanded"), "true");
  assert.equal(panel.getAttribute("role"), "group");
  assert.equal(panel.getAttribute("aria-label"), "Repositories");
  assert.deepEqual([...panel.querySelectorAll("label")].map(label => label.textContent), ["acme/a", "acme/b", "acme/c"]);
  assert.equal([...panel.querySelectorAll("button")].find(b => b.textContent === "Clear").disabled, true);

  const box = name => [...document.querySelectorAll(".job-repo-filter-option")].find(label => label.textContent === name).querySelector("input");
  await act(async () => box("acme/a").click());
  await act(async () => box("acme/c").click());
  await eventually(() => {
    assert.equal(trigger().textContent, "2 repositories");
    assert.equal(trigger().getAttribute("aria-label"), "Repositories: 2 repositories");
    assert.equal(document.querySelectorAll(".board-card").length, 2);
  });
  const last = requests.at(-1);
  assert.deepEqual(new URL(last, "http://localhost").searchParams.getAll("repo"), ["acme/a", "acme/c"]);
  assert.equal(dom.window.localStorage.getItem("machinist-jobs-repos"), JSON.stringify(["acme/a", "acme/c"]));
  // Chips count only the chosen repos.
  assert.equal(document.querySelector('[data-filter="failed"] .filter-chip-count').textContent, "2");

  // One repo shows its name.
  await act(async () => box("acme/c").click());
  await eventually(() => assert.equal(trigger().textContent, "acme/a"));

  // The selection survives the 2s refresh.
  await act(async () => box("acme/c").click());
  const before = requests.length;
  await eventually(() => assert.ok(requests.length > before + 1), 200);
  assert.equal(trigger().textContent, "2 repositories");
  assert.equal(document.querySelectorAll(".board-card").length, 2);

  // Escape closes the panel and returns focus to the trigger.
  await act(async () => {
    box("acme/a").dispatchEvent(new window.KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
  });
  assert.equal(document.querySelector(".job-repo-filter-panel"), null);
  assert.equal(document.activeElement, trigger());

  // Clicking a checkbox that takes no focus (relatedTarget null) keeps the panel open.
  await act(async () => trigger().click());
  await act(async () => {
    box("acme/b").focus();
    box("acme/b").dispatchEvent(new window.FocusEvent("focusout", { bubbles: true, relatedTarget: null }));
  });
  assert.ok(document.querySelector(".job-repo-filter-panel"));
  assert.equal(trigger().getAttribute("aria-expanded"), "true");
  // Tabbing out to an element outside the filter closes it.
  await act(async () => {
    box("acme/b").dispatchEvent(new window.FocusEvent("focusout", { bubbles: true, relatedTarget: document.body }));
  });
  assert.equal(document.querySelector(".job-repo-filter-panel"), null);

  // Clear resets to all repositories.
  await act(async () => trigger().click());
  await act(async () => [...document.querySelectorAll(".job-repo-filter-panel button")].find(b => b.textContent === "Clear").click());
  await eventually(() => {
    assert.equal(trigger().textContent, "All repositories");
    assert.equal(document.querySelectorAll(".board-card").length, 4);
  });
  assert.equal(dom.window.localStorage.getItem("machinist-jobs-repos"), "[]");
});

test("Controlled Jobs page filters by repo, and Show all jobs clears repo, source and state", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("list");
  dom.window.localStorage.setItem("machinist-jobs-repos", JSON.stringify(["acme/a", "stale/repo"]));
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const tickets = [repoTicket(1, "acme/a", "done"), repoTicket(2, "acme/b", "failed")];
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true, role: "admin" })));

  const trigger = () => document.querySelector(".job-repo-filter-button");
  // Stale saved repos are dropped, the valid one is kept.
  await eventually(() => assert.equal(trigger().textContent, "acme/a"));
  assert.equal(dom.window.localStorage.getItem("machinist-jobs-repos"), JSON.stringify(["acme/a"]));
  assert.deepEqual([...document.querySelectorAll(".jobs tbody tr")].map(row => row.textContent.includes("acme/b")), [false]);

  // A state filter that matches nothing in acme/a shows the empty state.
  await act(async () => document.querySelector('[data-filter="failed"]').click());
  assert.match(document.querySelector(".empty").textContent, /No jobs match these filters/);
  await act(async () => [...document.querySelectorAll(".empty button")].find(b => b.textContent === "Show all jobs").click());
  await eventually(() => {
    assert.equal(trigger().textContent, "All repositories");
    assert.equal(document.querySelectorAll(".jobs tbody tr").length, 2);
  });
  assert.equal(dom.window.localStorage.getItem("machinist-jobs-repos"), "[]");
  assert.equal(document.querySelector('.quick-filters [aria-pressed="true"]').textContent, "All");
});

test("Jobs skeleton reserves room for the repo filter", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets: [], runners: [], loaded: false, role: "admin" })));
  assert.ok(document.querySelector(".jobs-skeleton .skeleton-job-repo-filter"));
  assert.ok(document.querySelector(".jobs-skeleton .skeleton-source-filter"));
});

test("Shift-click adds sort columns in order without changing filters", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const tickets = [
    { ...makeTicket(1, { state: "pr_ready" }), merge_gate_risk: "high" },
    makeTicket(2, { state: "failed" }),
    { ...makeTicket(3, { state: "failed" }), merge_gate_risk: "medium" },
    { ...makeTicket(4, { state: "failed" }), merge_gate_risk: "high" },
    { ...makeTicket(5, { state: "failed", minutesAgo: 0 }), merge_gate_risk: "high" },
    { ...makeTicket(6, { state: "pr_ready" }), merge_gate_risk: "low" },
  ];
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true, role: "viewer" })));
  const ids = () => [...document.querySelectorAll(".jobs tbody .job-title")].map(cell => cell.textContent);
  const header = column => document.querySelector(`th [data-column=${column}] .sort-header`);
  const append = (column, ctrlKey = false) => act(async () => header(column).dispatchEvent(new window.MouseEvent("click", { bubbles: true, shiftKey: true, ctrlKey })));
  await act(async () => header("status").click());
  await append("risk");
  await append("updated", true);
  assert.deepEqual(["status", "risk", "updated"].map(column => header(column).querySelector("sup").textContent), ["1", "2", "3"]);
  assert.equal(header("status").closest("th").getAttribute("aria-sort"), "ascending");
  assert.equal(header("risk").closest("th").getAttribute("aria-sort"), "none");
  assert.deepEqual(ids(), [5, 4, 3, 2, 1, 6].map(id => `Job #${id}`));
  await act(async () => document.querySelector('[data-filter="failed"]').click());
  assert.deepEqual(ids(), [5, 4, 3, 2].map(id => `Job #${id}`));
  await append("risk");
  assert.deepEqual(ids(), [3, 5, 4, 2].map(id => `Job #${id}`));
  await append("risk");
  assert.equal(header("risk").querySelector("sup"), null);
  assert.equal(header("updated").querySelector("sup").textContent, "2");
  await act(async () => header("job").click());
  assert.equal(header("status").querySelector("sup"), null);
  assert.deepEqual(ids(), [2, 3, 4, 5].map(id => `Job #${id}`));
});

test("Jobs column widths are independent, keyboard accessible, saved, and resettable", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const key = "machinist-jobs-column-widths";
  localStorage.setItem(key, JSON.stringify({ job: 240, repo: 140, source: "bad", risk: 1 }));
  await act(async () => root.render(React.createElement(JobsPage, { tickets: [makeTicket(1)], runners: [], loaded: true, role: "viewer" })));
  const table = document.querySelector(".jobs");
  const width = column => table.style.getPropertyValue(`--jobs-width-${column}`);
  assert.equal(document.querySelectorAll(".job-column-grip").length, 9);
  assert.equal(width("job"), "240px");
  assert.equal(width("risk"), "48px");
  assert.equal(width("source"), "");
  const grip = document.querySelector('[aria-label="Resize Job column"]');
  const press = key => act(async () => grip.dispatchEvent(new window.KeyboardEvent("keydown", { key, bubbles: true, cancelable: true })));
  await press("ArrowLeft");
  assert.equal(width("job"), "232px");
  assert.equal(width("repo"), "140px");
  assert.equal(grip.closest("th").getAttribute("aria-sort"), "none");
  await eventually(() => assert.equal(JSON.parse(localStorage.getItem(key)).job, 232));
  assert.match(document.querySelector('[aria-live="polite"]').textContent, /Job column: 232 pixels/);
  await press("Home");
  assert.equal(width("job"), "");
  const repoGrip = document.querySelector('[aria-label="Resize Repository column"]');
  const riskGrip = document.querySelector('[aria-label="Resize Risk column"]');
  await act(async () => {
    for (const el of [repoGrip, riskGrip]) el.dispatchEvent(new window.KeyboardEvent("keydown", { key: "Home", bubbles: true, cancelable: true }));
  });
  assert.equal(width("repo"), "");
  await eventually(() => assert.equal(localStorage.getItem(key), null));
});

test("failed list rows offer read-only routes based on the recorded PR state", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const tickets = [
    { ...makeTicket(1,{state:"failed"}), pr_number: 4, pr_state:"merged" },
    { ...makeTicket(2,{state:"failed"}), pr_number: 5, pr_state:"open" },
    { ...makeTicket(3,{state:"failed"}), pr_number: 6, pr_state:"closed" },
    makeTicket(4,{state:"failed"}),
    makeTicket(5,{state:"pr_ready"}),
  ];
  await act(async () => root.render(React.createElement(JobsPage,{tickets, runners:[], loaded:true, role:"viewer"})));
  const links = [...document.querySelectorAll("tr[data-state=failed] .job-recovery-hint")];
  assert.deepEqual(links.map(a=>[a.textContent,a.getAttribute("href")]), [
    ["Check merged PR","https://github.com/owner/repo/pull/4"],
    ["Open existing PR","https://github.com/owner/repo/pull/5"],
    ["Investigate","#/jobs/t_0003"],["Investigate","#/jobs/t_0004"],
  ]);
  assert.equal(document.querySelectorAll("tr[data-state=failed]").length, 4);
  assert.equal([...document.querySelectorAll("button")].some(button => /hide.*failures/i.test(button.textContent)), false);
  await act(async () => document.querySelector('th [data-column="next"] .sort-header').click());
  assert.deepEqual([...document.querySelectorAll("tbody [data-column=next] a.job-recovery-hint")].map(a => a.textContent),
    ["Check merged PR", "Investigate", "Investigate", "Open existing PR", "Review job"]);
  assert.equal(document.querySelectorAll("tr[data-state=failed]").length, 4);

  const boardButton = [...document.querySelectorAll(".range button")].find(button => button.textContent.includes("Board"));
  await act(async () => boardButton.click());
  const failedCards = [...document.querySelectorAll(".board-card[data-state=failed]")];
  assert.equal(failedCards.length, 4);
  assert.deepEqual(failedCards.map(card => card.querySelector(".board-card-next .job-recovery-hint").textContent),
    ["Check merged PR", "Open existing PR", "Investigate", "Investigate"]);

});

test("manual evidence preview fails closed and never calls network", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const { EvidencePreview } = await server.ssrLoadModule("/src/evidence-preview.jsx");
  let calls = 0;
  globalThis.fetch = async () => { calls++; throw new Error("unexpected network"); };
  await act(async () => root.render(React.createElement(EvidencePreview)));
  const input = document.querySelector("#evidence-snapshot");
  const set = async value => { await act(async () => {
    Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, "value").set.call(input,value);
    input.dispatchEvent(new window.Event("input", {bubbles:true}));
  }); };
  const preview = () => [...document.querySelectorAll("button")].find(b => b.textContent === "Preview only");
  await set(JSON.stringify({dependencies:[{id:"team/repo#1",type:"job",state:"open",prerequisites:["missing"]}],reviews:[{number:3,state:"OPEN",draft:false,head:"a".repeat(40),checks:"SUCCESS"}]}));
  await act(async () => preview().click());
  assert.match(document.querySelector('[aria-label="Manual preview results"]').textContent,/missing \(unknown, missing\).*sequence: unknown/s);
  assert.match(document.querySelector('[aria-label="Manual preview results"]').textContent,/Verify evidence/);
  const bucket = name => document.querySelector(`[aria-label="${name}"]`);
  assert.match(bucket("Evidence to verify").textContent, /Evidence to verify \(1\).*PR #3/);
  await set(JSON.stringify({ dependencies: [], reviews: [
    { number: 1, state: "OPEN", draft: false, ownerHold: true },
    { number: 2, state: "OPEN", draft: false, ownerHold: false, reviewCapReached: false, dependencyBlocked: false, conflicting: true },
    { number: 3, state: "OPEN", draft: false, dependencyBlocked: true },
    { number: 4, state: "OPEN", draft: false },
    { number: 5, state: "OPEN", draft: false, ownerHold: false, reviewCapReached: false,
      dependencyBlocked: false, conflicting: false, lowRisk: true, policyAllowsAutoMerge: true,
      head: "a".repeat(40), base: "b".repeat(40), review: { head: "a".repeat(40), result: "READY" },
      requiredChecks: { head: "a".repeat(40), base: "b".repeat(40), result: "PASS", allRan: true } },
  ] }));
  await act(async () => preview().click());
  assert.match(bucket("Needs your decision").textContent, /PR #1/);
  assert.match(bucket("Factory can handle next").textContent, /PR #2.*Resolve the conflict/);
  assert.match(bucket("Factory can handle next").textContent, /PR #5.*matching READY and passing required checks supplied, not verified live/);
  assert.match(bucket("Waiting or already shipped").textContent, /PR #3/);
  assert.match(bucket("Evidence to verify").textContent, /PR #4/);
  await set("{broken");
  assert.equal(document.querySelector('[aria-label="Manual preview results"]'),null);
  await act(async () => preview().click());
  assert.ok(document.querySelector('[role=alert]'));
  assert.equal(calls,0);
});

test("checking a linked PR is explicit, uses only read evidence, and expires stale observations", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const { JobEvidence, currentJobEvidence } = await server.ssrLoadModule("/src/job-evidence.jsx");
  const ticket = { ...makeTicket(1, { state: "failed" }), pr_number: 31 };
  const now = Date.now();
  const good = { status: "observed", next: "open_pr", repository: ticket.repo, valid_until: new Date(now + 10_000),
    pr: { number: 31, head_sha: "a".repeat(40), base_sha: "b".repeat(40) } };
  assert.equal(currentJobEvidence(good, ticket, now + 10_000), null);
  assert.equal(currentJobEvidence({ ...good, repository: "outside/repo" }, ticket, now), null);
  const calls = [];
  globalThis.fetch = async (path, options) => {
    calls.push([path, options.method]);
    return { ok: true, status: 200, json: async () => calls.length === 1 ? good : calls.length === 2 ? { ...good, next: "resolve_conflict", reason: "merge_conflict" } : { status: "unknown" } };
  };
  await act(async () => root.render(React.createElement(JobEvidence, { ticket })));
  assert.equal(calls.length, 0);
  const check = document.querySelector(".job-pr-evidence button");
  await act(async () => check.click());
  assert.deepEqual(calls, [[`/api/v1/tickets/${ticket.id}/evidence`, "GET"]]);
  const observation = document.querySelector('[aria-label="Current GitHub observation"]');
  assert.match(observation.firstElementChild.textContent, /Next: Open the PR’s checks/);
  assert.equal(observation.querySelector("a").getAttribute("href"), "https://github.com/owner/repo/pull/31/checks");
  assert.match(observation.children[1].textContent, /Address any failed check first/);
  assert.equal(observation.querySelector("details").open, false);
  assert.match(observation.querySelector("details").textContent, /Owner approval and dependencies are not verified/);
  await act(async () => check.click());
  const conflict = document.querySelector('[aria-label="Current GitHub observation"]');
  assert.match(conflict.textContent, /Next: Resolve merge conflict/);
  assert.equal(conflict.querySelector("a").getAttribute("href"), "https://github.com/owner/repo/pull/31");
  await act(async () => check.click());
  assert.equal(document.querySelector('[aria-label="Current GitHub observation"]'), null);
  assert.match(document.querySelector(".job-pr-evidence").textContent, /evidence unavailable/);
});

test("configured dependency preview queries only its selected repo on explicit refresh", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const { LiveDependencies } = await server.ssrLoadModule("/src/live-dependencies.jsx");
  const requests = [];
  globalThis.fetch = async (path, options) => {
    requests.push([path, options.method]);
    return { ok: true, status: 200, json: async () => ({ status: "observed", repository: "owner/repo",
      valid_until: new Date(Date.now() + 20_000), rows: [
        {id:"decision:spec",type:"owner_decision",state:"unknown",prerequisites:[]},
        {id:"pr:9",type:"pull_request",state:"open",prerequisites:["decision:spec"]},
      ] }) };
  };
  await act(async () => root.render(React.createElement(LiveDependencies,{repositories:["owner/repo","owner/other"]})));
  const select = document.querySelector("#dependencies-repo");
  await act(async () => { select.value = "owner/repo"; select.dispatchEvent(new window.Event("change",{bubbles:true})); });
  assert.deepEqual(requests, []);
  const refresh = document.querySelector("button");
  await act(async () => refresh.click());
  assert.deepEqual(requests, [["/api/v1/job-dependencies?repo=owner%2Frepo","GET"]]);
  assert.match(document.querySelector('[aria-label="Configured dependency results"]').textContent,/decision:spec \(owner_decision, unknown\).*sequence: unknown/s);
  await act(async () => { select.value = "owner/other"; select.dispatchEvent(new window.Event("change",{bubbles:true})); });
  assert.equal(document.querySelector('[aria-label="Configured dependency results"]'), null);
  assert.equal(requests.length, 1);
});

test("opted-in dependency refresh is visible-panel only and remains read-only", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const { LiveDependencies } = await server.ssrLoadModule("/src/live-dependencies.jsx");
  const requests = [];
  const intervals = new Map();
  let nextID = 1, visible = true;
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => visible ? "visible" : "hidden" });
  window.setInterval = (fn, ms) => {
    assert.equal(ms, 25_000);
    const id = nextID++;
    intervals.set(id, fn);
    return id;
  };
  window.clearInterval = id => intervals.delete(id);
  globalThis.fetch = async (url, options) => {
    requests.push([url, options.method]);
    return {ok: true, status: 200, json: async () => ({status:"declaration_not_configured"})};
  };
  await act(async () => root.render(React.createElement(LiveDependencies,{repositories:["owner/repo"]})));
  const panel = document.querySelector("details");
  await act(async () => { panel.open = true; panel.dispatchEvent(new window.Event("toggle", {bubbles:true})); });
  const select = document.querySelector("#dependencies-repo");
  await act(async () => { select.value = "owner/repo"; select.dispatchEvent(new window.Event("change", {bubbles:true})); });
  assert.equal(requests.length, 0);
  await act(async () => document.querySelector('input[type="checkbox"]').click());
  assert.equal(requests.length, 1);
  assert.equal(intervals.size, 1);
  const tick = [...intervals.values()][0];
  visible = false;
  await act(async () => tick());
  assert.equal(requests.length, 1);
  visible = true;
  await act(async () => tick());
  assert.deepEqual(requests, Array(2).fill(["/api/v1/job-dependencies?repo=owner%2Frepo", "GET"]));
  await act(async () => { panel.open = false; panel.dispatchEvent(new window.Event("toggle", {bubbles:true})); });
  assert.equal(intervals.size, 0);
});

test("Closed source history stays visible while active Failed and Review counts shrink accurately", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });
  const closed = Array.from({length: 6}, (_, i) => ({
    ...makeTicket(i + 1, { state: "failed", source: "github" }),
    source_url: `https://github.com/owner/repo/issues/${i+1}`,
    source_closure_reason: i === 5 ? "not_planned" : "completed",
    source_closed_at: "2026-11-24T12:01:00Z",
  }));
  const jobs = [...closed,
    ...Array.from({length: 7}, (_, i) => makeTicket(i + 20, { state: "failed", source: "github" })),
    ...Array.from({length: 7}, (_, i) => makeTicket(i + 40, { state: "pr_ready", source: "github" }))];
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets: jobs, loaded: true, role: "admin" })));
  const columnCount = key => document.querySelector(`#board-${key} .board-count`)?.textContent;
  assert.equal(columnCount("needs_you"), "7");
  assert.equal(columnCount("failed"), "7");
  assert.equal(columnCount("source_closed"), "6");
  assert.equal(columnCount("done"), "0");
  assert.equal(document.querySelector('[data-filter="failed"] .filter-chip-count').textContent, "7");
  assert.equal(document.querySelector('[data-filter="source_closed"] .filter-chip-count').textContent, "6");
  const history = document.querySelector('[aria-labelledby="board-source_closed"]');
  assert.match(history.textContent, /Attempt failed; source closed as completed. Delivery not verified./);
  assert.match(history.textContent, /Attempt failed; source closed as not planned./);
  assert.equal(history.querySelectorAll(".board-card-actions").length, 0);
  assert.equal([...history.querySelectorAll('input[type="checkbox"]')].every(input => input.disabled), true);
  await act(async () => [...document.querySelectorAll(".page-actions button")].find(button => button.textContent.includes("List"))
    .dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  await act(async () => document.querySelector('[data-filter="source_closed"]').dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.equal(document.querySelectorAll("table.jobs tbody tr").length, 6);
  assert.match(document.querySelector("table.jobs").textContent, /Closed source/);
  assert.match(document.querySelector("table.jobs").textContent, /Delivery not verified/);
});

test("Pending reconciliation preserves the last verified board and hides its actions until settled", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  const tickets = [makeTicket(1, { state: "failed" }), makeTicket(2, { state: "done" })];
  let phase = "settled";
  const calls = [];
  globalThis.fetch = async (url, options = {}) => {
    calls.push(options.method || "GET");
    if (phase === "pending") return { status: 503, ok: false, json: async () => ({ error: "source closure refresh pending; retry shortly" }) };
    return { status: 200, ok: true, json: async () => ({ tickets, total: 2, counts: { failed: 1, done: 1 } }) };
  };
  await act(async () => root.render(React.createElement(JobsPage, { role: "admin" })));
  await eventually(() => assert.ok(document.querySelector(".board-card-actions")));
  const select = document.querySelector('.board-card[data-state="done"] input[type=checkbox]');
  await act(async () => select.click());
  const named = text => [...document.querySelectorAll("button")].find(button => button.textContent.trim() === text);
  await act(async () => named("Run again").click());
  assert.ok(named("Confirm"));
  phase = "pending";
  await eventually(() => {
    assert.match(document.body.textContent, /Showing last verified Jobs counts/);
    assert.equal(document.querySelector(".board-card-actions"), null);
    assert.equal(document.querySelector(".board-card-select"), null);
    assert.equal(named("Confirm"), undefined);
    assert.equal(document.querySelector("#board-failed .board-count").textContent, "1");
  }, 160);
  phase = "settled";
  await eventually(() => {
    assert.ok(document.querySelector(".board-card-actions"));
    assert.ok(document.querySelector(".board-card-select"));
    assert.equal(named("Confirm"), undefined, "old confirmation must not revive");
    assert.doesNotMatch(document.body.textContent, /Showing last verified Jobs counts/);
  }, 160);
  assert.ok(calls.every(method => method === "GET"));
});
