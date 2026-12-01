import { expect, test } from "@playwright/test";

import { createWorld, installMocks } from "./mock";

test("release selection offers only mirrors published for the chosen channel", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/setting");
  const version = page.locator("#update-version");
  const source = page.locator("#update-source");
  await expect(version).toHaveValue("latest");
  await expect(version.locator('option[value="1.3.0-dev-build1"]')).toHaveCount(0);
  await source.selectOption("esa");
  await page.locator("#update-preview").click();
  await version.selectOption("1.3.0-dev-build1");
  await expect(source).toHaveValue("auto");
  await expect(source.locator('option[value="esa"]')).toHaveCount(0);
  await source.selectOption("cnb");
  expect(world.requests.filter(entry => entry.path === "/settings/update/check")).toHaveLength(0);
});

test("an invalid field is reported, linked and focused on save", async ({ page }) => {
  const world = createWorld();
  await installMocks(page, world);
  await page.goto("/#/setting");

  const taskSave = page.locator("#setting-task-save");
  await expect(taskSave).toBeVisible();
  await taskSave.fill("-1");
  await page.getByRole("button", { name: "保存并生效" }).click();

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
  await page.getByRole("button", { name: "保存并生效" }).click();

  await expect(page.locator(".ui-toast").filter({ hasText: "配置已保存并生效" })).toBeVisible();
  await expect(taskSave).toHaveValue("45");
});

test("a failed save keeps the draft and reports the server error", async ({ page }) => {
  const world = createWorld({ settingsSave: "error" });
  await installMocks(page, world);
  await page.goto("/#/setting");

  const taskSave = page.locator("#setting-task-save");
  await taskSave.fill("77");
  await page.getByRole("button", { name: "保存并生效" }).click();

  await expect(page.getByRole("alert")).toContainText("配置保存失败");
  await expect(taskSave).toHaveValue("77");
});
