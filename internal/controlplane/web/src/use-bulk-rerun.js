import { useRef, useState } from "react";
import { bulkRerun, nextSelection } from "./bulk-rerun.js";
import { SignedOutError } from "./api.js";

// useBulkRerun holds which jobs are ticked and runs the batch. It lives on the
// Jobs page, so the same selection works in the Board and the List.
export function useBulkRerun({ api, onChanged, onSignedOut }) {
  const [selected, setSelected] = useState(() => new Set());
  const [pending, setPending] = useState("");
  const [busy, setBusy] = useState(false);
  const [progress, setProgress] = useState({ done: 0, total: 0 });
  const [results, setResults] = useState([]);

  const anchor = useRef(null);
  // toggle flips one job. With shift held it flips the whole run of jobs from
  // the last one clicked to this one, in the order they are shown.
  const toggle = (id, { shift = false, order = [] } = {}) => {
    const from = anchor.current;
    anchor.current = id;
    setSelected(current => nextSelection(current, id, { anchor: from, shift, order }));
  };
  const setAll = ids => setSelected(new Set(ids));
  const clear = () => { setSelected(new Set()); setResults([]); setPending(""); };

  async function run(ids) {
    const mode = pending;
    setPending("");
    setBusy(true);
    setResults([]);
    setProgress({ done: 0, total: ids.length });
    try {
      const outcome = await bulkRerun(ids, mode, { api, onProgress: (done, total) => setProgress({ done, total }) });
      setResults(outcome);
      setSelected(new Set(outcome.filter(result => result.status !== "started").map(result => result.id)));
      await onChanged?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setResults([{ id: "batch", status: "error", message: failure.message }]);
    } finally {
      setBusy(false);
    }
  }

  return { selected, pending, busy, progress, results, toggle, setAll, clear, ask: setPending, cancelAsk: () => setPending(""), run };
}
