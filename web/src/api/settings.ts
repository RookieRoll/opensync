import { request } from "./client";

export const getSettings = (signal?: AbortSignal) =>
  request({ url: "/settings", method: "get", mask: false, signal });

export const updateSettings = (settings: Record<string, unknown>) =>
  request({ url: "/settings", method: "put", data: { settings }, mask: false });
