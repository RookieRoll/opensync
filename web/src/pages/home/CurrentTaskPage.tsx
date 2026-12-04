import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";

import { jobDeleteTask, jobGetJob, jobGetTask, jobGetTaskCurrent, jobPut } from "@/api/job";
import { averageSyncSpeed } from "@/utils/syncSpeed";
import { formatDuration, parseSize, parseTime } from "@/utils/utils";
import { TASK_PAGE_SIZES, loadTaskPageSize, saveTaskPageSize } from "@/utils/jobPagination";
import TaskFilesPanel, { type FileTask } from "@/components/TaskFilesPanel";
import taskStatus from "@/utils/taskStatus";
import { Button, Pagination, Progress, Select, Table, Tag, confirm, message, type Column } from "@/ui";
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

export default function CurrentTaskPage() {
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const jobId = searchParams.get("jobId");

  const [jobs, setJobs] = useState<Array<{ id: number; remark: string; srcPath?: string; dstPath?: string; enable?: number }>>([]);
  const [current, setCurrent] = useState<(CurrentSnapshot & Record<string, any>) | null>(null);
  const [history, setHistory] = useState<TaskRow[]>([]);
  const [historyCount, setHistoryCount] = useState(0);
  const [historyPage, setHistoryPage] = useState(1);
  const [historyPageSize, setHistoryPageSize] = useState(() => loadTaskPageSize());
  const [selectedTask, setSelectedTask] = useState<FileTask | null>(null);
  const [defaultTask, setDefaultTask] = useState<FileTask | null>(null);
  const [fileSummary, setFileSummary] = useState<any>(null);
  const updateFileSummary = useCallback((summary: any) => setFileSummary(summary), []);
  const updateFileStatus = useCallback((id: number, status: number) => {
    const update = (task: FileTask | null) => task?.id === id && task.status !== status ? { ...task, status } : task;
    setSelectedTask(update);
    setDefaultTask(update);
  }, []);
  useEffect(() => { setSelectedTask(null); setDefaultTask(null); setCurrent(null); setFileSummary(null); }, [jobId]);
  const [busy, setBusy] = useState(false);
  const pollTimer = useRef<number | null>(null);
  const inFlight = useRef(false);
  const historyPending = useRef(false);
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
      .then((res) => setJobs(res.data?.dataList ?? []))
      .catch(() => undefined);
    return () => controller.abort();
  }, [jobId]);

  const loadHistory = useCallback(async () => {
    if (!jobId) return;
    const controller = new AbortController();
    try {
      const res = await jobGetTask({ id: jobId, pageNum: historyPage, pageSize: historyPageSize }, controller.signal);
      setHistory((res.data?.dataList as TaskRow[]) ?? []);
      const records = (res.data?.dataList as TaskRow[]) ?? [];
      setDefaultTask(previous => records.find(task => task.id === previous?.id) ?? previous ?? records[0] ?? null);
      historyPending.current = ((res.data?.dataList as TaskRow[]) ?? []).some(row => row.status === 0 || row.status === 1);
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
    const doingSize = Number(next.runningDoneSize ?? (next.doingTask ?? []).reduce((sum, row) => sum + (row.fileSize || 0) * ((row.progress || 0) / 100), 0));
    if (next.taskId) setDefaultTask({ id: Number(next.taskId), status: Number(next.status), createTime: Number(next.createTime) });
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
  }, []);

  const poll = useCallback(async () => {
    if (!jobId || inFlight.current) return;
    inFlight.current = true;
    try {
      const res = await jobGetTaskCurrent({ id: jobId });
      const finished = !res.data && (previous.current.current !== null || historyPending.current);
      applyCurrent((res.data as CurrentSnapshot) ?? null);
      if (finished) {
        historyPending.current = true;
        await loadHistory();
      }
    } catch {
      /* reported globally */
    } finally {
      inFlight.current = false;
    }
  }, [jobId, applyCurrent, loadHistory]);

  useEffect(() => {
    if (!jobId) return undefined;
    void poll();
    pollTimer.current = window.setInterval(() => void poll(), 610);
    return () => {
      if (pollTimer.current) window.clearInterval(pollTimer.current);
      pollTimer.current = null;
    };
  }, [jobId, poll]);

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
      if (selectedTask?.id === row.id) setSelectedTask(null);
      if (defaultTask?.id === row.id) setDefaultTask(null);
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

  const fileTasks = Array.from(new Map<number, FileTask>([
    ...(defaultTask ? [defaultTask] : []), ...(selectedTask ? [selectedTask] : []), ...history,
    ...(current?.taskId ? [{ id: Number(current.taskId), status: Number(current.status), createTime: Number(current.createTime) }] : []),
  ].map(task => [task.id, task])).values());
  const job = jobs.find(row => row.id === Number(jobId));
  const viewedTaskId = selectedTask?.id ?? defaultTask?.id ?? null;
  const viewedTask = history.find(row => row.id === viewedTaskId);
  const summary = fileSummary?.taskId === viewedTaskId ? fileSummary : null;
  const fileCounts = summary?.num ?? {};
  const totalFiles = Object.values(fileCounts).reduce<number>((sum, value) => sum + Number(value), 0);
  const progress = totalFiles ? Number(fileCounts.success ?? 0) / totalFiles * 100 : 0;
  const durationSeconds = Number(current?.duration ?? viewedTask?.duration ?? 0);
  const durationClock = [Math.floor(durationSeconds / 3600), Math.floor(durationSeconds / 60) % 60, Math.floor(durationSeconds) % 60].slice(durationSeconds >= 3600 ? 0 : 1).map(value => String(value).padStart(2, "0")).join(":");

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
      <div className="task-page-toolbar">
        <div className="row row--between">
          <div className="row">
            <Button icon="back" size="small" onClick={() => navigate("/home")}>
              {t("design.backJobs")}
            </Button>

          </div>
          <strong className="detail-page-title">{job?.remark || t("task.jobDetail")}</strong>
          <div className="row">
            <Button icon="refresh" className="detail-refresh" size="small" aria-label={t("common.refresh")} title={t("common.refresh")} onClick={() => { void poll(); void loadHistory(); }} />
          </div>
        </div>


      </div>

      <div className="task-status-panel"><div><div className="row"><h1>{job?.remark || t("task.jobDetail")}</h1><Tag variant={current ? "info" : viewedTask?.status === 2 ? "success" : "warning"}>{current ? taskStatus(Number(current.status)) : viewedTask ? taskStatus(viewedTask.status) : "--"}</Tag></div><p>{job?.srcPath || "--"} → {job?.dstPath || "--"}</p></div>{current ? <Button variant="danger" loading={busy} onClick={abort}>{t("current.abort")}</Button> : <Button icon="play" variant="primary" disabled={!job?.enable} onClick={async () => { await jobPut({ id: Number(jobId), pause: null }); setSelectedTask(null); setDefaultTask(null); void poll(); void loadHistory(); }}>{t("design.runAgain")}</Button>}</div>
      <div className="task-metric-grid">
        <div className="task-metric"><span>{t("design.taskProgress")}</span><strong>{current ? Number(current.status) === 0 ? taskStatus(0) : `${Number(current.allProgress ?? progress).toFixed(0)}%` : viewedTask ? t(viewedTask.status === 7 ? "design.stopped" : "design.finished") : "--"}</strong><Progress percent={progress} /></div>
        <div className="task-metric"><span>{t("design.successFiles")}</span><strong>{fileCounts.success ?? viewedTask?.successNum ?? 0}</strong></div>
        <div className="task-metric"><span>{t("current.fail")}</span><strong>{fileCounts.fail ?? viewedTask?.failNum ?? 0}</strong></div>
        <div className="task-metric"><span>{t("design.executionDuration")}</span><strong>{current || viewedTask?.duration != null ? durationClock : "--"}</strong></div>
      </div>
      <TaskFilesPanel key={jobId} taskId={viewedTaskId}
        tasks={fileTasks}
        onStatus={updateFileStatus}
        onSummary={updateFileSummary}
        onSelect={id => setSelectedTask(fileTasks.find(task => task.id === id) ?? null)} />

        {current ? (
          <details className="current-summary runtime-details"><summary>{t("design.runtimeDetails")}</summary>
            <div className="current-metric-grid">
              <div>{t("current.overall")}: {current.firstSync === null ? t("current.noSyncFound") : <Progress percent={Number(current.allProgress ?? 0)} label={`${Number(current.allProgress ?? 0).toFixed(4)}%`} />}</div>
              <div>{t("current.currentStatus")}: {t(current.fileRetry ? "current.retrying" : current.scanFinish ? "current.scanDoneSyncing" : current.firstSync === null ? "current.scanningOnly" : "current.scanningSyncing")}</div>
              <div title={t("current.speedTip")}>{t("current.avgSpeed")}: {parseSize(Math.round(current.speedAvg ?? 0))}/s</div>
              <div>{t("current.instantSpeed")}: {parseSize(Math.round(current.speed ?? 0))}/s</div>
              <div>{t("current.duration")}: {current.durationText}</div>
              <div>{t("current.remaining")}: {current.remainTimeText}</div>
              <div>{t("current.startAt")}: {current.status === 0 ? "--" : parseTime(current.runTime ?? current.createTime) || "--"}</div>
              <div>{t("current.finishAt")}: {current.firstSync === null ? "--" : parseTime(Number(current.runTime ?? current.createTime) + Number(current.duration) + Number(current.remainTime))}</div>
              {metrics.map(metric => <div key={metric.key}>{metric.label}: <span>{metric.count} ({parseSize(metric.size)})</span></div>)}
            </div>
          </details>
        ) : null}


      <div className="card history-panel">
        <div className="panel-heading"><h2>{t("design.executionHistory")}</h2><span>{t("design.historyHint")}</span></div>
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
