import axios, { type AxiosRequestConfig } from "axios";

import { getLocale, t } from "@/i18n";
import errorCode from "@/utils/errorCode";

export interface Envelope<T = any> {
  code: number;
  data: T;
  msg: string;
}

export interface RequestOptions extends AxiosRequestConfig {
  /** Skip the delayed global loading mask (the frozen app's "isMask: false"). */
  mask?: boolean;
  /** Let a caller display business errors next to its controls. */
  reportBusinessError?: boolean;
}

type Listener = (message: string) => void;

const sessionExpiredListeners = new Set<Listener>();
const requestErrorListeners = new Set<Listener>();

/** Notified when the server rejects an otherwise authenticated session. */
export function onSessionExpired(listener: Listener) {
  sessionExpiredListeners.add(listener);
  return () => { sessionExpiredListeners.delete(listener); };
}

export function onRequestError(listener: Listener) {
  requestErrorListeners.add(listener);
  return () => { requestErrorListeners.delete(listener); };
}

const pendingListeners = new Set<(pending: boolean) => void>();
let pendingCount = 0;

export function onPendingChange(listener: (pending: boolean) => void) {
  pendingListeners.add(listener);
  return () => { pendingListeners.delete(listener); };
}

function setPending(delta: number) {
  pendingCount = Math.max(0, pendingCount + delta);
  pendingListeners.forEach((listener) => listener(pendingCount > 0));
}

export const service = axios.create({
  baseURL: "/svr",
  timeout: 90000,
  // Session cookies are HttpOnly and must ride along on every request.
  withCredentials: true,
});

service.interceptors.request.use((config) => {
  config.headers["Accept-Language"] = getLocale();
  if ((config as RequestOptions).mask !== false) {
    setPending(1);
  }
  return config;
});

const MASKED_CONFIG = new WeakSet<object>();

function isBusinessJson(contentType: string) {
  return contentType.includes("application/json") || contentType.includes("text/html");
}

(service.interceptors.response.use as any)(async (res: any) => {
    const config = res.config as RequestOptions;
    if (config.mask !== false) {
      setPending(-1);
    }
    // Blob responses (exports) still carry the JSON envelope when they fail.
    if (res.data instanceof Blob && res.data.type === "application/json") {
      res.data = JSON.parse(await res.data.text());
    }
    const contentType = String(res.headers["content-type"] || "application/json; charset=UTF-8");
    if (!isBusinessJson(contentType)) {
      return res;
    }
    const body = res.data as Envelope;
    const code = body?.code ?? 200;
    let msg = body?.msg || t(errorCode[code] || errorCode.default);
    if (msg.includes("timed out")) {
      msg = t("network.timeout");
    }
    if (code === 200) {
      return body;
    }
    if (code === 401) {
      sessionExpiredListeners.forEach((listener) => listener(msg));
      throw new ApiError(msg, code);
    }
    if (config.reportBusinessError !== false) {
      requestErrorListeners.forEach((listener) => listener(msg));
    }
    throw new ApiError(msg, code);
  },
  (error) => {
    const config = (error?.config || {}) as RequestOptions;
    if (config.mask !== false && !MASKED_CONFIG.has(error)) {
      MASKED_CONFIG.add(error);
      setPending(-1);
    }
    let message: string = error?.message || "";
    if (message === "Network Error") {
      message = t("network.networkErr");
    } else if (message.includes("timeout")) {
      message = t("network.timeout");
    } else if (message.includes("status code")) {
      message = t("network.codeErr", { code: message.slice(-3) });
    }
    // Aborted requests are a normal consequence of leaving a page.
    if (!axios.isCancel(error) && error?.code !== "ERR_CANCELED") {
      requestErrorListeners.forEach((listener) => listener(message));
    }
    throw error;
  }
);

export class ApiError extends Error {
  code: number;

  constructor(message: string, code: number) {
    super(message);
    this.name = "ApiError";
    this.code = code;
  }
}

/** Runs a request and unwraps the business envelope's data field. */
export async function request<T = any>(config: RequestOptions): Promise<Envelope<T>> {
  return (await service.request<Envelope<T>, Envelope<T>>(config)) as Envelope<T>;
}
