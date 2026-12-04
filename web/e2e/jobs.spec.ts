import { expect, test } from "@playwright/test";

import { createWorld, installMocks, requestsTo } from "./mock";

test("manual execution with an empty server message shows a readable confirmation", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.route("**/svr/job", route => route.request().method() === "PUT"
    ? route.fulfill({ json: { code: 200, msg: "", data: { started: 1 } } })
    : route.fallback());
  await page.goto("/#/home");
  await page.getByRole("button", { name: "执行", exact: true }).first().click();
  await expect(page).toHaveURL(/\/home\/task\?jobId=1/);
  await expect(page.getByRole("status").filter({ hasText: "操作成功" })).toBeVisible();
});

test("the job editor identifies external engines by name", async ({ page }) => {
  await installMocks(page, createWorld());
  await page.goto("/#/home");
  await page.getByRole("button", { name: "新建作业", exact: true }).click();
  await expect(page.locator("#job-engine option")).toHaveText(["请先选择引擎", "opensync", "云端"]);
});

test("the job editor aligns target fields with the source and keeps the add action below them", async ({ page }) => {
  const world = createWorld();
  const longPath = `/backup/${"long-directory/".repeat(20)}`;
  world.jobs[0].dstPath = `/dst/1:${longPath}`;
  await installMocks(page, world);
  await page.route("**/svr/openlist?**", route => {
    const query = new URL(route.request().url()).searchParams;
    return query.has("path") ? route.fulfill({ json: { code: 200, data: [{ path: "extra" }] } }) : route.fallback();
  });
  await page.goto("/#/home");
  await page.getByRole("row", { name: /作业 1\s/ }).getByRole("button", { name: "编辑", exact: true }).click();

  const dialog = page.getByRole("dialog", { name: "编辑作业" });
  const source = dialog.getByRole("textbox", { name: "源目录", exact: true });
  const targets = dialog.getByRole("textbox", { name: "目标目录", exact: true });
  const addDirectory = dialog.getByRole("button", { name: "添加目录", exact: true });
  await expect(targets).toHaveCount(2);
  await expect(targets.last()).toHaveValue(longPath);
  const sourceBox = (await source.boundingBox())!;
  const targetBox = (await targets.last().boundingBox())!;
  const addBox = (await addDirectory.boundingBox())!;
  expect(targetBox.x).toBe(sourceBox.x);
  expect(targetBox.width).toBe(sourceBox.width);
  expect(addBox.y).toBeGreaterThan(targetBox.y + targetBox.height);

  await dialog.getByRole("button", { name: "移除目录 /dst/1", exact: true }).press("Enter");
  await expect(targets).toHaveCount(1);
  await expect(targets.first()).toHaveValue(longPath);
  await expect(dialog.getByRole("button", { name: /^移除目录 / })).toBeFocused();

  await addDirectory.press("Enter");
  const picker = page.getByRole("dialog", { name: "选择目录" });
  await picker.getByRole("button", { name: "extra", exact: true }).click();
  await picker.getByRole("button", { name: "确定", exact: true }).click();
  await expect(targets.last()).toHaveValue("/extra/");
  await expect(addDirectory).toBeFocused();

  await addDirectory.press("Enter");
  await expect(picker).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(addDirectory).toBeFocused();
  await expect(addDirectory).toHaveCSS("outline-offset", "-2px");

  const removeDirectory = dialog.getByRole("button", { name: /^移除目录 / });
  await removeDirectory.last().press("Enter");
  await expect(removeDirectory.first()).toBeFocused();
  await removeDirectory.first().press("Enter");
  await expect(targets).toHaveCount(1);
  await expect(targets.first()).toHaveValue("");
  const selectDirectory = dialog.getByRole("button", { name: "选择目录", exact: true });
  await expect(selectDirectory).toBeFocused();
  await selectDirectory.click();
  await picker.getByRole("button", { name: "extra", exact: true }).click();
  await picker.getByRole("button", { name: "确定", exact: true }).click();
  await expect(targets.first()).toHaveValue("/extra/");
  await expect(addDirectory).toBeFocused();
});

test("related job editor controls outline the whole field while typing", async ({ page }) => {
  await installMocks(page, createWorld());
  await page.goto("/#/home");
  await page.getByRole("button", { name: "新建作业", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "新建作业" });
  await dialog.getByRole("combobox", { name: "调用方式" }).selectOption("0");
  await dialog.getByText("高级设置", { exact: true }).click();

  for (const field of [
    dialog.getByRole("spinbutton", { name: "同步间隔" }),
    dialog.getByRole("spinbutton", { name: "源目录间隔" }),
    dialog.getByRole("spinbutton", { name: "目标目录间隔" }),
    dialog.getByRole("textbox", { name: "排除项规则" }),
  ]) {
    await field.press("Tab");
    await page.keyboard.press("Shift+Tab");
    await expect(field).toBeFocused();
    const group = field.locator("..");
    await expect(group).toHaveCSS("outline-style", "solid");
    await expect(field).toHaveCSS("outline-style", "none");
  }
});

test("aborting shows one nonempty acknowledgement", async ({ page }) => {
  const world = createWorld();
  world.tasks[0].status = 1;
  await installMocks(page, world);
  await page.route("**/svr/job", route => route.request().method() === "PUT"
    ? route.fulfill({ json: { code: 200, msg: "", data: null } })
    : route.fallback());
  await page.goto("/#/home/task?jobId=1");
  await page.getByRole("button", { name: "中止任务", exact: true }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "确定", exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: "中止指令已发送，请等待中止完成" })).toBeVisible();
  await expect(page.locator(".ui-toast")).toHaveCount(1);
});

for (const result of [{ status: 7, label: "人为中止" }, { status: 2, label: "成功" }]) {
  test(`task history automatically updates to ${result.label} after the run ends`, async ({ page }) => {
    const world = createWorld();
    world.tasks = [{ ...world.tasks[0], status: 1 }];
    await installMocks(page, world);
    let finished = false;
    await page.route("**/svr/job?**", route => {
      const query = new URL(route.request().url()).searchParams;
      if (query.has("current") && finished) {
        return route.fulfill({ json: { code: 200, msg: "", data: null } });
      }
      return route.fallback();
    });
    await page.goto("/#/home/task?jobId=1");
    const history = page.locator(".history-panel tbody");
    await expect(history.getByText("同步中", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "中止任务", exact: true })).toBeVisible();
    if (result.status === 7) {
      await page.getByRole("button", { name: "中止任务", exact: true }).click();
      await page.getByRole("alertdialog").getByRole("button", { name: "确定", exact: true }).click();
      await expect(page.getByRole("status").filter({ hasText: "中止指令已发送" })).toBeVisible();
      // The acknowledgement precedes actual completion; keep polling until it ends.
      await expect(history.getByText("同步中", { exact: true })).toBeVisible();
    }
    world.tasks[0].status = result.status;
    finished = true;
    await expect(page.getByRole("button", { name: "中止任务", exact: true })).toHaveCount(0);
    await expect(history.locator(".history-status").filter({ hasText: result.label }).first()).toBeVisible();
    await expect(history.getByText("同步中", { exact: true })).toHaveCount(0);
  });
}

for (const result of [{ status: 7, label: "人为中止" }, { status: 2, label: "成功" }]) {
  test(`fast completion refreshes history to ${result.label} without an active snapshot`, async ({ page }) => {
    const world = createWorld();
    world.tasks = [{ ...world.tasks[0], status: 1 }];
    await installMocks(page, world);
    await page.route("**/svr/job?**", route => {
      const query = new URL(route.request().url()).searchParams;
      if (query.has("current")) {
        return route.fulfill({ json: { code: 200, msg: "", data: null } });
      }
      return route.fallback();
    });
    await page.goto("/#/home/task?jobId=1");
    const history = page.locator(".history-panel tbody");
    await expect(history.getByText("同步中", { exact: true })).toBeVisible();
    world.tasks[0].status = result.status;
    await expect(history.locator(".history-status").filter({ hasText: result.label })).toBeVisible();
    await expect(history.getByText("同步中", { exact: true })).toHaveCount(0);
  });
}

test("history refresh retries after a failed completion request", async ({ page }) => {
  const world = createWorld();
  world.tasks = [{ ...world.tasks[0], status: 0 }];
  await installMocks(page, world);
  let historyReads = 0;
  await page.route("**/svr/job?**", route => {
    const query = new URL(route.request().url()).searchParams;
    if (query.has("current")) {
      return route.fulfill({ json: { code: 200, msg: "", data: null } });
    }
    if (query.has("id") && ++historyReads === 2) {
      return route.fulfill({ status: 500, json: { code: 500, msg: "temporary failure", data: null } });
    }
    return route.fallback();
  });
  await page.goto("/#/home/task?jobId=1");
  const history = page.locator(".history-panel tbody");
  await expect(history.getByText("等待中", { exact: true })).toBeVisible();
  world.tasks[0].status = 2;
  await expect(history.locator(".history-status").filter({ hasText: /^成功$/ })).toBeVisible();
  expect(historyReads).toBeGreaterThanOrEqual(3);
});

test("a single scheduled job can be disabled and enabled without leaving the list", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  const changes: boolean[] = [];
  await page.route("**/svr/job", route => {
    if (route.request().method() !== "PUT") return route.fallback();
    const body = route.request().postDataJSON();
    changes.push(body.pause);
    world.jobs.find(job => job.id === body.id)!.enable = body.pause ? 0 : 1;
    return route.fulfill({ json: { code: 200, msg: "", data: null } });
  });
  await page.goto("/#/home");
  await page.getByRole("button", { name: "展开", exact: true }).first().click();
  const actions = page.locator(".job-expanded-actions").first();
  await actions.getByRole("button", { name: "禁用", exact: true }).click();
  await expect(actions.getByRole("button", { name: "启用", exact: true })).toBeVisible();
  await expect(page.locator("tbody > tr").first().getByText("禁用", { exact: true })).toBeVisible();
  await expect(page).toHaveURL(/\/#\/home$/);
  expect(changes).toEqual([true]);
  await actions.getByRole("button", { name: "启用", exact: true }).click();
  await expect(actions.getByRole("button", { name: "禁用", exact: true })).toBeVisible();
  await expect(page.locator("tbody > tr").first().getByText("启用", { exact: true })).toBeVisible();
  await expect(page).toHaveURL(/\/#\/home$/);
  expect(changes).toEqual([true, false]);
});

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
  await expect(page.getByText("文件统计", { exact: true })).toBeVisible();
  await expect(page.getByText("调度操作", { exact: true })).toBeVisible();
  await expect(page.locator(".job-expanded-meta > .form-box-item")).toHaveCount(8);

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
test("status tabs and job search filter all pages on the server", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/home");
  await page.getByRole("tab", { name: "已启用 17", exact: true }).click();
  await expect(page.locator(".jobs-list-panel .ui-pagination__total")).toContainText("17");
  await page.getByRole("tab", { name: "已禁用 8", exact: true }).click();
  await expect(page.locator(".jobs-list-panel tbody > tr")).toHaveCount(8);
  await page.getByRole("textbox", { name: "搜索作业名称", exact: true }).fill("作业 3");
  await expect(page.locator(".jobs-list-panel tbody > tr")).toHaveCount(1);
  await expect(page.locator(".jobs-list-panel tbody")).toContainText("作业 3");
  await expect(page.getByRole("tab", { name: "全部作业 1", exact: true })).toBeVisible();
  expect(world.requests.some(r => r.query.enable === "0" && r.query.search === "作业 3" && r.query.pageNum === "1")).toBeTruthy();
});
