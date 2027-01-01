// Report only. Callers must authenticate, revalidate and scope every record
// before passing it here. An absent or stale observation is not resolved.
const order = (a, b) => a === b ? 0 : a < b ? -1 : 1;
const types = new Set(["job", "pull_request", "owner_decision", "check", "external"]);
const states = new Set(["open", "resolved", "unknown"]);
const validID = value => typeof value === "string" && /^[a-zA-Z0-9_./:#-]{1,180}$/.test(value);

export function dependencyPreview(records) {
  if (!Array.isArray(records) || records.length > 250) throw new TypeError("Expected up to 250 dependency records");
  const byId = new Map();
  let edgeCount = 0;
  for (const record of records) {
    const { id, type, state, prerequisites } = record ?? {};
    if (!validID(id) || !types.has(type) || !states.has(state) || byId.has(id) ||
      !Array.isArray(prerequisites) || !prerequisites.every(validID) ||
      (edgeCount += prerequisites.length) > 1000) throw new TypeError("Invalid or duplicate dependency record");
    byId.set(id, { id, type, state, prerequisites: [...new Set(prerequisites)].sort(order) });
  }
  const ids = [...byId.keys()].sort(order);
  const parents = new Map(ids.map(id => [id, byId.get(id).prerequisites.filter(parent => byId.get(parent)?.state !== "resolved")]));
  const children = new Map(ids.map(id => [id, []]));
  for (const id of ids) {
    if (byId.get(id).state === "resolved") continue;
    for (const parent of parents.get(id)) children.get(parent)?.push(id);
  }
  // Work with incomplete evidence is not assigned a sequence. A cycle and its
  // downstream nodes also stay unsequenced, rather than being marked clear.
  const stage = new Map();
  const pending = ids.filter(id => byId.get(id).state === "open");
  for (let frontier = pending.filter(id => parents.get(id).length === 0), number = 1; frontier.length; number++) {
    for (const id of frontier) stage.set(id, number);
    frontier = pending.filter(id => !stage.has(id) && parents.get(id).every(parent => stage.has(parent)));
  }
  const rows = ids.map(id => {
    const { type, state } = byId.get(id);
    const blockedBy = parents.get(id).map(parent => ({
      id: parent, type: byId.get(parent)?.type ?? "unknown", state: byId.get(parent)?.state ?? "missing",
    }));
    const downstream = new Set();
    const stack = [...children.get(id)];
    while (stack.length) {
      const next = stack.pop();
      if (next === id || downstream.has(next)) continue;
      downstream.add(next);
      stack.push(...children.get(next));
    }
    const unblocksNow = state === "open" && stage.has(id)
      ? children.get(id).filter(child => byId.get(child).state === "open" &&
          stage.has(child) && parents.get(child).length === 1)
      : [];
    const helpsUnblock = [...downstream].filter(child => !unblocksNow.includes(child)).sort(order);
    return {
      id, type, state, blockedBy: state === "resolved" ? [] : blockedBy, sequence: stage.get(id) ?? null,
      dependencyClear: state === "open" && stage.get(id) === 1,
      unblocksNow, helpsUnblock, executable: false,
    };
  });
  return {
    rows,
    bySequence: rows.filter(row => row.sequence !== null)
      .sort((a, b) => a.sequence - b.sequence || order(a.id, b.id)).map(row => row.id),
    byImpact: rows.filter(row => row.dependencyClear && row.unblocksNow.length + row.helpsUnblock.length > 0)
      .sort((a, b) => b.unblocksNow.length - a.unblocksNow.length || b.helpsUnblock.length - a.helpsUnblock.length || order(a.id, b.id))
      .map(row => row.id),
  };
}

export function dependencyClearChanges(before, after) {
  const prior = new Map(dependencyPreview(before).rows.map(row => [row.id, row]));
  // Emit only an observed held -> clear transition. A new/unknown/closed row
  // cannot be inferred to have moved, and no transition dispatches work.
  return dependencyPreview(after).rows.filter(row => row.dependencyClear && prior.get(row.id)?.state === "open" &&
    prior.get(row.id)?.dependencyClear === false).map(row => row.id);
}
