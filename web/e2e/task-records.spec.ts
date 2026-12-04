import { test, expect } from "@playwright/test";
import { createWorld, installMocks } from "./mock";

test("a deleted task clears its details and stops polling", async ({ page }) => {
    const world = createWorld();
    world.tasks[0].status = 1;
    await page.clock.install();
    await installMocks(page, world);
    let deleted = false;
    let missingReads = 0;
    await page.route("**/svr/job?**", route => {
        if (!deleted || new URL(route.request().url()).searchParams.get("taskId") !== "501") return route.fallback();
        missingReads++;
        return route.fulfill({ json: { code: 404, data: null, msg: "任务不存在或已删除" } });
    });
    await page.goto("/#/home/task/detail?taskId=501");
    const files = page.locator("#task-files");
    await expect(files.getByText("file-1.bin", { exact: true })).toBeVisible();
    deleted = true;
    await page.clock.runFor(1400);
    await expect(files.getByText("任务不存在或已删除", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "中止任务", exact: true })).toHaveCount(0);
    await expect(files.getByText("file-1.bin", { exact: true })).toHaveCount(0);
    await page.clock.runFor(7000);
    expect(missingReads).toBe(1);
});
test("job details show only history when idle and a consistent progress card while running", async ({ page }) => {
    const world = createWorld();
    world.tasks[0].status = 0;
    await installMocks(page, world);
    let running = false;
    let finished = false;
    await page.route("**/svr/job?**", route => {
        const q = new URL(route.request().url()).searchParams;
        if (q.has("current"))
            return route.fulfill({ json: { code: 200, data: finished ? null : { taskId: 501, status: running ? 1 : 0, duration: 12, num: { success: 25, wait: 43 }, size: { success: 0, wait: 0 } } } });
        return route.fallback();
    });
    await page.goto("/#/home/task?jobId=1");
    const overview = page.locator(".active-task-overview");
    await expect(overview).toHaveCount(0);
    const remove = page.locator(".history-panel tbody tr").first().getByRole("button", { name: "删除", exact: true });
    await expect(remove).toBeDisabled();
    await expect(page.getByText("暂不能删除", { exact: true })).toHaveCount(0);
    running = true;
    world.tasks[0].status = 1;
    await expect(overview).toBeVisible();
    await expect(overview.locator(".task-metric strong").first()).toHaveText("37%");
    await expect(overview.getByRole("progressbar")).toHaveAttribute("aria-valuenow", "37");
    await expect(page.locator("#task-files")).toHaveCount(0);
    world.tasks[0].status = 2;
    finished = true;
    await expect(overview).toHaveCount(0);
    await expect(page.locator(".history-panel tbody tr").first()).toContainText("成功");
    await expect(remove).toBeEnabled();
});
test("execution records open a separate task page and return to the owning job", async ({ page }) => {
    const world = createWorld();
    world.tasks[0].jobId = 1;
    await installMocks(page, world);
    await page.goto("/#/home/task?jobId=1");
    await expect(page.locator("#task-files")).toHaveCount(0);
    await page.locator(".history-panel").getByRole("button", { name: "详情", exact: true }).click();
    await expect(page).toHaveURL(/task\/detail\?taskId=501/);
    await expect(page.locator("#task-files").getByText("file-1.bin", { exact: true })).toBeVisible();
    await expect(page.locator(".history-panel")).toHaveCount(0);
    await page.getByRole("button", { name: "返回作业详情", exact: true }).click();
    await expect(page).toHaveURL(/task\?jobId=1/);
    await expect(page.locator(".history-panel")).toBeVisible();
});
test("history pagination does not lose the active run and completion hides its card", async ({ page }) => {
    const world = createWorld();
    world.tasks = Array.from({ length: 11 }, (_, i) => ({ ...world.tasks[0], id: 501 + i, status: i ? 2 : 1 }));
    await installMocks(page, world);
    await page.route("**/svr/job?**", route => {
        const q = new URL(route.request().url()).searchParams;
        if (q.has("id") && !q.has("current")) {
            const start = (Number(q.get("pageNum") || 1) - 1) * 10;
            return route.fulfill({ json: { code: 200, data: { dataList: world.tasks.slice(start, start + 10), count: 11 } } });
        }
        return route.fallback();
    });
    await page.goto("/#/home/task?jobId=1");
    await page.locator(".history-panel").getByRole("button", { name: "下一页", exact: true }).click();
    await expect(page.locator(".history-panel tbody tr")).toHaveCount(1);
    await expect(page.locator(".active-task-overview")).toBeVisible();
    world.tasks[0].status = 2;
    await expect(page.locator(".active-task-overview")).toHaveCount(0);
    await expect(page.locator(".history-panel button[aria-current=page]")).toHaveText("2");
});

test("a delayed live refresh uses the current history page", async ({ page }) => {
    const world = createWorld();
    world.tasks = Array.from({ length: 11 }, (_, i) => ({
        ...world.tasks[0], id: 501 + i, status: i === 0 ? 1 : i === 10 ? 7 : 2,
    }));
    await installMocks(page, world);
    let releaseCurrent!: () => void;
    const delayedCurrent = new Promise<void>(resolve => { releaseCurrent = resolve; });
    let currentRequested = false;
    const historyPages: number[] = [];
    await page.route("**/svr/job?**", async route => {
        const q = new URL(route.request().url()).searchParams;
        if (q.has("current")) {
            currentRequested = true;
            await delayedCurrent;
            return route.fallback();
        }
        if (q.has("id")) {
            const historyPage = Number(q.get("pageNum"));
            historyPages.push(historyPage);
            const start = (historyPage - 1) * 10;
            return route.fulfill({ json: { code: 200, data: { dataList: world.tasks.slice(start, start + 10), count: 11 } } });
        }
        return route.fallback();
    });
    await page.goto("/#/home/task?jobId=1");
    try {
        await expect.poll(() => currentRequested).toBe(true);
        const history = page.locator(".history-panel");
        await history.getByRole("button", { name: "下一页", exact: true }).click();
        await expect(history.locator(".history-status")).toHaveText("人为中止");
        const requestsBeforeResume = historyPages.length;
        releaseCurrent();
        await expect.poll(() => historyPages.length).toBeGreaterThan(requestsBeforeResume);
        expect(historyPages.slice(requestsBeforeResume)).toEqual([2]);
        await expect(history.locator(".history-status")).toHaveText("人为中止");
    } finally {
        releaseCurrent();
    }
});

test("a finished source record stays undeletable until its retry ends", async ({ page }) => {
    const world = createWorld();
    world.tasks[0].canDelete = false;
    world.tasks.push({ ...world.tasks[0], id: 502, status: 1, fileRetry: true });
    await installMocks(page, world);
    await page.goto("/#/home/task?jobId=1");
    const remove = page.locator(".history-panel tbody tr").first().getByRole("button", { name: "删除", exact: true });
    await expect(remove).toBeDisabled();
    world.tasks[0].canDelete = true;
    world.tasks[1].canDelete = true;
    world.tasks[1].status = 2;
    await expect(remove).toBeEnabled();
});

test("expanded file details show the original and retry failures separately", async ({ page }) => {
    const world = createWorld();
    world.taskItems[1].errMsg = "original failure detail";
    world.taskItems[1].retry = { id: 600, status: 6, errMsg: "retry failure detail" };
    await installMocks(page, world);
    await page.goto("/#/home/task/detail?taskId=501");
    const files = page.locator("#task-files");
    await files.getByRole("tab", { name: "失败 1", exact: true }).click();
    await files.getByRole("button", { name: "展开", exact: true }).click();
    const details = files.locator(".task-file-expanded");
    await expect(details.locator("dt")).toContainText(["原始失败原因", "重试失败原因"]);
    await expect(details.locator("dd.file-error")).toHaveText(["original failure detail", "retry failure detail"]);
});

test("a fixed task link keeps its own status when another task runs", async ({ page }) => {
    const world = createWorld();
    world.tasks = [{ ...world.tasks[0], id: 501, status: 1 }, { ...world.tasks[0], id: 502, status: 1 }];
    await installMocks(page, world);
    await page.goto("/#/home/task/detail?taskId=501");
    await expect(page.locator(".task-status-panel .ui-tag")).toHaveText("同步中");
    world.tasks[0].status = 2;
    await expect(page.locator(".task-status-panel .ui-tag")).toHaveText("成功");
    await expect(page.locator(".task-status-panel h1")).toHaveText("任务详情 #501");
    await expect(page.locator(".history-panel")).toHaveCount(0);
});
test("failed task navigation clears old files and supports retrying the load", async ({ page }) => {
    const world = createWorld();
    world.tasks = [{ ...world.tasks[0], id: 501 }, { ...world.tasks[0], id: 502 }];
    let failed = true;
    await installMocks(page, world);
    await page.route("**/svr/job?**", route => {
        const q = new URL(route.request().url()).searchParams;
        if (q.get("taskId") === "502")
            return route.fulfill({ json: failed ? { code: 500, msg: "record read failed", data: null } : { code: 200, data: { dataList: [{ ...world.taskItems[0], fileName: "recovered-file.bin" }], count: 1, summary: { num: { success: 1 } }, status: 2, active: false } } });
        return route.fallback();
    });
    await page.goto("/#/home/task/detail?taskId=501");
    await expect(page.getByText("file-1.bin", { exact: true })).toBeVisible();
    await page.goto("/#/home/task/detail?taskId=502");
    await expect(page.getByText("record read failed", { exact: true })).toBeVisible();
    await expect(page.getByText("file-1.bin", { exact: true })).toHaveCount(0);
    await expect(page.getByText("文件列表加载失败，请点击刷新重试", { exact: true })).toBeVisible();
    failed = false;
    await page.getByRole("button", { name: "刷新文件列表", exact: true }).click();
    await expect(page.getByText("recovered-file.bin", { exact: true })).toBeVisible();
});
test("task file filters and individual retry remain available in the new page", async ({ page }) => {
    const world = createWorld();
    const failed = world.taskItems[1];
    failed.type = 0;
    failed.isPath = 0;
    world.taskItems[0].rapidUpload = 1;
    await installMocks(page, world);
    let retried = false;
    await page.route("**/svr/job", route => {
        if (route.request().method() !== "PUT")
            return route.fallback();
        const body = route.request().postDataJSON();
        if (body.action !== "retryFile")
            return route.fallback();
        retried = body.taskId === 501 && body.itemId === failed.id;
        failed.retry = { id: 600, status: 0, queued: true };
        return route.fulfill({ json: { code: 200, data: { id: 600 } } });
    });
    await page.goto("/#/home/task/detail?taskId=501");
    const panel = page.locator("#task-files");
    await panel.getByRole("combobox", { name: "传输方式", exact: true }).selectOption("1");
    await expect(panel.locator("tbody tr")).toHaveCount(1);
    await panel.getByRole("combobox", { name: "传输方式", exact: true }).selectOption("all");
    await panel.getByRole("tab", { name: "失败 1", exact: true }).click();
    await panel.getByRole("button", { name: "重试", exact: true }).click();
    await expect.poll(() => retried).toBeTruthy();
    await expect(panel.getByRole("status")).toContainText("等待重试");
    failed.retry = { id: 600, status: 2 };
    await expect(panel.getByRole("status")).toContainText("重试成功");
});

test("deleting an execution removes its row and survives a refresh", async ({page}) => {
    const world=createWorld();
    world.tasks=[{...world.tasks[0],id:501,status:2},{...world.tasks[0],id:502,status:7}];
    await installMocks(page,world);
    await page.goto("/#/home/task?jobId=1");
    const history=page.locator(".history-panel");
    await expect(history.locator("tbody tr")).toHaveCount(2);
    await expect(history.locator("th").nth(2)).toHaveText("任务进度");
    await expect(history.locator(".history-legend")).toHaveCount(0);
    await history.locator("tbody tr").first().getByRole("button",{name:"删除",exact:true}).click();
    await page.getByRole("alertdialog").getByRole("button",{name:"删除",exact:true}).click();
    await expect(history.locator("tbody tr")).toHaveCount(1);
    await expect(history.locator(".history-status")).toHaveText("人为中止");
    await page.reload();
    await expect(history.locator("tbody tr")).toHaveCount(1);
});
