import { request } from "./client";

export const getSettings = (signal?: AbortSignal) =>
  request({ url: "/settings", method: "get", mask: false, signal });

export const updateSettings = (settings: Record<string, unknown>) =>
  request({ url: "/settings", method: "put", data: { settings }, mask: false });

export type ApiKeyScope = "general" | "execute";

export const getApiKeyStatus = (scope: ApiKeyScope = "general", signal?: AbortSignal) =>
  request({ url: "/settings/api-key", method: "get", params: { scope }, mask: false, signal });

export const changeApiKey = (action: string, scope: ApiKeyScope = "general") =>
  request({ url: "/settings/api-key", method: "put", data: { action, scope }, mask: false });

export const getHttpsStatus = (signal?: AbortSignal) =>
  request({ url: "/settings/https", method: "get", mask: false, signal });

export const applyHttps = (data: { enabled: boolean; certificate?: string; privateKey?: string; port?: number }) =>
  request({ url: "/settings/https", method: "put", data, mask: false });

export const clearHttpsCertificate = () =>
  request({ url: "/settings/https", method: "delete", mask: false });
