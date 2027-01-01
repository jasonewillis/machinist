import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

const now = new Date().toISOString();
const ticket = { id: "t_1", title: "Fix the toasts", repo: "owner/repo", agent: "default", created_at: now, updated_at: now };

test("assisted recovery submits the edited instruction on the selected attempt only", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET", body: init.body });
    if (url.endsWith("/rerun")) {
      return { ok: true, status: 200, json: async () => ({ ...ticket, state: "working" }) };
    }
    return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
  };
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  let refreshed = 0;
  const detail = {
    ticket: { ...ticket, state: "failed" },
    recovery: { eligible: true, reason: "Saved checkpoint timed out.", step: "review", run_id: "run_1" },
    steps: [{ name: "checkout", agents: [] }, { name: "implement", agents: [] }, { name: "review", agents: [] }],
    runs: [{ id: "run_1", status: "failed", failed_step: "review", checkpoint: true, started_at: now, ended_at: now }],
  };
  await act(async () => root.render(React.createElement(JobView, { detail, onChange: () => { refreshed++; } })));

  const fields = [...document.querySelectorAll('section[aria-label="Recovery plan"] textarea')];
  assert.equal(fields.length, 2);
  const retryButton = [...document.querySelectorAll('section[aria-label="Recovery plan"] button')].find(button => button.textContent.includes("Retry from review"));
  assert.ok(retryButton);
  assert.equal(retryButton.disabled, true);
  assert.equal(calls.filter(call => call.method === "POST").length, 0);
  const setValue = Object.getOwnPropertyDescriptor(dom.window.HTMLTextAreaElement.prototype, "value").set;
  const changed = "The runner connection is healthy again.";
  const instruction = "Review the preserved change without rebuilding it.";
  await act(async () => {
    for (const [field, text] of [[fields[0], changed], [fields[1], instruction]]) {
      setValue.call(field, text);
      field.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    }
  });
  assert.equal(retryButton.disabled, false);
  await act(async () => retryButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const posts = calls.filter(call => call.method === "POST");
  assert.equal(posts.length, 1);
  assert.equal(posts[0].url, "/api/v1/tickets/t_1/rerun");
  assert.deepEqual(JSON.parse(posts[0].body), {
    from_step: "review", recovery_run_id: "run_1", recovery_note: changed, recovery_instruction: instruction,
  });
  assert.equal(refreshed, 1);
});
