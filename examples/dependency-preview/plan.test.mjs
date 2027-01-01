import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { dependencyPreview, dependencyClearChanges } from "./plan.mjs";

const fixture = JSON.parse(readFileSync(new URL("./fixture.json", import.meta.url)));
test("sequence and impact are separate, including direct versus partial unlocks", () => {
  const { rows, bySequence, byImpact } = dependencyPreview(fixture);
  const spec = rows.find(row => row.id === "owner/spec-decision");
  assert.deepEqual(spec.unblocksNow, ["example/team#1"]);
  assert.deepEqual(spec.helpsUnblock, ["example/team#2", "example/team#3"]);
  assert.equal(rows.find(row => row.id === "example/team#2").sequence, 3);
  assert.deepEqual(bySequence, ["check/ci", "owner/spec-decision", "example/team#1", "example/team#3", "example/team#2"]);
  assert.deepEqual(byImpact, ["owner/spec-decision", "check/ci"]);
  assert.ok(rows.every(row => !row.executable));
  assert.deepEqual(dependencyPreview([...fixture].reverse()), dependencyPreview(fixture));
});
test("fresh observations detect dependency-clear transitions without dispatch", () => {
  const after = fixture.map(r => r.id === "owner/spec-decision" ? { ...r, state: "resolved" } : r);
  assert.deepEqual(dependencyClearChanges(fixture, after), ["example/team#1"]);
  const next = after.map(r => r.id === "check/ci" ? { ...r, state: "resolved" } : r);
  assert.deepEqual(dependencyClearChanges(after, next), ["example/team#3"]);
  assert.deepEqual(dependencyClearChanges(next, next), []);
});
test("unknown, missing, and cyclic prerequisites never mark jobs clear", () => {
  const rows = dependencyPreview([
    { id:"a", type:"job", state:"open", prerequisites:["b"] },
    { id:"b", type:"job", state:"open", prerequisites:["a"] },
    { id:"c", type:"job", state:"open", prerequisites:["missing"] },
    { id:"d", type:"job", state:"open", prerequisites:["c"] },
    { id:"e", type:"job", state:"open", prerequisites:["unknown"] },
    { id:"unknown", type:"external", state:"unknown", prerequisites:[] },
  ]).rows;
  assert.ok(rows.every(row => row.sequence === null && !row.dependencyClear));
  assert.deepEqual(rows.find(row => row.id==="c").blockedBy,[{id:"missing",type:"unknown",state:"missing"}]);
  assert.throws(() => dependencyPreview([fixture[0],fixture[0]]), /duplicate/);
});
