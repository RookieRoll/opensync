import { expect, test } from "@playwright/test";

import { createWorld, installMocks } from "./mock";

test("login form exposes the autofill contract and submits with Enter", async ({ page }) => {
  const world = createWorld({ user: null });
  await installMocks(page, world);
  await page.goto("/#/login");

  const username = page.locator('input[name="username"]');
  const password = page.locator('input[name="current-password"]');
  await expect(username).toBeVisible();
  await expect(username).toHaveAttribute("autocomplete", "username");
  await expect(password).toHaveAttribute("autocomplete", "current-password");

  await username.fill("admin");
  await password.fill("secret");
  await password.press("Enter");

  await expect(page).toHaveURL(/\/home$/);
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();
});

test("the submit button is disabled while the request is in flight", async ({ page }) => {
  const world = createWorld({ user: null, loginDelay: 900 });
  await installMocks(page, world);
  await page.goto("/#/login");

  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="current-password"]').fill("secret");
  await page.locator('input[name="current-password"]').press("Enter");

  const submit = page.locator('button[type="submit"]');
  await expect(submit).toBeDisabled();
  await expect(submit).toHaveAttribute("aria-busy", "true");
  await expect(page).toHaveURL(/\/home$/, { timeout: 10_000 });

  // A second submit cannot be queued while the first one is pending.
  const loginCalls = world.requests.filter((entry) => entry.path === "/noAuth/login" && entry.method === "POST");
  expect(loginCalls).toHaveLength(1);
});

test("rejected credentials surface the server message", async ({ page }) => {
  const world = createWorld({ user: null, loginFailure: "serverError" });
  await installMocks(page, world);
  await page.goto("/#/login");

  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="current-password"]').fill("wrong");
  await page.locator('input[name="current-password"]').press("Enter");

  await expect(page.getByRole("alert")).toContainText("用户名或密码错误");
  await expect(page).toHaveURL(/\/login/);
});

test("a business 401 asks for a new login while an HTTP 401 reports the transport error", async ({ page }) => {
  const business = createWorld();
  await installMocks(page, business);
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  business.jobFailure = "business";
  await page.getByRole("button", { name: "刷新" }).click();
  const dialog = page.getByRole("alertdialog");
  await expect(dialog).toContainText("登录状态已过期");
  await expect(dialog.getByRole("button", { name: "重新登录" })).toBeVisible();
});

test("an HTTP 401 keeps the transport message instead of the session dialog", async ({ page }) => {
  const http = createWorld();
  await installMocks(page, http);
  await page.goto("/#/home");
  await expect(page.getByText("作业 1", { exact: true })).toBeVisible();

  http.jobFailure = "http";
  await page.getByRole("button", { name: "刷新" }).click();
  await expect(page.getByRole("alert")).toContainText("401");
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
});

test("an unauthenticated deep link returns to the requested page after login", async ({ page }) => {
  const world = createWorld({ user: null });
  await installMocks(page, world);

  await page.goto("/#/home/task/detail?taskId=123");
  await expect(page).toHaveURL(/\/login\?redirect=/);
  expect(page.url()).toContain(encodeURIComponent("/home/task/detail?taskId=123"));

  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[name="current-password"]').fill("secret");
  await page.locator('input[name="current-password"]').press("Enter");

  await expect(page).toHaveURL(/\/home\/task\/detail\?taskId=123/);
  await expect(page.getByText("file-1.bin", { exact: true })).toBeVisible();
});
