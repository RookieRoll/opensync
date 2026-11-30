import { request } from "./client";

export const login = (data: { userName: string; passwd: string }, signal?: AbortSignal) =>
  request({ url: "/noAuth/login", method: "post", data, mask: false, signal });

export const logout = (signal?: AbortSignal) =>
  request({ url: "/noAuth/login", method: "delete", signal });

export const resetPwd = (data: { userName: string; key: string; passwd?: string }) =>
  request({ url: "/noAuth/login", method: "put", data, mask: false });

export const getUser = (signal?: AbortSignal) => request({ url: "/user", method: "get", signal });

export const putUser = (data: Record<string, unknown>, signal?: AbortSignal) =>
  request({ url: "/user", method: "put", data, mask: false, signal });
