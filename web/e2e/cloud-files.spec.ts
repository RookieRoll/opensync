import { expect, test } from "@playwright/test";

import { createWorld, installMocks, requestsTo } from "./mock";

async function openCloudFiles(page: import("@playwright/test").Page) {
  await page.goto("/#/engine");
  await expect(page.getByRole("button", { name: "目录管理" }).first()).toBeVisible();
  await page.getByRole("button", { name: "目录管理" }).first().click();
  await expect(page.getByRole("button", { name: "云端文件" }).first()).toBeVisible();
  await page.getByRole("button", { name: "云端文件" }).first().click();
  await expect(page.getByText("report.pdf")).toBeVisible();
}

test("cloud files browse and rename through the frozen endpoints", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await openCloudFiles(page);
  expect(requestsTo(world, "/storage", "POST").some((entry) => entry.body?.action === "fileList")).toBeTruthy();

  await page.getByRole("button", { name: "重命名" }).last().click();
  const nameInput = page.locator("#cloud-rename-input");
  await expect(nameInput).toHaveValue("report.pdf");
  await nameInput.fill("renamed.pdf");
  await page.getByRole("button", { name: "确定" }).click();

  await expect(page.getByText("操作成功")).toBeVisible();
  await expect(page.getByText("renamed.pdf")).toBeVisible();
  const rename = requestsTo(world, "/storage", "POST").find((entry) => entry.body?.action === "fileRename");
  expect(rename?.body.path).toBe("/网盘/report.pdf");
  expect(rename?.body.name).toBe("renamed.pdf");
});

test("cloud files refuse an invalid name without calling the server", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await openCloudFiles(page);

  await page.getByRole("button", { name: "重命名" }).last().click();
  const nameInput = page.locator("#cloud-rename-input");
  await nameInput.fill("bad/name");
  await page.getByRole("button", { name: "确定" }).click();

  await expect(nameInput).toBeFocused();
  await expect(page.locator(".ui-form-error")).toContainText("名称不能为空");
  expect(requestsTo(world, "/storage", "POST").some((entry) => entry.body?.action === "fileRename")).toBeFalsy();
});

test("cloud files move an entry to another directory", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await openCloudFiles(page);

  await page.getByRole("button", { name: "移动" }).last().click();
  const dialog = page.getByRole("dialog").filter({ hasText: "目标目录" });
  await expect(dialog).toBeVisible();
  await dialog.getByRole("button", { name: "选择当前目录" }).click();
  await page.getByRole("button", { name: "确定" }).click();

  await expect(page.getByText("操作成功")).toBeVisible();
  await expect(page.getByText("report.pdf")).toHaveCount(0);
  const move = requestsTo(world, "/storage", "POST").find((entry) => entry.body?.action === "fileMove");
  expect(move?.body.path).toBe("/网盘/report.pdf");
  expect(String(move?.body.destination)).toMatch(/^\/网盘\/report\.pdf$/);
});

test("a running copy task can be cancelled", async ({ page }) => {
  const world = createWorld({ cloudTaskState: 1 });
  await installMocks(page, world);
  await openCloudFiles(page);

  await page.getByRole("button", { name: "移动" }).last().click();
  await page.getByRole("dialog").filter({ hasText: "目标目录" }).getByRole("button", { name: "选择当前目录" }).click();
  await page.getByRole("button", { name: "确定" }).click();

  const cancel = page.getByRole("button", { name: "取消" });
  await expect(cancel).toBeVisible();
  await cancel.click();
  await expect
    .poll(() => requestsTo(world, "/storage", "POST").filter((entry) => entry.body?.action === "fileCancel").length)
    .toBeGreaterThan(0);
});
