import { test } from "vitest";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

import zhCN from "@/locales/zh-CN.yaml";
import en from "@/locales/en.yaml";

const here = dirname(fileURLToPath(import.meta.url));
const sourceRoot = join(here, "..", "src");

function walk(dir) {
  return readdirSync(dir).flatMap((entry) => {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) return walk(full);
    return /\.(tsx|ts)$/.test(entry) ? [full] : [];
  });
}

const lookup = (dict, key) => key.split(".").reduce((node, part) => (node == null ? undefined : node[part]), dict);

test("every key used by the React sources exists in both locales", () => {
  const used = new Set();
  for (const file of walk(sourceRoot)) {
    const text = readFileSync(file, "utf8");
    for (const match of text.matchAll(/\bt\(\s*"([A-Za-z0-9_.]+)"/g)) used.add(match[1]);
  }
  const missing = [...used].filter(
    (key) => typeof lookup(zhCN, key) !== "string" || typeof lookup(en, key) !== "string"
  );
  assert.deepEqual(missing, [], `missing i18n keys: ${missing.join(", ")}`);
});

test("both locales keep the same top-level sections", () => {
  assert.deepEqual(Object.keys(zhCN).sort(), Object.keys(en).sort());
});
