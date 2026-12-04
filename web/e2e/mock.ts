import type { Page, Route } from "@playwright/test";

export interface JobRow {
  id: number;
  enable: number;
  remark: string;
  srcPath: string;
  dstPath: string;
  openlistId: number;
  useCacheT: number;
  scanIntervalT: number;
  useCacheS: number;
  scanIntervalS: number;
  method: number;
  sourceMode: number;
  interval: number | null;
  isCron: number;
  exclude: string;
  minFileSize: number | null;
  maxFileSize: number | null;
  groupId: number | null;
  groupName?: string;
  createTime: number;
  lastTask?: Record<string, any> | null;
}

export interface World {
  user: { id: number; userName: string } | null;
  /** "business" answers HTTP 200 + code 401, "http" answers HTTP 401. */
  loginFailure: "none" | "business" | "http" | "serverError";
  /** Fails the next job list request: business code 401 or HTTP 401. */
  jobFailure: "none" | "business" | "http";
  /** Fails the boot session check: business code 401 or HTTP 401. */
  sessionFailure: "none" | "business" | "http";
  jobs: JobRow[];
  groups: Array<{ id: number; name: string; jobCount: number }>;
  tasks: Array<Record<string, any>>;
  taskItems: Array<Record<string, any>>;
  settings: Record<string, any>;
  settingsSave: "ok" | "error";
  engines: Array<Record<string, any>>;
  mounts: Array<Record<string, any>>;
  /** Artificial latency so a stale page response can race a newer one. */
  pageDelay: Record<number, number>;
  /** Values the server keeps instead of the posted ones, proving a re-read. */
  settingsAfterSave: Record<string, any> | null;
  /** Latency for the login response, to observe the disabled submit button. */
  loginDelay: number;
  requests: Array<{ method: string; path: string; query: Record<string, string>; body: any }>;
}

function makeJobs(count: number): JobRow[] {
  return Array.from({ length: count }, (_, index) => {
    const id = index + 1;
    return {
      id,
      enable: id % 3 === 0 ? 0 : 1,
      remark: `作业 ${id}`,
      srcPath: `/src/${id}`,
      dstPath: `/dst/${id}: /backup/${id}`,
      openlistId: 2,
      useCacheT: 1,
      scanIntervalT: 1,
      useCacheS: 0,
      scanIntervalS: 0,
      method: id % 3,
      sourceMode: 0,
      interval: 1440,
      isCron: 0,
      exclude: "",
      minFileSize: null,
      maxFileSize: null,
      groupId: id % 2 ? 1 : null,
      groupName: id % 2 ? "照片" : undefined,
      createTime: 1_700_000_000 + id,
      lastTask:
        id === 1
          ? {
              status: 2,
              allNum: 12,
              successNum: 11,
              failNum: 1,
              runTime: 1_700_000_900,
              createTime: 1_700_000_900,
              duration: 95,
              successFileNum: 11,
              successFileSize: 2048,
              failFileSize: 128,
            }
          : null,
    };
  });
}

export function createWorld(overrides: Partial<World> = {}): World {
  return {
    user: { id: 1, userName: "admin" },
    loginFailure: "none",
    jobFailure: "none",
    sessionFailure: "none",
    jobs: makeJobs(25),
    groups: [{ id: 1, name: "照片", jobCount: 13 }],
    tasks: [
      {
        id: 501,
        status: 2,
        allNum: 12,
        successNum: 10,
        failNum: 2,
        otherNum: 0,
        createTime: 1_700_000_500,
        runTime: 1_700_000_500,
        endTime: 1_700_000_560,
        duration: 60,
        fileStats: { copy: { count: 9, size: 2048 }, move: { count: 2, size: 1024 }, delete: { count: 1, size: 0 } },
      },
    ],
    taskItems: Array.from({ length: 15 }, (_, index) => ({
      id: index + 1,
      type: index % 3,
      isPath: 0,
      srcPath: `/src/file-${index + 1}.bin`,
      dstPath: `/dst/file-${index + 1}.bin`,
      fileName: `file-${index + 1}.bin`,
      fileSize: 1024 * (index + 1),
      progress: index === 0 ? 42 : 100,
      status: index === 1 ? 7 : 2,
      createTime: 1_700_000_600 + index,
    })),
    settings: { task_save: 30, timeout: 0, source_full_scan_days: 0 },
    settingsSave: "ok",
    engines: [
      { id: 1, engineType: "taosync", displayName: "opensync", remark: "内置", copyConcurrency: 5 },
      { id: 2, engineType: "openlist", remark: "云端", url: "https://openlist.example", userName: "admin", copyConcurrency: 3 },
    ],
    mounts: [
      { id: 22, engineId: 1, name: "本地", driverType: "local", config: { root_path: "/data" }, copyConcurrency: 5, cacheDays: 30 },
    ],
    pageDelay: {},
    settingsAfterSave: null,
    loginDelay: 0,
    requests: [],
    ...overrides,
  };
}

const envelope = (data: unknown, code = 200, msg = "") => ({ code, data, msg });

async function answer(route: Route, body: unknown, status = 200) {
  try {
    await route.fulfill({
      status,
      contentType: "application/json; charset=UTF-8",
      body: JSON.stringify(body),
    });
  } catch {
    // The page aborted the request (AbortController) — nothing to answer.
  }
}

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

/** Installs the frozen /svr contract with canned data for the whole page. */
export async function installMocks(page: Page, world: World) {
  await page.route("**/svr/**", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname.replace(/^\/svr/, "");
    const query = Object.fromEntries(url.searchParams.entries());
    const method = request.method();
    let body: any = null;
    try {
      body = request.postDataJSON();
    } catch {
      body = request.postData();
    }
    world.requests.push({ method, path, query, body });

    if (path === "/noAuth/login" && method === "DELETE") {
      world.user = null;
      return answer(route, envelope(null));
    }

    if (path === "/noAuth/login" && method === "POST") {
      if (world.loginDelay) await sleep(world.loginDelay);
      if (world.loginFailure === "business") {
        return answer(route, envelope(null, 401, "登录状态已过期"));
      }
      if (world.loginFailure === "http") {
        return answer(route, envelope(null, 401, "sign_in"), 401);
      }
      if (world.loginFailure === "serverError") {
        return answer(route, envelope(null, 500, "用户名或密码错误"));
      }
      world.user = { id: 1, userName: body?.userName ?? "admin" };
      return answer(route, envelope(world.user));
    }

    if (path === "/user") {
      if (world.sessionFailure === "business") {
        return answer(route, envelope(null, 401, "登录状态已过期"));
      }
      if (world.sessionFailure === "http") {
        return answer(route, envelope(null, 401, "sign_in"), 401);
      }
      return world.user ? answer(route, envelope(world.user)) : answer(route, envelope(null, 401, "登录状态已过期"));
    }

    if (path === "/job/groups") {
      return answer(route, envelope({ groups: world.groups, totalCount: world.jobs.length, ungroupedCount: 12 }));
    }

    if (path === "/job" && method === "GET") {
      if (world.jobFailure === "business") {
        return answer(route, envelope(null, 401, "登录状态已过期"));
      }
      if (world.jobFailure === "http") {
        return answer(route, envelope(null, 401, "sign_in"), 401);
      }
      if (query.taskId) {
        let items = world.taskItems;
        const num = { wait: 0, running: 0, success: 0, fail: 0, other: 0 };
        for (const item of items) num[item.status === 0 ? "wait" : item.status === 1 ? "running" : item.status === 2 ? "success" : item.status === 7 ? "fail" : "other"]++;
        if (query.files) {
          if (query.status !== undefined) items = items.filter(item => query.status === "-1" ? ![0,1,2,7].includes(item.status) : item.status === Number(query.status));
          if (query.type !== undefined) items = items.filter(item => item.type === Number(query.type));
          if (query.rapidUpload === "1") items = items.filter(item => Boolean(item.rapidUpload));
          if (query.search) items = items.filter(item => [item.fileName,item.srcPath,item.dstPath].some(value => String(value ?? "").toLowerCase().includes(query.search.toLowerCase())));
        }
        const count = items.length;
        const offset = (Number(query.pageNum ?? 1)-1)*Number(query.pageSize ?? 50);
        return answer(route, envelope({ dataList: items.slice(offset, offset+Number(query.pageSize ?? 50)), count, summary: { num, duration: (world.tasks.find(task => task.id === Number(query.taskId)) ?? world.tasks[0])?.duration ?? 12 }, task: { ...(world.tasks.find(task => task.id === Number(query.taskId)) ?? world.tasks[0]), id: Number(query.taskId), jobId: (world.tasks.find(task => task.id === Number(query.taskId)) ?? world.tasks[0])?.jobId ?? 1 }, status: (world.tasks.find(task => task.id === Number(query.taskId)) ?? world.tasks[0])?.status ?? 2, active: ((world.tasks.find(task => task.id === Number(query.taskId)) ?? world.tasks[0])?.status ?? 2) < 2 }));
      }
      if (query.id && query.current) {
        const running = world.tasks.find(task => task.status < 2);
        if (!running) return answer(route, envelope(null));
        const doing = world.taskItems.filter((item) => item.progress < 100);
        return answer(
          route,
          envelope({
            taskId: running.id,
            status: running.status,
            duration: 12,
            speed: 1024,
            num: { wait: 1, running: doing.length, success: 10, fail: 0, other: 0 },
            size: { wait: 2048, running: 4096, success: 8192, fail: 0, other: 0 },
            doingTask: doing,
          })
        );
      }
      if (query.id) {
        return answer(route, envelope({ dataList: world.tasks, count: world.tasks.length }));
      }
      const pageNum = Number(query.pageNum ?? 1);
      const pageSize = Number(query.pageSize ?? 10);
      const delay = world.pageDelay[pageNum];
      if (delay) await sleep(delay);
      const grouped = query.groupId ? world.jobs.filter((job) => String(job.groupId) === String(query.groupId)) : world.jobs;
      const searched = query.search ? grouped.filter(job => job.remark.toLowerCase().includes(query.search.toLowerCase())) : grouped;
      const stats = {all: searched.length, enabled: searched.filter(job=>job.enable===1).length, disabled: searched.filter(job=>job.enable!==1).length};
      const filtered = query.enable !== undefined ? searched.filter(job=>job.enable===Number(query.enable)) : searched;
      const start = (pageNum - 1) * pageSize;
      return answer(
        route,
        envelope({ dataList: filtered.slice(start, start + pageSize), count: filtered.length, stats })
      );
    }

    if (path === "/job" && method === "PUT") {
      return answer(route, envelope(null, 200, "操作成功"));
    }

    if (path === "/job" && method === "POST") {
      return answer(route, envelope(null, 200, "操作成功"));
    }

    if (path === "/job" && method === "DELETE") {
      if (body?.taskId != null) world.tasks = world.tasks.filter(task => task.id !== Number(body.taskId));
      return answer(route, envelope(null, 200, "操作成功"));
    }

    if (path === "/openlist") {
      return answer(route, envelope(world.engines));
    }

    if (path === "/storage" && method === "GET") {
      const engineId = Number(query.engineId ?? 0);
      return answer(route, envelope(world.mounts.filter((mount) => !engineId || Number(mount.engineId) === engineId)));
    }

    if (path === "/notify") {
      return answer(route, envelope([]));
    }

    if (path === "/settings" && method === "GET") {
      return answer(route, envelope(world.settings));
    }

    if (path === "/settings" && method === "PUT") {
      if (world.settingsSave === "error") {
        return answer(route, envelope(null, 500, "配置保存失败"));
      }
      world.settings = { ...body?.settings, ...(world.settingsAfterSave ?? {}) };
      return answer(route, envelope(null, 200, "配置已保存并生效"));
    }

    if (path === "/settings/https") {
      return answer(route, envelope({ enabled: false, configured: false, autoStart: false, port: 8025, httpPort: 8023 }));
    }

    if (path === "/settings/api-key") {
      return answer(route, envelope({ enabled: false }));
    }

    if (path === "/settings/update") {
      return answer(
        route,
        envelope({
          version: "1.2.3",
          mode: "executable",
          supported: true,
          manualSupported: true,
          maxBytes: 268_435_456,
          container: false,
          architecture: "x86_64",
          target: "linux",
          result: {},
        })
      );
    }

    return answer(route, envelope({}));
  });
}

/** Fails the test when the page requested an asset that does not exist. */
export async function trackAssetFailures(page: Page, sink: string[]) {
  page.on("response", (response) => {
    const url = new URL(response.url());
    if (url.pathname.startsWith("/svr")) return;
    if (response.status() >= 400) sink.push(`${response.status()} ${url.pathname}`);
  });
  page.on("pageerror", (error) => sink.push(`pageerror ${error.message}`));
}

export function requestsTo(world: World, path: string, method = "GET") {
  return world.requests.filter((entry) => entry.path === path && entry.method === method);
}
