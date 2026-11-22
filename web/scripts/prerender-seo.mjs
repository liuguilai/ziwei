import { cpSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const src = resolve(here, "../../internal/httpx/seo");
const dest = resolve(here, "../dist/guides");
mkdirSync(dest, { recursive: true });
for (const name of readdirSync(src)) {
  if (!name.endsWith(".html")) continue;
  const html = readFileSync(resolve(src, name), "utf8");
  writeFileSync(resolve(dest, name), html);
}
cpSync(src, dest, { recursive: true });
console.log("prerendered", readdirSync(dest).length, "guides");
