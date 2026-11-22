import { createRequire } from "node:module";
import { writeFileSync, mkdirSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const engineURL = pathToFileURL(resolve(root, "dist/chart-engine.js")).href;
// IIFE bundle attaches to globalThis when evaluated.
const src = await import("node:fs").then((fs) => fs.readFileSync(resolve(root, "dist/chart-engine.js"), "utf8"));
const fn = new Function(`${src}; return globalThis.XingxuEngine;`);
const engine = fn();

const cases = [
  { id: "standard-taipei-male", year: 1990, month: 5, day: 9, hour: 3, gender: "male", leapMonth: "split" },
  { id: "female-lunar-boundary", year: 1999, month: 2, day: 11, hour: 0, gender: "female", leapMonth: "split" },
  { id: "lichun-morning", year: 2004, month: 2, day: 4, hour: 1, gender: "male", leapMonth: "split" },
  { id: "late-zi-next-chart-day", year: 1986, month: 5, day: 5, hour: 0, gender: "female", leapMonth: "split" },
  { id: "leap-policy-next", year: 2020, month: 5, day: 23, hour: 6, gender: "male", leapMonth: "next-month" },
  { id: "xin-year-kuiyue", year: 2021, month: 8, day: 15, hour: 7, gender: "female", leapMonth: "split" },
];

const outDir = resolve(root, "../testdata/goldens");
mkdirSync(outDir, { recursive: true });
const results = [];
for (const c of cases) {
  const chartJSON = engine.computeChartJSON(c);
  JSON.parse(chartJSON);
  results.push({ id: c.id, input: c, chartJSON });
}
writeFileSync(resolve(outDir, "charts.json"), JSON.stringify(results, null, 2));
console.log("wrote", results.length, "goldens");
