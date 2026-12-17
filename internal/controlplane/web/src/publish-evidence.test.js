import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

test("publish recovery reads evidence automatically without sending a retry", async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  const calls = [];
  const evidence = {
    status: "observed", repository: "owner/repo", pushed_head: "a".repeat(40),
    pr: { number: 31 }, reason: "pushed_commit_open_pr", next: "open_pr", valid_until: new Date(Date.now() + 25_000).toISOString(),
  };
  globalThis.fetch = async (url, init) => {
    calls.push([url, init?.method || "GET"]);
    return { ok: true, status: 200, json: async () => evidence };
  };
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
  const { PublishEvidence } = await server.ssrLoadModule("/src/job-evidence.jsx");
  const render = async key => act(async () => root.render(React.createElement(PublishEvidence, { key, ticket: { id: "t_1", repo: "owner/repo" } })));
  await render("saved");
  assert.deepEqual(calls, [["/api/v1/tickets/t_1/evidence", "GET"]]);
  assert.equal(document.querySelector("a")?.href, "https://github.com/owner/repo/pull/31");
  assert.match(document.body.textContent, /Do not rerun/);
  Object.assign(evidence, { reason: "pushed_commit_conflict_pr", next: "resolve_conflict" });
  await render("conflict");
  assert.match(document.body.textContent, /Resolve the merge conflict on this PR. Do not rerun/);
  assert.equal(document.querySelector("a")?.href, "https://github.com/owner/repo/pull/31");
  Object.assign(evidence, { pr: null });
  await render("malformed");
  assert.doesNotMatch(document.body.textContent, /No PR was found/);
  Object.assign(evidence, { status: "unknown", reason: "pushed_branch_changed" });
  await render("changed");
  assert.match(document.body.textContent, /changed/);
  assert.equal(document.querySelector("a"), null);
  assert.ok(calls.every(([, method]) => method === "GET"));
});
