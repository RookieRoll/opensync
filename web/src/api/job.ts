import { request, type RequestOptions } from "./client";

const opt = (url: string, method: string, extra: RequestOptions = {}): RequestOptions => ({
  url,
  method,
  mask: false,
  ...extra,
});

/* ---------- job groups ---------- */

export const getJobGroups = (params?: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/job/groups", "get", { params, signal }));

export const addJobGroup = (data: Record<string, unknown>) => request(opt("/job/groups", "post", { data }));

export const updateJobGroup = (data: Record<string, unknown>) => request(opt("/job/groups", "put", { data }));

export const deleteJobGroup = (data: Record<string, unknown>) => request(opt("/job/groups", "delete", { data }));

/* ---------- job links ---------- */

export const getJobLinks = (params?: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/job/links", "get", { params, signal }));

export const addJobLink = (data: Record<string, unknown>) => request(opt("/job/links", "post", { data }));

export const updateJobLink = (data: Record<string, unknown>) => request(opt("/job/links", "put", { data }));

export const deleteJobLinkData = (data: Record<string, unknown>) => request(opt("/job/links", "delete", { data }));

/* ---------- engines (wire name stays /alist + alistId) ---------- */

export const openListGet = (signal?: AbortSignal) => request(opt("/alist", "get", { signal }));

export const openListGetPath = (alistId: number, path: string, signal?: AbortSignal) =>
  request(opt("/alist", "get", { params: { alistId, path }, signal }));

export const openListCreateDirectory = (alistId: number, parent: string, name: string) =>
  request(opt("/alist", "post", { data: { action: "mkdir", alistId, parent, name } }));

export const openListPost = (data: Record<string, unknown>) => request(opt("/alist", "post", { data }));

export const openListPut = (data: Record<string, unknown>) => request(opt("/alist", "put", { data }));

export const openListDelete = (id: number) => request(opt("/alist", "delete", { data: { id } }));

/* ---------- storage mounts ---------- */

export const storageGet = (engineId: number, signal?: AbortSignal) =>
  request(opt("/storage", "get", { params: { engineId }, signal }));

export const storageLocalBrowse = (path?: string, signal?: AbortSignal) =>
  request(opt("/storage", "get", { params: { action: "localBrowse", ...(path ? { path } : {}) }, signal }));

export const storageSmbDiscover = (signal?: AbortSignal) =>
  request(opt("/storage", "get", { params: { action: "smbDiscover" }, signal }));

export const storageSmbShares = (data: Record<string, unknown>) =>
  request(opt("/storage", "post", { data: { action: "smbShares", ...data } }));

export const storageSftpTest = (data: Record<string, unknown>) =>
  request(opt("/storage", "post", { data }));

export const storageFolder = (data: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/storage", "post", { data, signal }));

export const storageAliyunAuthStart = (engineId: number) =>
  request(opt("/storage", "post", { data: { action: "aliyunAuthStart", engineId } }));

export const storageAliyunAuthPoll = (engineId: number, handle: string) =>
  request(opt("/storage", "post", { data: { action: "aliyunAuthPoll", engineId, handle } }));

export const storagePost = (data: Record<string, unknown>) => request(opt("/storage", "post", { data }));

export const storagePut = (data: Record<string, unknown>) => request(opt("/storage", "put", { data }));

export const storageDelete = (id: number) => request(opt("/storage", "delete", { data: { id } }));

/* ---------- jobs and tasks ---------- */

export const jobPost = (data: Record<string, unknown>) => request(opt("/job", "post", { data }));

export const jobGetJob = (params: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/job", "get", { params, signal }));

export const jobPut = (data: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/job", "put", { data, signal }));

export const jobDelete = (data: Record<string, unknown>) => request(opt("/job", "delete", { data }));

export const jobGetTaskCurrent = (data?: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/job", "get", { params: { ...data, current: 1 }, signal }));

export const jobGetTask = (params: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/job", "get", { params, signal }));

export const jobDeleteTask = (taskId: number) => request(opt("/job", "delete", { data: { taskId } }));

export const jobGetTaskItem = (params: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/job", "get", { params, signal }));

export const jobRetryFile = (taskId: number, itemId: number) =>
  request(opt("/job", "put", { data: { taskId, itemId, action: "retryFile" } }));

/* ---------- cloud file management (internal engine only) ---------- */

export type CloudAction = "fileList" | "fileRename" | "fileMove" | "fileTask" | "fileCancel";

const cloudOperation = (engineId: number, action: CloudAction, data: Record<string, unknown>, signal?: AbortSignal) =>
  request(opt("/storage", "post", { data: { action, engineId, ...data }, signal }));

export const storageCloudList = (engineId: number, path: string, signal?: AbortSignal) =>
  cloudOperation(engineId, "fileList", { path }, signal);

export const storageCloudRename = (engineId: number, path: string, name: string) =>
  cloudOperation(engineId, "fileRename", { path, name });

export const storageCloudMove = (engineId: number, path: string, destination: string) =>
  cloudOperation(engineId, "fileMove", { path, destination });

export const storageCloudTask = (engineId: number, taskId: number, forget = true) =>
  cloudOperation(engineId, "fileTask", { taskId, forget });

export const storageCloudCancel = (engineId: number, taskId: number) =>
  cloudOperation(engineId, "fileCancel", { taskId });
