import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

async function eventually(check, attempts = 60) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

async function setup(context, { url, fetchImpl }) {
  const dom = new JSDOM('<div id="root"></div>', { url });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  globalThis.fetch = fetchImpl;
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    dom.window.close();
    for (const [name, descriptor] of previous) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  });
  return { server, render: element => act(async () => { root.render(element); }) };
}

const ticket = (id, state, extra = {}) => ({
  id, title: `Job ${id}`, repo: "example/app", agent: "ship", pipeline: "ship", state, source: "web",
  created_at: "2026-12-01T10:00:00Z", updated_at: "2026-12-01T10:05:00Z", ...extra,
});
const refusal = "step publish: GitHub rejected the push: ! [remote rejected] HEAD -> machinist/t_2 (refusing to allow a GitHub App to create or update workflow `.github/workflows/ci.yml` without `workflows` permission)";

test("only failed cards get Retry as new job, and a permission rejection disables it with a tooltip", { timeout: 30000 }, async context => {
  const tickets = [ticket("t_ok", "done"), ticket("t_fail", "failed"), ticket("t_perm", "failed")];
  const details = {
    t_fail: { ticket: tickets[1], entries: [{ kind: "message", body: "step test: tests failed" }], runs: [] },
    t_perm: { ticket: tickets[2], entries: [{ kind: "message", body: refusal }], runs: [] },
  };
  const env = await setup(context, {
    url: "http://localhost/#/jobs",
    fetchImpl: async url => {
      const id = decodeURIComponent(String(url).split("/api/v1/tickets/")[1] || "");
      if (details[id]) return reply(200, details[id]);
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { JobsPage } = await env.server.ssrLoadModule("/src/jobs-page.jsx");
  await env.render(React.createElement(JobsPage, { tickets, loaded: true, onSignedOut: () => {} }));

  const cards = () => [...document.querySelectorAll(".board-card")];
  const card = id => cards().find(item => item.querySelector(`a[href="#/jobs/${id}"]`));
  assert.equal(card("t_ok").textContent.includes("Retry as new job"), false, "a done card has no retry button");

  for (const id of ["t_fail", "t_perm"]) {
    const link = [...card(id).querySelectorAll("a")].find(a => a.textContent.includes("Review recovery"));
    assert.ok(link);
    assert.equal(link.getAttribute("href"), `#/jobs/${id}`);
  }

  await env.render(React.createElement(JobsPage, { tickets, loaded: true, role: "viewer", onSignedOut: () => {} }));
  assert.equal(document.body.textContent.includes("Retry as new job"), false, "viewers cannot start jobs");
});

test("the New job form opens pre-filled from the failed job and starts nothing by itself", { timeout: 30000 }, async context => {
  const calls = [];
  const env = await setup(context, {
    url: "http://localhost/#/new?retry=t_fail",
    fetchImpl: async (url, options = {}) => {
      calls.push(`${options.method || "GET"} ${url}`);
      if (url === "/api/v1/pipelines") return reply(200, { default: "ship", pipelines: [
        { name: "ship", steps: [{ name: "code", agents: [] }] },
        { name: "review", steps: [{ name: "code", agents: [] }] },
      ] });
      if (url === "/api/v1/repositories") return reply(200, { repositories: ["example/other", "example/app"] });
      if (url === "/api/v1/runners") return reply(200, { runners: [] });
      if (url === "/api/v1/tickets/t_fail") return reply(200, {
        ticket: ticket("t_fail", "failed", { pipeline: "review", base_branch: "develop", harness: "codex", model: "gpt-5" }),
        entries: [{ kind: "request", body: "Add a button" }, { kind: "message", body: "step test: tests failed" }],
        recovery: { action: "investigate", run_id: "run_fixture", step: "test", status: "failed" },
        runs: [{ failed_step: "test" }],
      });
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { NewJobPage } = await env.server.ssrLoadModule("/src/new-job-page.jsx");
  await env.render(React.createElement(NewJobPage, { retryID: "t_fail", onSignedOut: () => {} }));

  await eventually(() => assert.match(document.querySelector("#new-job-prompt").value, /run run_fixture; stopped at test; run status failed/));
  assert.equal(document.querySelector("#new-job-repo").value, "example/app");
  assert.equal(document.querySelector("#new-job-pipeline").value, "");
  assert.equal(document.querySelector("#new-job-pipeline").disabled, true);
  assert.doesNotMatch(document.querySelector("#new-job-prompt").value, /Add a button|tests failed/);
  assert.match(document.querySelector(".page-warning").textContent, /cannot start a job/);
  assert.ok([...document.querySelectorAll("button")].some(button => button.textContent === "Copy investigation prompt"));
  assert.equal(document.querySelector('button[type="submit"]'), null);
  await act(() => document.querySelector("form").dispatchEvent(new window.Event("submit", { bubbles: true, cancelable: true })));
  assert.equal(calls.some(call => call.startsWith("POST")), false, "even deliberate form submission is blocked for a draft");

});

test("the New job form says so when the retried job cannot be loaded", { timeout: 30000 }, async context => {
  const env = await setup(context, {
    url: "http://localhost/#/new?retry=t_gone",
    fetchImpl: async url => {
      if (url === "/api/v1/pipelines") return reply(200, { default: "ship", pipelines: [{ name: "ship", steps: [] }] });
      if (url === "/api/v1/repositories") return reply(200, { repositories: ["example/app"] });
      if (url === "/api/v1/runners") return reply(200, { runners: [] });
      return reply(404, { error: "no such job" });
    },
  });
  const { NewJobPage } = await env.server.ssrLoadModule("/src/new-job-page.jsx");
  await env.render(React.createElement(NewJobPage, { retryID: "t_gone", onSignedOut: () => {} }));
  await eventually(() => assert.match(document.querySelector(".page-warning").textContent, /not available from job t_gone/));
  assert.equal(document.querySelector("#new-job-prompt").value, "");
});
