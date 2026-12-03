import { expect, test } from "@playwright/test";

import { createWorld, installMocks } from "./mock";

test("settings requests both API key scopes and offers manual upload only", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  const executeStatus = page.waitForRequest(request =>
    request.url().includes("/settings/api-key?scope=execute") && request.method() === "GET"
  );
  await page.goto("/#/setting");
  await executeStatus;
  await page.getByRole("switch", { name: "启用 HTTPS" }).click();
  await expect(page.getByText(".cer, .crt, .pem · 最大 256 KiB", { exact: true })).toBeVisible();
  await expect(page.locator('input[type="file"]').last()).toBeAttached();
  expect(world.requests.filter(entry => /\/settings\/update\/(check|online|releases)$/.test(entry.path))).toHaveLength(0);
});

test("an invalid field is reported, linked and focused on save", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/setting");

  const taskSave = page.locator("#setting-task-save");
  await expect(taskSave).toBeVisible();
  await taskSave.fill("-1");
  await page.locator(".settings-sync-card").getByRole("button", { name: "保存并生效" }).click();

  await expect(taskSave).toBeFocused();
  await expect(taskSave).toHaveAttribute("aria-invalid", "true");
  await expect(page.locator(".ui-form-error").first()).toBeVisible();
  expect(world.requests.filter((entry) => entry.path === "/settings" && entry.method === "PUT")).toHaveLength(0);
});

test("saving re-reads the server values instead of the draft", async ({ page }) => {
  const world = createWorld({ settingsAfterSave: { task_save: 45 } });
  await installMocks(page, world);
  await page.goto("/#/setting");

  const taskSave = page.locator("#setting-task-save");
  await expect(taskSave).toBeVisible();
  await taskSave.fill("99");
  await page.locator(".settings-sync-card").getByRole("button", { name: "保存并生效" }).click();

  await expect(page.locator(".ui-toast").filter({ hasText: "配置已保存并生效" })).toBeVisible();
  await expect(taskSave).toHaveValue("45");
});

test("a failed save keeps the draft and reports the server error", async ({ page }) => {
  const world = createWorld({ settingsSave: "error" });
  await installMocks(page, world);
  await page.goto("/#/setting");

  const taskSave = page.locator("#setting-task-save");
  await taskSave.fill("77");
  await page.locator(".settings-sync-card").getByRole("button", { name: "保存并生效" }).click();

  await expect(page.getByRole("alert")).toContainText("配置保存失败");
  await expect(taskSave).toHaveValue("77");
});
