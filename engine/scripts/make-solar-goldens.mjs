import * as esbuild from "esbuild";
import { writeFileSync, mkdirSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const cases = [
  { id: "taipei-afternoon", year: 1990, month: 5, day: 9, clockHour: 10, clockMinute: 30, longitude: 121.5654, utcOffsetMinutes: 480, lateZishi: "next-day" },
  { id: "late-zi-next-day", year: 1990, month: 1, day: 1, clockHour: 23, clockMinute: 30, longitude: 121.5654, utcOffsetMinutes: 480, lateZishi: "next-day" },
  { id: "late-zi-keep-day", year: 1990, month: 1, day: 1, clockHour: 23, clockMinute: 30, longitude: 121.5654, utcOffsetMinutes: 480, lateZishi: "current-day" },
  { id: "west-longitude-crosses-branch", year: 2001, month: 6, day: 15, clockHour: 1, clockMinute: 5, longitude: 100.0, utcOffsetMinutes: 480, lateZishi: "next-day" },
  { id: "east-longitude-into-zi", year: 2001, month: 6, day: 15, clockHour: 22, clockMinute: 50, longitude: 139.7, utcOffsetMinutes: 540, lateZishi: "next-day" },
  { id: "no-longitude", year: 1988, month: 4, day: 12, clockHour: 12, clockMinute: 0, utcOffsetMinutes: 480, lateZishi: "next-day" },
  { id: "invalid-date", year: 2023, month: 2, day: 29, clockHour: 12, clockMinute: 0, longitude: 120, utcOffsetMinutes: 480, lateZishi: "next-day" },
];

const source = `
import { calculateTrueSolarTime, resolveZiweiDayOffset, shiftGregorianDate } from "./vendor/ziwei-doushu/true-solar-time.ts";
import { isChinaDST } from "./vendor/ziwei-doushu/dst-cn.ts";
const cases = ${JSON.stringify(cases)};
const out = cases.map((c) => {
  const solar = calculateTrueSolarTime(c);
  const ziweiDayOffset = resolveZiweiDayOffset(solar, c.lateZishi || "next-day");
  const chartDate = ziweiDayOffset !== 0 && solar.dateValid
    ? shiftGregorianDate({ year: c.year, month: c.month, day: c.day }, ziweiDayOffset)
    : { year: c.year, month: c.month, day: c.day };
  return { id: c.id, input: c, solar, ziweiDayOffset, chartDate, chinaDST: isChinaDST(c.year, c.month, c.day) };
});
console.log(JSON.stringify(out));
`;

const built = await esbuild.build({
  stdin: { contents: source, resolveDir: root, sourcefile: "solar-goldens.ts", loader: "ts" },
  bundle: true,
  format: "esm",
  platform: "node",
  write: false,
  target: "es2022",
});
const modURL = "data:text/javascript;base64," + Buffer.from(built.outputFiles[0].text).toString("base64");
const mod = await import(modURL);
void mod;
const { spawnSync } = await import("node:child_process");
const run = spawnSync(process.execPath, ["--input-type=module", "-e", built.outputFiles[0].text], { encoding: "utf8" });
if (run.status !== 0) {
  console.error(run.stderr);
  process.exit(run.status ?? 1);
}
const outDir = resolve(root, "../testdata/goldens");
mkdirSync(outDir, { recursive: true });
writeFileSync(resolve(outDir, "solar.json"), JSON.stringify(JSON.parse(run.stdout), null, 2));
console.log("solar goldens", JSON.parse(run.stdout).length);
