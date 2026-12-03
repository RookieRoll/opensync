import { afterEach, expect, test, vi } from "vitest";
import { setLocale, t } from "../src/i18n";

afterEach(() => vi.unstubAllGlobals());

test("English task statistics show one translated count rather than both plural forms", () => {
  vi.stubGlobal("document", { documentElement: { lang: "" }, title: "" });
  setLocale("en");
  expect(t("taskDetail.processedFiles", { count: 1 })).toBe("Processed 1 file");
  expect(t("taskDetail.filesCount", { count: 2 })).toBe("2 files");
  expect(t("taskDetail.filesCount", { count: 0 })).toBe("0 files");
  expect(t("notify.touserPlaceholder")).toContain("|");
});
