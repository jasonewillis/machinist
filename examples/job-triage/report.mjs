import { readFileSync } from "node:fs";
import { triageJobs } from "../../internal/controlplane/web/src/job-triage.js";

console.log(JSON.stringify(triageJobs(JSON.parse(readFileSync(0, "utf8"))), null, 2));
