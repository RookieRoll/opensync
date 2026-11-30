import { expect, test } from "@playwright/test";

import { createWorld, installMocks, requestsTo } from "./mock";

test("changing the group filter resets the page to the first one", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.locator(".ui-pagination__pages")).toHaveText("2 / 3");

  await page.locator('select[aria-label="所属分组"]').selectOption("1");
  await expect(page.locator(".ui-pagination__pages")).toHaveText("1 / 2");

  const lastPageRequest = requestsTo(world, "/job").at(-1);
  expect(lastPageRequest?.query.pageNum).toBe("1");
  expect(lastPageRequest?.query.groupId).toBe("1");
});

test("a slow page response cannot overwrite the page the user moved on to", async ({ page }) => {
  const world = createWorld({ pageDelay: { 2: 1500 } });
  await installMocks(page, world);
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.locator(".ui-pagination__pages")).toHaveText("2 / 3");
  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.locator(".ui-pagination__pages")).toHaveText("3 / 3");

  await expect(page.getByText("作业 21", { exact: true })).toBeVisible();
  // The superseded page-2 response must not paint rows for a page the user left.
  await page.waitForTimeout(1800);
  await expect(page.getByText("作业 11", { exact: true })).toHaveCount(0);
  await expect(page.getByText("作业 21", { exact: true })).toBeVisible();

  const pageNumbers = requestsTo(world, "/job").map((entry) => entry.query.pageNum);
  expect(pageNumbers).toContain("2");
  expect(pageNumbers).toContain("3");
});

test("refreshing keeps the expanded row and the current page", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "展开" }).first().click();
  await expect(page.getByRole("button", { name: "收起" }).first()).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByText("同步方法", { exact: false }).first()).toBeVisible();
  // Last-run summary is part of the expanded job details.
  await expect(page.getByText("上一次执行").first()).toBeVisible();
  await expect(page.getByText("成功率").first()).toBeVisible();

  await page.getByRole("button", { name: "刷新" }).click();
  await expect(page.getByRole("button", { name: "收起" }).first()).toHaveAttribute("aria-expanded", "true");
  await expect(page.locator(".ui-pagination__pages")).toHaveText("1 / 3");

  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.locator(".ui-pagination__pages")).toHaveText("2 / 3");
  await page.getByRole("button", { name: "刷新" }).click();
  await expect(page.locator(".ui-pagination__pages")).toHaveText("2 / 3");
});
