import { request } from "./client";

export const getNotifyList = (signal?: AbortSignal) =>
  request({ url: "/notify", method: "get", mask: false, signal });

export const postAddNotify = (notify: Record<string, unknown>) =>
  request({ url: "/notify", method: "post", data: { notify }, mask: false });

export const postTestNotify = (notify: Record<string, unknown>) => {
  const { enable, ...testNotify } = notify;
  return postAddNotify(testNotify);
};

export const putEditNotify = (notify: Record<string, unknown>) =>
  request({ url: "/notify", method: "put", data: { notify }, mask: false });

export const putEnableNotify = (notifyId: number, enable: boolean) =>
  request({ url: "/notify", method: "put", data: { notifyId, enable }, mask: false });

export const delNotify = (notifyId: number) =>
  request({ url: "/notify", method: "delete", data: { notifyId }, mask: false });
