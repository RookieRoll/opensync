import { expect, test } from "@playwright/test";

import { createWorld, installMocks } from "./mock";

test("a rejected local root still opens the picker and lets the user choose a safe directory", async ({ page }) => {
  await installMocks(page, createWorld());
  const protectedMessage = "此本地路径受保护，请选择程序目录以外的普通文件或目录";
  await page.route("**/svr/storage?**", route => {
    const query = new URL(route.request().url()).searchParams;
    if (query.get("action") !== "localBrowse") return route.fallback();
    const path = query.get("path");
    if (path === "/srv/app") return route.fulfill({ json: { code: 500, msg: protectedMessage } });
    const canSelect = path === "/srv/sync";
    return route.fulfill({ json: { code: 200, data: {
      path: canSelect ? "/srv/sync" : "/srv",
      parent: canSelect ? "/srv" : "/",
      canSelect,
      roots: [{ name: "/", path: "/" }],
      directories: canSelect ? [] : [{ name: "sync", path: "/srv/sync" }],
    } } });
  });
  await page.goto("/#/engine");
  await page.getByRole("button", { name: "目录管理", exact: true }).click();
  await page.getByRole("button", { name: "添加目录", exact: true }).click();

  const mount = page.getByRole("dialog", { name: "添加目录" });
  const input = mount.getByRole("textbox", { name: "根目录" });
  const browse = mount.getByRole("button", { name: "浏览本地目录" });
  await input.fill("/srv/app");
  await expect(mount.locator(".input-with-action")).toHaveCSS("outline-style", "solid");
  await expect(input).toHaveCSS("outline-style", "none");
  await input.press("Tab");
  await expect(browse).toBeFocused();
  await expect(browse).toHaveCSS("outline-offset", "-3px");
  await browse.press("Enter");

  const picker = page.getByRole("dialog", { name: "选择本地目录" });
  const select = picker.getByRole("button", { name: "选择当前目录" });
  await expect(picker.getByRole("alert")).toHaveText(protectedMessage);
  await expect(page.locator(".ui-toast")).toHaveCount(0);
  await expect(select).toBeDisabled();
  await picker.getByRole("button", { name: "sync", exact: true }).click();
  await expect(select).toBeEnabled();
  await select.click();
  await expect(input).toHaveValue("/srv/sync");

  await mount.getByRole("combobox", { name: "网盘类型" }).selectOption("ftp");
  await mount.getByRole("textbox", { name: "根目录" }).fill("/remote");
  const remoteField = mount.locator(".input-with-action").filter({ has: page.locator("#mount-remote-root") });
  await expect(remoteField).toHaveCSS("outline-style", "solid");
});

test("closing the mount editor cancels its pending directory fallback", async ({ page }) => {
  await installMocks(page, createWorld());
  let releaseFallback!: () => void;
  const heldFallback = new Promise<void>(resolve => { releaseFallback = resolve; });
  const isFallback = (url: string) => {
    const query = new URL(url).searchParams;
    return query.get("action") === "localBrowse" && !query.has("path");
  };
  await page.route("**/svr/storage?**", async route => {
    const query = new URL(route.request().url()).searchParams;
    if (query.get("action") !== "localBrowse") return route.fallback();
    if (query.get("path") === "/srv/app") {
      return route.fulfill({ json: { code: 500, msg: "此本地路径受保护" } });
    }
    if (!query.has("path")) await heldFallback;
    return route.fulfill({ json: { code: 200, data: {
      path: query.get("path") ?? "/srv/stale",
      canSelect: true,
      directories: [],
      roots: [],
      parent: "/srv",
    } } });
  });

  await page.goto("/#/engine");
  await page.getByRole("button", { name: "目录管理", exact: true }).click();
  const addMount = page.getByRole("button", { name: "添加目录", exact: true });
  await addMount.click();
  const mount = page.getByRole("dialog", { name: "添加目录" });
  const root = mount.getByRole("textbox", { name: "根目录" });
  const browse = mount.getByRole("button", { name: "浏览本地目录" });
  const picker = page.getByRole("dialog", { name: "选择本地目录" });

  try {
    await root.fill("/srv/app");
    const fallbackStarted = page.waitForRequest(request => isFallback(request.url()));
    await browse.click();
    await fallbackStarted;
    const fallbackCancelled = page.waitForEvent("requestfailed", request => isFallback(request.url()));
    await mount.getByRole("button", { name: "取消", exact: true }).click();
    await addMount.click();
    await root.fill("/srv/second");
    releaseFallback();
    await fallbackCancelled;
    await expect(picker).toHaveCount(0);
    await expect(root).toHaveValue("/srv/second");

    await browse.click();
    await expect(picker.getByText("/srv/second", { exact: true })).toBeVisible();
  } finally {
    releaseFallback();
  }
});
