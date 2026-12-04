import { expect, test } from "@playwright/test";

import { createWorld, installMocks, trackAssetFailures } from "./mock";

const SHOT_DIR = "test-results/screenshots";

test("login, list, detail and settings render at this viewport", async ({ page }, testInfo) => {
  const world = createWorld();
  const failures: string[] = [];
  await trackAssetFailures(page, failures);
  await installMocks(page, world);
  const project = testInfo.project.name;

  await page.goto("/#/login");
  await expect(page.locator('input[name="username"]')).toBeVisible();
  await page.screenshot({ path: `${SHOT_DIR}/${project}-login.png`, fullPage: true });

  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();
  await page.screenshot({ path: `${SHOT_DIR}/${project}-jobs.png`, fullPage: true });

  await page.goto("/#/home/task/detail?taskId=123");
  await expect(page.getByText("file-1.bin", { exact: true })).toBeVisible();
  await page.screenshot({ path: `${SHOT_DIR}/${project}-task-detail.png`, fullPage: true });

  await page.goto("/#/setting");
  await expect(page.locator("#setting-task-save")).toBeVisible();
  await page.screenshot({ path: `${SHOT_DIR}/${project}-settings.png`, fullPage: true });

  expect(failures).toEqual([]);
});

test("narrow layouts do not scroll the page sideways", async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== "narrow", "narrow-only layout assertion");
  const world = createWorld();
  await installMocks(page, world);

  for (const route of ["/#/login", "/#/setting", "/#/home"]) {
    await page.goto(route);
    await expect(page.locator("#root")).not.toBeEmpty();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    expect(overflow, `${route} overflows horizontally by ${overflow}px`).toBeLessThanOrEqual(1);
  }
});

test("the bottom navigation stays reachable on narrow screens", async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== "narrow", "narrow-only navigation assertion");
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/home");

  const settingsLink = page.getByRole("link", { name: "系统设置" });
  await expect(settingsLink).toBeVisible();
  await settingsLink.click();
  await expect(page).toHaveURL(/\/setting$/);
  await expect(page.locator("#setting-task-save")).toBeVisible();
});
