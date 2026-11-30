import { expect, test } from "@playwright/test";

import { createWorld, installMocks, trackAssetFailures } from "./mock";

const COMBOS = [
  { locale: "zh-CN", scheme: "light" },
  { locale: "zh-CN", scheme: "dark" },
  { locale: "en", scheme: "light" },
  { locale: "en", scheme: "dark" },
] as const;

for (const { locale, scheme } of COMBOS) {
  test(`key pages render in ${locale} with the ${scheme} theme`, async ({ page }) => {
    const world = createWorld();
    const failures: string[] = [];
    await trackAssetFailures(page, failures);
    await installMocks(page, world);
    await page.addInitScript(
      ([nextLocale, nextScheme]) => {
        window.localStorage.setItem("lang", nextLocale);
        window.localStorage.setItem("vueuse-color-scheme", nextScheme);
      },
      [locale, scheme] as [string, string]
    );

    for (const route of ["/#/home", "/#/setting", "/#/login"]) {
      await page.goto(route);
      await expect(page.locator("#root")).not.toBeEmpty();
      const text = (await page.locator("body").innerText()).trim();
      expect(text.length).toBeGreaterThan(20);
    }

    await expect(page.locator("html")).toHaveAttribute("lang", locale);
    const hasDarkClass = await page.locator("html").evaluate((element) => element.classList.contains("dark"));
    expect(hasDarkClass).toBe(scheme === "dark");
    expect(failures).toEqual([]);
  });
}

test("switching the language re-renders the pages", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  await page.locator('select[aria-label="语言"]').selectOption("en");
  await expect(page.locator("html")).toHaveAttribute("lang", "en");
  await expect(page.getByRole("link", { name: /Job|Jobs|home/i }).first()).toBeVisible();
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();
});

test("the theme toggle persists the vueuse key", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/home");

  await page.getByRole("button", { name: "切换深浅主题" }).click();
  const stored = await page.evaluate(() => window.localStorage.getItem("vueuse-color-scheme"));
  expect(stored === "light" || stored === "dark").toBeTruthy();
  const hasDark = await page.locator("html").evaluate((element) => element.classList.contains("dark"));
  expect(hasDark).toBe(stored === "dark");
});
