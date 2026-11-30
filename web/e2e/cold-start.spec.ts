import { expect, test } from "@playwright/test";

import { createWorld, installMocks, trackAssetFailures } from "./mock";

test("cold start on a task detail deep link renders and survives a reload", async ({ page }) => {
  const world = createWorld();
  const failures: string[] = [];
  await trackAssetFailures(page, failures);
  await installMocks(page, world);

  await page.goto("/#/home/task/detail?taskId=123");
  await expect(page.getByText("file-1.bin")).toBeVisible();
  await expect(page.locator("#root")).not.toBeEmpty();

  await page.reload();
  await expect(page.getByText("file-1.bin")).toBeVisible();
  expect(world.requests.some((entry) => entry.path === "/job" && entry.query.taskId === "123")).toBeTruthy();
  expect(failures).toEqual([]);
});

test("task page works with and without a jobId", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);

  await page.goto("/#/home/task?jobId=5");
  await expect(page.locator('select[aria-label="名称"]')).toHaveValue("5");
  await expect(page.getByText("暂无任务")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "详情", exact: true })).toBeVisible();
  // The polling loop feeds the rolling speed chart.
  await expect(page.locator(".speed-chart svg")).toBeVisible({ timeout: 10_000 });

  await page.goto("/#/home/task");
  await expect(page.getByText("暂无任务")).toBeVisible();
  // The picker lets the user reach the same state without a query parameter.
  await expect(page.locator("select").first()).toBeVisible();
});

test("browser back and forward keep working across the hash routes", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);

  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "详情", exact: true }).first().click();
  await expect(page).toHaveURL(/\/home\/task\?jobId=/);

  await page.getByRole("button", { name: "详情", exact: true }).first().click();
  await expect(page).toHaveURL(/\/home\/task\/detail\?taskId=501/);
  await expect(page.getByText("file-1.bin")).toBeVisible();

  await page.goBack();
  await expect(page).toHaveURL(/\/home\/task\?jobId=/);

  await page.goForward();
  await expect(page).toHaveURL(/\/home\/task\/detail\?taskId=501/);
  await expect(page.getByText("file-1.bin")).toBeVisible();
});
