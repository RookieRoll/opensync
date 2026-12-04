import { useEffect, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { jobDeleteTask, jobGetJob, jobGetTask, jobGetTaskCurrent, jobPut } from "@/api/job";
import TaskRunSummary, { type RunSummary } from "@/components/TaskRunSummary";
import { formatDuration, parseSize, parseTime } from "@/utils/utils";
import { TASK_PAGE_SIZES, loadTaskPageSize, saveTaskPageSize } from "@/utils/jobPagination";
import taskStatus from "@/utils/taskStatus";
import { Button, Pagination, Select, Table, Tag, confirm, message, type Column } from "@/ui";
import { t } from "@/i18n";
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
    canDelete?: boolean;
    fileStats?: Record<string, {
        count: number;
        size: number;
    }>;
    runTime?: number;
    endTime?: number;
    duration?: number;
}
interface JobRow {
    id: number;
    remark: string;
    srcPath: string;
    dstPath: string;
    enable: number;
}
interface ActiveTask extends RunSummary {
    taskId?: number;
    status: number;
}
export default function CurrentTaskPage() {
    const navigate = useNavigate();
    const [searchParams, setSearchParams] = useSearchParams();
    const jobId = searchParams.get("jobId");
    const [jobs, setJobs] = useState<JobRow[]>([]);
    const [current, setCurrent] = useState<ActiveTask | null>(null);
    const [history, setHistory] = useState<TaskRow[]>([]);
    const [historyCount, setHistoryCount] = useState(0);
    const [historyPage, setHistoryPage] = useState(1);
    const [historyPageSize, setHistoryPageSize] = useState(() => loadTaskPageSize());
    const [busy, setBusy] = useState(false);
    const [historyRefresh, setHistoryRefresh] = useState(0);
    const [currentRefresh, setCurrentRefresh] = useState(0);
    const historyPending = useRef(false);
    const previousTask = useRef<number | null>(null);

    useEffect(() => {
        setCurrent(null);
        setHistory([]);
        setHistoryCount(0);
        setHistoryPage(1);
        historyPending.current = false;
        previousTask.current = null;
    }, [jobId]);

    useEffect(() => {
        const controller = new AbortController();
        jobGetJob({ pageNum: 1, pageSize: 100 }, controller.signal).then(res => setJobs(res.data?.dataList ?? [])).catch(() => undefined);
        return () => controller.abort();
    }, []);

    useEffect(() => {
        if (!jobId) return;
        const controller = new AbortController();
        async function loadHistory() {
            try {
                const res = await jobGetTask({ id: jobId, pageNum: historyPage, pageSize: historyPageSize }, controller.signal);
                if (controller.signal.aborted) return;
                const count = res.data?.count ?? 0;
                const lastPage = Math.max(1, Math.ceil(count / historyPageSize));
                if (historyPage > lastPage) {
                    setHistory([]);
                    setHistoryPage(lastPage);
                    return;
                }
                const records = (res.data?.dataList ?? []) as TaskRow[];
                setHistory(records);
                setHistoryCount(count);
                historyPending.current = records.some(row => row.status < 2 || row.canDelete === false);
            } catch { /* reported globally */ }
        }
        void loadHistory();
        return () => controller.abort();
    }, [jobId, historyPage, historyPageSize, historyRefresh]);

    useEffect(() => {
        if (!jobId) return;
        const controller = new AbortController();
        let timer: number | undefined;
        async function poll() {
            try {
                const res = await jobGetTaskCurrent({ id: jobId }, controller.signal);
                if (controller.signal.aborted) return;
                const active = res.data as ActiveTask | null;
                setCurrent(active);
                const taskId = active?.taskId ?? null;
                if (taskId !== previousTask.current || (!active && historyPending.current)) {
                    if (!active) historyPending.current = true;
                    setHistoryRefresh(value => value + 1);
                }
                previousTask.current = taskId;
            } catch { /* reported globally */ }
            finally {
                if (!controller.signal.aborted) timer = window.setTimeout(poll, 1200);
            }
        }
        void poll();
        return () => {
            controller.abort();
            window.clearTimeout(timer);
        };
    }, [jobId, currentRefresh]);

    const refreshHistory = () => setHistoryRefresh(value => value + 1);
    const refreshCurrent = () => setCurrentRefresh(value => value + 1);
    const abort = async () => {
        const taskId = current?.taskId;
        if (!jobId || !taskId || !(await confirm({ title: t("common.tips"), message: t("current.abortConfirm"), confirmText: t("common.confirm"), cancelText: t("common.cancel") })))
            return;
        setBusy(true);
        try {
            await jobPut({ pause: true, id: Number(jobId), taskId, abort: true });
            message.success(t("current.abortSent"));
            refreshCurrent();
        }
        catch { /* reported globally */ }
        finally {
            setBusy(false);
        }
    };
    const removeTask = async (row: TaskRow) => {
        if (!(await confirm({ title: t("common.tips"), message: t("task.deleteConfirm"), danger: true, confirmText: t("common.delete"), cancelText: t("common.cancel") })))
            return;
        try {
            const res = await jobDeleteTask(row.id);
            message.success(res.msg);
            refreshHistory();
        }
        catch { /* reported globally */ }
    };
    const retryAll = async (taskId: number) => {
        try {
            const res = await jobPut({ action: "retryAll", taskId });
            const count = res.data?.count ?? 0;
            message.success(count ? t("taskDetail.addedRetries", { count }) : t("taskDetail.noRetries"));
            refreshHistory();
        }
        catch { /* reported globally */ }
    };
    const historyColumns: Column<TaskRow>[] = [
        { key: "serial", title: t("task.serial"), render: (_row, index) => (historyPage - 1) * historyPageSize + index + 1 },
        { key: "status", title: t("task.status"), render: (row) => <Tag className="history-status" variant={row.status === 2 ? "success" : row.status === 1 ? "info" : row.status >= 6 ? "danger" : "warning"}>{row.status === 1 && row.fileRetry ? t("current.retrying") : row.status === 1 && !row.allNum ? t("task.scanning") : row.status === 2 && !row.allNum ? t("task.noNeedSync") : taskStatus(row.status)}</Tag> },
        {
            key: "progress",
            title: t("task.progress"),
            render: (row) => row.status === 1 ? t("task.syncingProgress") : (<div className="history-counts">
              {[["total", "taskFiles.all", row.allNum], ["success", "current.success", row.successNum], ["fail", "current.fail", row.failNum], ["other", "current.other", row.otherNum]].map(([key, label, count]) => (
                <span className={"history-count-item is-" + key} key={key}><span>{t(String(label))}</span><strong>{count ?? 0}</strong></span>
              ))}
            </div>),
        },
        {
            key: "stats",
            title: t("taskDetail.stats"),
            render: (row) => {
                if (!row.fileStats)
                    return "--";
                const totals = ["copy", "move", "delete"].reduce((sum, key) => ({ count: sum.count + (row.fileStats?.[key]?.count ?? 0), size: sum.size + (row.fileStats?.[key]?.size ?? 0) }), { count: 0, size: 0 });
                return (<details className="history-stats">
            <summary>{t("taskDetail.processedFiles", { count: totals.count })} · {parseSize(totals.size)}</summary>
            <dl>
              <dt>{t("current.startAt")}</dt><dd>{parseTime(row.runTime || row.createTime) || t("taskDetail.unrecorded")}</dd>
              <dt>{t("taskDetail.endTime")}</dt><dd>{parseTime(row.endTime) || t("taskDetail.unrecorded")}</dd>
              <dt>{t("home.duration")}</dt><dd>{row.duration == null ? t("taskDetail.unrecorded") : formatDuration(row.duration, t)}</dd>
              {["copy", "move", "delete", "rapidUpload", "failed"].filter(key => ["copy", "move", "delete"].includes(key) || (key === "rapidUpload" ? row.fileStats?.rapidUpload?.count : row.fileStats?.failed)).map(key => <div className="history-stats-operation" key={key}><dt>{key === "failed" ? t("task.fail") : key === "rapidUpload" ? t("taskDetail.instantUpload") : t(`taskDetail.${key}`)}</dt><dd>{t("taskDetail.filesCount", { count: row.fileStats?.[key]?.count ?? 0 })} · {parseSize(row.fileStats?.[key]?.size ?? 0)}</dd></div>)}
            </dl>
            {row.status > 1 && row.failNum > 0 ? <Button size="small" onClick={() => retryAll(row.id)}>{t("taskDetail.retryAll")}</Button> : null}
          </details>);
            },
        },
        { key: "createTime", title: t("common.createdAt"), render: (row) => parseTime(row.createTime) },
        {
            key: "operate",
            title: t("common.operate"),
            render: (row) => (<div className="row">
          <Button icon="remove" size="small" variant="danger" disabled={row.status < 2 || row.canDelete === false} onClick={() => removeTask(row)}>
            {t("common.delete")}
          </Button>
          {<Button icon="view" size="small" variant="primary" onClick={() => navigate(`/home/task/detail?taskId=${row.id}`)}>{t("home.detail")}</Button>}
        </div>),
        },
    ];
    const job = jobs.find(row => row.id === Number(jobId));
    if (!jobId)
        return <div className="card">
    <h1 className="card__title">{t("task.jobDetail")}</h1><p className="muted">{t("task.noTask")}</p>
    <Select aria-label={t("home.jobName")} style={{ maxWidth: 320 }} value="" placeholder={t("home.jobName")} onChange={event => setSearchParams({ jobId: event.target.value })} options={jobs.map(row => ({ label: row.remark || "#" + row.id, value: String(row.id) }))}/>
  </div>;
    return <div className="stack task-detail-workspace task-detail-workspace--history">
    <div className="task-page-toolbar row row--between">
      <Button icon="back" size="small" onClick={() => navigate("/home")}>{t("design.backJobs")}</Button>
      <strong>{t("task.jobDetail")}</strong>
      <Button icon="refresh" size="small" aria-label={t("common.refresh")} onClick={() => { refreshCurrent(); refreshHistory(); }}/>
    </div>
    <div className="task-status-panel"><div><h1>{job?.remark || t("task.jobDetail")}</h1><p>{job?.srcPath || "--"} → {job?.dstPath || "--"}</p></div>
      <Button icon="play" variant="primary" disabled={!job?.enable || Boolean(current)} onClick={async () => { await jobPut({ id: Number(jobId), pause: null }); refreshCurrent(); refreshHistory(); }}>{t("design.runAgain")}</Button>
    </div>
    {current?.status === 1 ? <section className="stack active-task-overview" aria-label={t("taskFiles.activeExecution")}>
      <div className="row row--between"><div className="row"><h2>{t("taskFiles.activeExecution")}</h2><Tag variant="info">{taskStatus(Number(current.status))}</Tag></div>
        <div className="row"><Button variant="primary" disabled={!current.taskId} onClick={() => navigate("/home/task/detail?taskId=" + current.taskId)}>{t("home.detail")}</Button>
        <Button variant="danger" loading={busy} onClick={abort}>{t("current.abort")}</Button></div>
      </div>
      <TaskRunSummary summary={current} status={Number(current.status)}/>
    </section> : null}
    <div className="card history-panel">
      <div className="panel-heading"><h2>{t("design.executionHistory")}</h2></div>
      <Table columns={historyColumns} data={history} rowKey={row => row.id} empty={t("task.noTask")}/>
      <div className="history-footer">
      <Pagination page={historyPage} pageSize={historyPageSize} total={historyCount} pageSizes={TASK_PAGE_SIZES} onChange={page => { setHistory([]); setHistoryPage(page); }} onPageSizeChange={size => { setHistory([]); setHistoryPageSize(size); saveTaskPageSize(size); setHistoryPage(1); }}/></div>
    </div>
  </div>;
}
