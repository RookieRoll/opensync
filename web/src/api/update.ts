import { request } from "./client";

export const getUpdateInfo = (signal?: AbortSignal) =>
  request({ url: "/settings/update", method: "get", mask: false, signal });

export const checkUpdate = (signal?: AbortSignal) =>
  request({ url: "/settings/update/check", method: "get", mask: false, timeout: 60000, signal });

export const getReleases = (signal?: AbortSignal) =>
  request({ url: "/settings/update/releases", method: "get", mask: false, timeout: 60000, signal });

export const getOnlineUpdateState = (signal?: AbortSignal) =>
  request({ url: "/settings/update/online", method: "get", mask: false, signal });

export const startOnlineUpdate = (data: Record<string, unknown>) =>
  request({ url: "/settings/update/online", method: "post", mask: false, data, headers: { "X-TaoSync-Update": "1" } });

export const uploadProgram = (file: File) =>
  request({
    url: "/settings/update/upload",
    method: "post",
    mask: false,
    data: file,
    headers: { "X-TaoSync-Update": "1", "Content-Type": "application/octet-stream" },
    timeout: 600000,
    onUploadProgress: undefined,
  } as any);
