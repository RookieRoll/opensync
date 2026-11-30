import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";

import { jobDeleteTask, jobGetJob, jobGetTask, jobGetTaskCurrent, jobPut } from "@/api/job";
import { SpeedSparkline } from "@/components/SpeedSparkline";
import { averageSyncSpeed } from "@/utils/syncSpeed";
import { formatDuration, parseSize, parseTime } from "@/utils/utils";
import { TASK_CURRENT_PAGE_SIZES, TASK_PAGE_SIZES, loadTaskCurrentPageSize, loadTaskPageSize, saveTaskCurrentPageSize, saveTaskPageSize } from "@/utils/jobPagination";
import taskItemStatus from "@/utils/taskItemStatus";
import taskStatus from "@/utils/taskStatus";
import { Button, Pagination, Progress, Select, Table, Tag, Tabs, confirm, message, type Column } from "@/ui";
import { t } from "@/i18n";

interface CurrentTaskRow {
  id?: number;
  fileName?: string;
  fileSize?: number;
  progress?: number;
  status?: number;
  type?: number;
  isPath?: number;
  [key: string]: unknown;
}

interface CurrentSnapshot {
  duration: number;
  num: Record<string, number>;
  size: Record<string, number>;
  speed: number;
  doingTask: CurrentTaskRow[];
  [key: string]: unknown;
}

interface TaskRow {
  id: number;
  status: number;
  allNum: number;
  successNum: number;
  failNum: number;
  otherNum: number;
  createTime: number;
  errMsg?: string;
  fileRetry?: unknown;
  fileStats?: Record<string, { count: number; size: number }>;
  runTime?: number;
  endTime?: number;
  duration?: number;
  [key: string]: unknown;
}

const STATUS_TABS = [1, 0, 2, 7, 3, 4, 5, 6, 8, 9];

export default function CurrentTaskPage() {
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const jobId = searchParams.get("jobId");

  const [jobs, setJobs] = useState<Array<{ id: number; remark: string }>>([]);
  const [current, setCurrent] = useState<(CurrentSnapshot & Record<string, any>) | null>(null);
  const [history, setHistory] = useState<TaskRow[]>([]);
  const [historyCount, setHistoryCount] = useState(0);
  const [historyPage, setHistoryPage] = useState(1);
  const [historyPageSize, setHistoryPageSize] = useState(() => loadTaskPageSize());
  const [statusTab, setStatusTab] = useState(1);
  const [itemPage, setItemPage] = useState(1);
  const [itemPageSize, setItemPageSize] = useState(() => loadTaskCurrentPageSize());
  const [fetchedItems, setFetchedItems] = useState<CurrentTaskRow[]>([]);
  const [speedSamples, setSpeedSamples] = useState<number[]>([]);
  const [expanded, setExpanded] = useState<Set<string | number>>(new Set());
  const [busy, setBusy] = useState(false);
  const pollTimer = useRef<number | null>(null);
  const inFlight = useRef(false);
  const previous = useRef<{ duration: number; doneSize: number; speed: number; current: CurrentSnapshot | null }>({
    duration: 0,
    doneSize: 0,
    speed: 0,
    current: null,
  });

  useEffect(() => {
    // Loaded even with a jobId so the picker can show which job is on screen.
    const controller = new AbortController();
    jobGetJob({ pageNum: 1, pageSize: 100 }, controller.signal)
      .then((res) => setJobs((res.data?.dataList as Array<{ id: number; remark: string }>) ?? []))
      .catch(() => undefined);
    return () => controller.abort();
  }, [jobId]);

  const loadHistory = useCallback(async () => {
    if (!jobId) return;
    const controller = new AbortController();
    try {
      const res = await jobGetTask({ id: jobId, pageNum: historyPage, pageSize: historyPageSize }, controller.signal);
      setHistory((res.data?.dataList as TaskRow[]) ?? []);
      setHistoryCount(res.data?.count ?? 0);
    } catch {
      /* reported globally */
    }
  }, [jobId, historyPage, historyPageSize]);

  useEffect(() => {
    void loadHistory();
  }, [loadHistory]);

  const applyCurrent = useCallback((next: CurrentSnapshot | null) => {
    if (!next) {
      setCurrent(null);
      previous.current = { duration: 0, doneSize: 0, speed: 0, current: null };
      return;
    }
    const doingSize = (next.doingTask ?? []).reduce((sum, row) => sum + (row.fileSize || 0) * ((row.progress || 0) / 100), 0);
    const remainSize = (next.size?.running ?? 0) - doingSize + (next.size?.wait ?? 0);
    const doneSize = (next.size?.success ?? 0) + doingSize;
    let speed = previous.current.current ? previous.current.speed : 0;
    if (previous.current.current && next.duration !== previous.current.duration && doneSize !== previous.current.doneSize) {
      speed = (doneSize - previous.current.doneSize) / (next.duration - previous.current.duration);
    }
    const speedAvg = averageSyncSpeed(next, doneSize);
    const remainTime = speedAvg > 0 ? Math.floor(remainSize / speedAvg) : 0;
    const displayRemain = remainTime > 24 * 3600 ? Math.ceil(remainTime / 60) * 60 : remainTime;
    const allSize = doneSize + remainSize;
    previous.current = { duration: next.duration, doneSize, speed, current: next };
    setCurrent({
      ...next,
      durationText: formatDuration(next.duration, t),
      remainSize,
      doneSize,
      speedAvg,
      speed,
      remainTimeText: formatDuration(displayRemain, t),
      allProgress: allSize > 0 ? (doneSize / allSize) * 100 : 0,
    });
    if (statusTab === 1) {
      setFetchedItems(next.doingTask ?? []);
    }
    const sample = Math.max(0, Number(speedAvg) || 0);
    setSpeedSamples((current) => [...current, sample].slice(-60));
  }, [statusTab]);

  const poll = useCallback(async () => {
    if (!jobId || inFlight.current) return;
    inFlight.current = true;
    try {
      const res = await jobGetTaskCurrent({ id: jobId });
      applyCurrent((res.data as CurrentSnapshot) ?? null);
    } catch {
      /* reported globally */
    } finally {
      inFlight.current = false;
    }
  }, [jobId, applyCurrent]);

  useEffect(() => {
    if (!jobId) return undefined;
    void poll();
    pollTimer.current = window.setInterval(() => void poll(), 610);
    return () => {
      if (pollTimer.current) window.clearInterval(pollTimer.current);
      pollTimer.current = null;
    };
  }, [jobId, poll]);

  const loadStatusItems = useCallback(async () => {
    if (!jobId || statusTab === 1) return;
    const controller = new AbortController();
    try {
      const res = await jobGetTaskCurrent({ id: jobId, status: statusTab }, controller.signal);
      setFetchedItems((res.data as CurrentTaskRow[]) ?? []);
    } catch {
      /* reported globally */
    }
  }, [jobId, statusTab]);

  useEffect(() => {
    if (statusTab === 1) return;
    setFetchedItems([]);
    void loadStatusItems();
  }, [statusTab, loadStatusItems]);

  const itemRows = useMemo(() => {
    const start = (itemPage - 1) * itemPageSize;
    return fetchedItems.slice(start, start + itemPageSize);
  }, [fetchedItems, itemPage, itemPageSize]);

  const metrics = useMemo(() => {
    const counts = current?.num ?? {};
    const sizes = current?.size ?? {};
    const keys = ["wait", "running", "success", "fail", "other"];
    const total = { count: keys.reduce((sum, key) => sum + (counts[key] || 0), 0), size: keys.reduce((sum, key) => sum + (sizes[key] || 0), 0) };
    return [
      { key: "total", label: t("current.totalFiles"), ...total },
      { key: "success", label: t("current.completed"), count: counts.success || 0, size: sizes.success || 0 },
      { key: "running", label: t("current.running"), count: counts.running || 0, size: sizes.running || 0 },
      { key: "wait", label: t("current.wait"), count: counts.wait || 0, size: sizes.wait || 0 },
    ];
  }, [current]);

  const abort = async () => {
    if (!jobId) return;
    const ok = await confirm({ title: t("common.tips"), message: t("current.abortConfirm"), confirmText: t("common.confirm"), cancelText: t("common.cancel") });
    if (!ok) return;
    setBusy(true);
    try {
      await jobPut({ pause: true, id: Number(jobId), abort: true });
      message.success(t("current.abortSent"));
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const removeTask = async (row: TaskRow) => {
    const ok = await confirm({ title: t("common.tips"), message: t("task.deleteConfirm"), danger: true, confirmText: t("common.delete"), cancelText: t("common.cancel") });
    if (!ok) return;
    try {
      const res = await jobDeleteTask(row.id);
      message.success(res.msg);
      void loadHistory();
    } catch {
      /* reported globally */
    }
  };

  const retryAll = async (taskId: number) => {
    try {
      const res = await jobPut({ action: "retryAll", taskId });
      const count = res.data?.count ?? 0;
      message.success(count ? t("taskDetail.addedRetries", { count }) : t("taskDetail.noRetries"));
      void loadHistory();
    } catch {
      /* reported globally */
    }
  };

  const itemColumns: Column<CurrentTaskRow>[] = [
    { key: "fileName", title: t("taskDetail.fileName"), render: (row) => <span className="mono small">{String(row.fileName || row.srcPath || "--")}</span> },
    { key: "fileSize", title: t("taskDetail.fileSize"), render: (row) => (row.fileSize != null ? parseSize(row.fileSize) : "--") },
    {
      key: "progress",
      title: t("task.progress"),
      render: (row) => (row.progress != null ? <Progress percent={Number(row.progress)} label={`${Math.min(100, Math.round(Number(row.progress)))}%`} /> : "--"),
    },
    { key: "status", title: t("task.status"), render: (row) => (row.status != null ? taskItemStatus(row.status) : "--") },
    { key: "type", title: t("taskDetail.operateType"), render: (row) => (row.type === 0 ? t("taskDetail.copyCreate") : row.type === 1 ? t("taskDetail.delete") : row.type === 2 ? t("taskDetail.move") : "--") },
  ];

  const historyColumns: Column<TaskRow>[] = [
    { key: "status", title: t("task.status"), render: (row) => <Tag variant={row.status === 2 ? "success" : row.status === 1 ? "info" : "warning"}>{taskStatus(row.status)}</Tag> },
    {
      key: "progress",
      title: t("task.progress"),
      render: (row) => (
        <div className="row">
          <Tag>{row.allNum ?? 0}</Tag>
          <Tag variant="success">{row.successNum ?? 0}</Tag>
          <Tag variant="danger">{row.failNum ?? 0}</Tag>
          <Tag variant="warning">{row.otherNum ?? 0}</Tag>
        </div>
      ),
    },
    {
      key: "stats",
      title: t("taskDetail.stats"),
      render: (row) => {
        if (!row.fileStats) return "--";
        const totals = ["copy", "move", "delete"].reduce(
          (sum, key) => ({ count: sum.count + (row.fileStats?.[key]?.count ?? 0), size: sum.size + (row.fileStats?.[key]?.size ?? 0) }),
          { count: 0, size: 0 }
        );
        return (
          <div className="stack small">
            <span>
              {t("taskDetail.processedFiles", { count: totals.count })} · {parseSize(totals.size)}
            </span>
            <span className="muted">
              {t("current.startAt")}: {parseTime(row.runTime || row.createTime) || "--"} · {t("taskDetail.endTime")}: {parseTime(row.endTime) || "--"}
            </span>
            {row.status > 1 && row.failNum > 0 ? (
              <Button size="small" onClick={() => retryAll(row.id)}>
                {t("taskDetail.retryAll")}
              </Button>
            ) : null}
          </div>
        );
      },
    },
    { key: "createTime", title: t("common.createdAt"), render: (row) => parseTime(row.createTime) },
    {
      key: "operate",
      title: t("common.operate"),
      render: (row) => (
        <div className="row">
          <Button size="small" disabled={row.status === 1} onClick={() => navigate(`/home/task/detail?taskId=${row.id}`)}>
            {t("home.detail")}
          </Button>
          <Button size="small" variant="danger" disabled={row.status === 1} onClick={() => removeTask(row)}>
            {row.status === 1 ? t("task.deleteUnavailable") : t("common.delete")}
          </Button>
        </div>
      ),
    },
  ];

  if (!jobId) {
    return (
      <div className="card">
        <h1 className="card__title">{t("task.jobDetail")}</h1>
        <p className="muted">{t("task.noTask")}</p>
        <Select
          aria-label={t("home.jobName")}
          style={{ maxWidth: 320 }}
          value=""
          placeholder={t("home.jobName")}
          onChange={(event) => setSearchParams({ jobId: event.target.value })}
          options={jobs.map((job) => ({ label: job.remark || `#${job.id}`, value: String(job.id) }))}
        />
      </div>
    );
  }

  return (
    <div className="stack">
      <div className="card">
        <div className="row row--between">
          <div className="row">
            <Button size="small" onClick={() => navigate(-1)}>
              {t("common.back")}
            </Button>
            <strong>{t("task.jobDetail")}</strong>
            <Select
              aria-label={t("home.jobName")}
              style={{ width: 220 }}
              value={jobId}
              onChange={(event) => setSearchParams({ jobId: event.target.value })}
              options={jobs.map((job) => ({ label: job.remark || `#${job.id}`, value: String(job.id) }))}
            />
          </div>
          <div className="row">
            <Button size="small" variant="danger" disabled={busy || !current} onClick={abort}>
              {t("current.abort")}
            </Button>
            <Button size="small" onClick={() => void poll()}>
              {t("common.refresh")}
            </Button>
          </div>
        </div>

        {current ? (
          <div className="stack" style={{ marginTop: 12 }}>
            <div className="row">
              {metrics.map((metric) => (
                <div key={metric.key} className="card" style={{ marginBottom: 0, minWidth: 150 }}>
                  <div className="small muted">{metric.label}</div>
                  <div>
                    {metric.count} · {parseSize(metric.size)}
                  </div>
                </div>
              ))}
              <div className="card" style={{ marginBottom: 0, minWidth: 150 }}>
                <div className="small muted">{t("current.avgSpeed")}</div>
                <div>{parseSize(Math.round(current.speedAvg ?? 0))}/s</div>
              </div>
              <div className="card" style={{ marginBottom: 0, minWidth: 150 }}>
                <div className="small muted">{t("current.finishAt")}</div>
                <div>{String(current.remainTimeText ?? "--")}</div>
              </div>
            </div>
            <Progress percent={Number(current.allProgress ?? 0)} label={`${Math.round(Number(current.allProgress ?? 0))}%`} />
            <SpeedSparkline samples={speedSamples} />
            <div className="small muted">
              {t("current.duration")}: {current.durationText} · {t("current.speedTip")}
            </div>
          </div>
        ) : (
          <p className="muted">{t("current.notRunning")}</p>
        )}
      </div>

      <div className="card">
        <Tabs
          label={t("current.currentStatus")}
          value={String(statusTab)}
          onChange={(value) => {
            setStatusTab(Number(value));
            setItemPage(1);
          }}
          options={STATUS_TABS.map((status) => ({ label: taskItemStatus(status), value: String(status) }))}
        />
        <Table
          columns={itemColumns}
          data={itemRows}
          rowKey={(row) => row.id ?? String(row.fileName ?? row.srcPath ?? "")}
          empty={t("current.noFilesYet")}
          expandable={() => true}
          expandedRender={(row) => (
            <div className="stack small">
              <span>
                {t("taskDetail.sourcePath")}: <span className="mono">{String(row.srcPath ?? "--")}</span>
              </span>
              <span>
                {t("taskDetail.targetPath")}: <span className="mono">{String(row.dstPath ?? "--")}</span>
              </span>
              {row.failedReason ? <span className="ui-form-error">{String(row.failedReason)}</span> : null}
            </div>
          )}
          expandedKeys={expanded}
          onToggleExpand={(key) =>
            setExpanded((currentSet) => {
              const next = new Set(currentSet);
              if (next.has(key)) next.delete(key);
              else next.add(key);
              return next;
            })
          }
        />
        <Pagination
          page={itemPage}
          pageSize={itemPageSize}
          total={fetchedItems.length}
          pageSizes={TASK_CURRENT_PAGE_SIZES}
          onChange={setItemPage}
          onPageSizeChange={(size) => {
            setItemPageSize(size);
            saveTaskCurrentPageSize(size);
            setItemPage(1);
          }}
        />
      </div>

      <div className="card">
        <h2 className="card__title">{t("task.records")}</h2>
        <Table columns={historyColumns} data={history} rowKey={(row) => row.id} empty={t("task.noTask")} />
        <Pagination
          page={historyPage}
          pageSize={historyPageSize}
          total={historyCount}
          pageSizes={TASK_PAGE_SIZES}
          onChange={setHistoryPage}
          onPageSizeChange={(size) => {
            setHistoryPageSize(size);
            saveTaskPageSize(size);
            setHistoryPage(1);
          }}
        />
      </div>
    </div>
  );
}
