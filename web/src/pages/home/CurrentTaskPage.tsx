import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";

import { jobDeleteTask, jobGetJob, jobGetTask, jobGetTaskCurrent, jobPut } from "@/api/job";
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

const TaskDistribution = lazy(() => import("@/components/TaskDistribution"));

const STATUS_TABS = [0, 1, 2, 7, -1];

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
      remainTime: displayRemain,
      remainTimeText: formatDuration(displayRemain, t),
      allProgress: allSize > 0 ? (doneSize / allSize) * 100 : 0,
    });
    if (statusTab === 1) {
      setFetchedItems(next.doingTask ?? []);
    }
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
    { key: "fileName", title: t("taskDetail.fileName"), render: (row) => <span>{String(row.fileName || row.dstPath || "--")}</span> },
    { key: "fileSize", title: t("taskDetail.fileSize"), render: (row) => (row.fileSize != null ? parseSize(row.fileSize) : "--") },
    { key: "type", title: t("taskDetail.operateType"), render: row => <Tag className="file-operation" variant={row.type === 0 ? "info" : "warning"}>{row.type === 0 ? t(row.isPath ? "taskDetail.create" : "taskDetail.copy") : row.type === 1 ? t("taskDetail.delete") : t("taskDetail.move")}</Tag> },
    { key: "status", title: t("task.status"), render: (row) => row.status === 1 && row.progress != null ? <Progress percent={Number(row.progress)} label={`${Math.min(100, Math.round(Number(row.progress)))}%`} /> : row.status != null ? taskItemStatus(row.status) : "--" },
  ];

  const historyColumns: Column<TaskRow>[] = [
    { key: "serial", title: t("task.serial"), render: (_row, index) => (historyPage - 1) * historyPageSize + index + 1 },
    { key: "status", title: t("task.status"), render: (row) => <Tag className="history-status" variant={row.status === 2 ? "success" : row.status === 1 ? "info" : row.status >= 6 ? "danger" : "warning"}>{row.status === 1 && row.fileRetry ? t("current.retrying") : row.status === 1 && !row.allNum ? t("task.scanning") : row.status === 2 && !row.allNum ? t("task.noNeedSync") : taskStatus(row.status)}</Tag> },
    {
      key: "progress",
      title: t("task.progress"),
      render: (row) => row.status === 1 ? t("task.syncingProgress") : (
        <div className="row history-counts">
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
          <details className="history-stats">
            <summary>{t("taskDetail.processedFiles", { count: totals.count })} · {parseSize(totals.size)}</summary>
            <dl>
              <dt>{t("current.startAt")}</dt><dd>{parseTime(row.runTime || row.createTime) || t("taskDetail.unrecorded")}</dd>
              <dt>{t("taskDetail.endTime")}</dt><dd>{parseTime(row.endTime) || t("taskDetail.unrecorded")}</dd>
              <dt>{t("home.duration")}</dt><dd>{row.duration == null ? t("taskDetail.unrecorded") : formatDuration(row.duration, t)}</dd>
              {["copy", "move", "delete", "rapidUpload", "failed"].filter(key => ["copy", "move", "delete"].includes(key) || (key === "rapidUpload" ? row.fileStats?.rapidUpload?.count : row.fileStats?.failed)).map(key => <div className="history-stats-operation" key={key}><dt>{key === "failed" ? t("task.fail") : key === "rapidUpload" ? t("taskDetail.instantUpload") : t(`taskDetail.${key}`)}</dt><dd>{t("taskDetail.filesCount", { count: row.fileStats?.[key]?.count ?? 0 })} · {parseSize(row.fileStats?.[key]?.size ?? 0)}</dd></div>)}
            </dl>
            {row.status > 1 && row.failNum > 0 ? <Button size="small" onClick={() => retryAll(row.id)}>{t("taskDetail.retryAll")}</Button> : null}
          </details>
        );
      },
    },
    { key: "createTime", title: t("common.createdAt"), render: (row) => parseTime(row.createTime) },
    {
      key: "operate",
      title: t("common.operate"),
      render: (row) => (
        <div className="row">
          <Button icon="remove" size="small" variant="danger" disabled={row.status === 1} onClick={() => removeTask(row)}>
            {row.status === 1 ? t("task.deleteUnavailable") : t("common.delete")}
          </Button>
          {row.allNum ? <Button icon="view" size="small" variant="primary" onClick={() => navigate(`/home/task/detail?taskId=${row.id}`)}>{t("home.detail")}</Button> : null}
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
    <div className="stack task-detail-workspace task-detail-workspace--history">
      <div className="card">
        <div className="row row--between">
          <div className="row">
            <Button icon="back" variant="primary" size="small" onClick={() => navigate(-1)}>
              {t("common.back")}
            </Button>

          </div>
          <strong className="detail-page-title">{t("task.jobDetail")}</strong>
          <div className="row">
            <Button icon="refresh" className="detail-refresh" size="small" aria-label={t("common.refresh")} title={t("common.refresh")} onClick={() => { void poll(); void loadHistory(); }} />
          </div>
        </div>

        {current ? (
          <div className="current-summary">
            <div className="current-metric-grid">
              <div>{t("current.overall")}: {current.firstSync === null ? t("current.noSyncFound") : <Progress percent={Number(current.allProgress ?? 0)} label={`${Number(current.allProgress ?? 0).toFixed(4)}%`} />}</div>
              <div>{t("current.currentStatus")}: {t(current.fileRetry ? "current.retrying" : current.scanFinish ? "current.scanDoneSyncing" : current.firstSync === null ? "current.scanningOnly" : "current.scanningSyncing")}</div>
              <div title={t("current.speedTip")}>{t("current.avgSpeed")}: {parseSize(Math.round(current.speedAvg ?? 0))}/s</div>
              <div>{t("current.instantSpeed")}: {parseSize(Math.round(current.speed ?? 0))}/s</div>
              <div>{t("current.duration")}: {current.durationText}</div>
              <div>{t("current.remaining")}: {current.remainTimeText}</div>
              <div>{t("current.startAt")}: {parseTime(current.createTime) || "--"}</div>
              <div>{t("current.finishAt")}: {current.firstSync === null ? "--" : parseTime(Number(current.createTime) + Number(current.duration) + Number(current.remainTime))}</div>
              {metrics.map(metric => <div key={metric.key}>{metric.label}: <span>{metric.count} ({parseSize(metric.size)})</span></div>)}
            </div>
            <Button className="current-abort" variant="danger" loading={busy} onClick={abort}>{t("current.abort")}</Button>
          </div>
        ) : null}

      </div>

      {current ? <div className="card current-files-panel">
        {current.firstSync === null ? <div className="current-scanning">{t("current.noFilesYet")}</div> : <Suspense fallback={null}><TaskDistribution counts={current.num} sizes={current.size} /></Suspense>}
        <div className="current-file-list">
        <Tabs
          label={t("current.currentStatus")}
          value={String(statusTab)}
          onChange={(value) => {
            setStatusTab(Number(value));
            setItemPage(1);
          }}
          options={STATUS_TABS.map((status, index) => ({ label: t(`current.${["wait", "running", "success", "fail", "other"][index]}`), value: String(status) }))}
        />
        <Table
          columns={itemColumns}
          data={itemRows}
          rowKey={(row) => row.id ?? String(row.fileName ?? row.srcPath ?? "")}
          empty={t("current.noFilesYet")}
          expandable={() => true}
          expandHeader="--"
          expandedRender={(row) => (
            <div className="file-expanded-details">
              {row.type !== 1 ? <div className="form-box-item"><div className="form-box-item-label">{t("taskDetail.sourcePath")}</div><div className="form-box-item-value">{String(row.srcPath ?? "--")}</div></div> : null}
              <div className="form-box-item"><div className="form-box-item-label">{t("taskDetail.targetPath")}</div><div className="form-box-item-value">{String(row.dstPath ?? "--")}</div></div>
              <div className="form-box-item"><div className="form-box-item-label">{t("common.createdAt")}</div><div className="form-box-item-value">{parseTime(row.createTime) || "--"}</div></div>
              {row.failedReason || row.errMsg ? <span className="file-error ui-form-error">{String(row.failedReason || row.errMsg)}</span> : null}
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
      </div> : null}

      <div className="card history-panel">
        <Table columns={historyColumns} data={history} rowKey={(row) => row.id} empty={t("task.noTask")} />
        <div className="history-footer"><div className="row small history-legend"><span>{t("task.legend")}:</span><Tag variant="info">{t("task.total")}</Tag><Tag variant="success">{t("current.success")}</Tag><Tag variant="danger">{t("current.fail")}</Tag><Tag variant="warning">{t("current.other")}</Tag></div>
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
        /></div>
      </div>
    </div>
  );
}
