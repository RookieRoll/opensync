import { request } from "./client";

export const getUpdateInfo = (signal?: AbortSignal) =>
  request({ url: "/settings/update", method: "get", mask: false, signal });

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
