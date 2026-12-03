import { expect, test } from "@playwright/test";

import { createWorld, installMocks, requestsTo } from "./mock";

test("changing the group filter resets the page to the first one", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  await expect(page.locator(".ui-pagination__number")).toHaveCount(3);

  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.locator('button[aria-current="page"]')).toHaveText("2");

  await page.getByRole("tab", { name: "照片 13" }).click();
  await expect(page.locator(".ui-pagination__number")).toHaveCount(2);
  await expect(page.locator('button[aria-current="page"]')).toHaveText("1");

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
  await expect(page.locator('button[aria-current="page"]')).toHaveText("2");
  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.locator('button[aria-current="page"]')).toHaveText("3");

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

  await page.getByRole("button", { name: "展开", exact: true }).first().click();
  await expect(page.getByRole("button", { name: "收起", exact: true }).first()).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByText("同步方式", { exact: true }).first()).toBeVisible();
  // Last-run summary is part of the expanded job details.
  await expect(page.getByText("上一次执行").first()).toBeVisible();
  await expect(page.getByText("成功率").first()).toBeVisible();

  await page.getByRole("button", { name: "刷新" }).click();
  await expect(page.getByRole("button", { name: "收起", exact: true }).first()).toHaveAttribute("aria-expanded", "true");
  await expect(page.locator('button[aria-current="page"]')).toHaveText("1");

  await page.getByRole("button", { name: "下一页" }).click();
  await expect(page.locator('button[aria-current="page"]')).toHaveText("2");
  await page.getByRole("button", { name: "刷新" }).click();
  await expect(page.locator('button[aria-current="page"]')).toHaveText("2");
});

test("bulk expansion and automatic refresh retain the legacy controls", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  const collapsedRows = page.getByRole("button", { name: "展开", exact: true });
  const rowCount = await collapsedRows.count();
  expect(rowCount).toBeGreaterThan(0);
  await page.getByRole("button", { name: "全部展开", exact: true }).click();
  await expect(page.getByRole("button", { name: "收起", exact: true })).toHaveCount(rowCount);
  await page.getByRole("button", { name: "全部折叠", exact: true }).click();
  await expect(collapsedRows).toHaveCount(rowCount);

  const autoRefresh = page.getByRole("switch", { name: "自动刷新" });
  await expect(autoRefresh).toHaveAttribute("aria-checked", "false");
  const refreshRequest = page.waitForRequest(request =>
    request.method() === "GET" && new URL(request.url()).pathname === "/svr/job"
  );
  await autoRefresh.click();
  await refreshRequest;
  await expect(page.locator('button[aria-current="page"]')).toHaveText("1");
  await autoRefresh.click();
  await expect(autoRefresh).toHaveAttribute("aria-checked", "false");
});

test("an older automatic refresh cannot overwrite a newer manual refresh", async ({ page }) => {
  await installMocks(page, createWorld());
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  let releaseOld!: () => void;
  const oldResponse = new Promise<void>(resolve => { releaseOld = resolve; });
  let markStarted!: () => void;
  const oldStarted = new Promise<void>(resolve => { markStarted = resolve; });
  let requests = 0;
  await page.route("**/svr/job?*", async route => {
    const first = ++requests === 1;
    if (first) {
      markStarted();
      await oldResponse;
    }
    await route.fulfill({ json: { code: 200, data: {
      dataList: [{ id: 1, remark: first ? "旧的作业状态" : "新的作业状态", enable: 1, srcPath: "/src/", dstPath: "/dst/" }],
      count: 1,
    } } });
  });
  await page.getByRole("switch", { name: "自动刷新" }).click();
  await oldStarted;
  await page.getByRole("button", { name: "刷新", exact: true }).click();
  await expect(page.getByText("新的作业状态", { exact: true })).toBeVisible();
  const oldFinished = page.waitForResponse(response => response.url().includes("/svr/job?") && response.request().method() === "GET");
  releaseOld();
  await oldFinished;
  await page.waitForTimeout(200);
  await expect(page.getByText("新的作业状态", { exact: true })).toBeVisible();
  await expect(page.getByText("旧的作业状态", { exact: true })).toHaveCount(0);
});
