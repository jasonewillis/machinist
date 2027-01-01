import { readFileSync } from "node:fs";
import { dependencyPreview } from "./plan.mjs";

console.log(JSON.stringify(dependencyPreview(JSON.parse(readFileSync(0, "utf8"))), null, 2));
