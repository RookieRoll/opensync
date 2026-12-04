import { useEffect, useRef, useState } from "react";
import { ApiError } from "@/api/client";
import { jobGetTaskItem, jobPut } from "@/api/job";
import { t } from "@/i18n";
import { parseSize, parseTime } from "@/utils/utils";
import taskStatus from "@/utils/taskStatus";
import taskItemStatus, { taskItemStatusKeys } from "@/utils/taskItemStatus";
import { TASK_CURRENT_PAGE_SIZES, loadTaskCurrentPageSize, saveTaskCurrentPageSize } from "@/utils/jobPagination";
import { Button, Input, Pagination, Progress, Select, Table, Tabs, Tag, message, type Column } from "@/ui";
import type { RunSummary } from "./TaskRunSummary";
interface FileRow {
    id?: number;
    fileName?: string;
    srcPath?: string;
    dstPath?: string;
    fileSize?: number;
    type: number;
    isPath?: boolean | number;
    status: number;
    progress?: number;
    createTime?: number;
    rapidUpload?: boolean | number;
    failedReason?: string;
    errMsg?: string;
    retry?: {
        id?: number;
        status?: number;
        queued?: boolean;
        errMsg?: string;
    };
}
export interface FilePage {
    taskId: number;
    status: number;
    active: boolean;
    summary: RunSummary & {
        size?: Record<string, number>;
        runningDoneSize?: number;
        syncDuration?: number;
        rapidUploadBytes?: number;
        scanFinish?: boolean;
        fileRetry?: boolean;
        firstSync?: number | null;
        instantSpeed?: number;
    };
    task?: {
        id: number;
        jobId: number;
        createTime?: number;
        runTime?: number;
        endTime?: number;
        errMsg?: string;
    };
}
const statusKeys: Record<string, string> = { "": "taskFiles.all", "1": "current.running", "7": "current.fail", "0": "current.wait", "2": "current.success", "-1": "current.other" };
const buckets: Record<string, string> = { "1": "running", "7": "fail", "0": "wait", "2": "success", "-1": "other" };
const fileKey = (row: FileRow) => JSON.stringify([row.srcPath, row.dstPath, row.fileName, row.type]);
export default function TaskFilesPanel({ taskId, onUpdate }: {
    taskId: number;
    onUpdate: (data: FilePage | null) => void;
}) {
    const [rows, setRows] = useState<FileRow[]>([]);
    const [count, setCount] = useState(0);
    const [counts, setCounts] = useState<Record<string, number>>({});
    const [status, setStatus] = useState("");
    const [operation, setOperation] = useState("");
    const [rapidUpload, setRapidUpload] = useState("all");
    const [search, setSearch] = useState("");
    const [query, setQuery] = useState("");
    const [page, setPage] = useState(1);
    const [size, setSize] = useState(() => loadTaskCurrentPageSize());
    const [expanded, setExpanded] = useState<Set<string | number>>(new Set());
    const [refresh, setRefresh] = useState(0);
    const [active, setActive] = useState(false);
    const [loading, setLoading] = useState(false);
    const [loadError, setLoadError] = useState<"missing" | "failed" | null>(null);
    const [submitting, setSubmitting] = useState<Set<number>>(new Set());
    const [busy, setBusy] = useState(false);
    const request = useRef(0);
    useEffect(() => {
        if (query === search.trim())
            return;
        const timer = window.setTimeout(() => { setQuery(search.trim()); setPage(1); }, 300);
        return () => window.clearTimeout(timer);
    }, [search, query]);
    useEffect(() => {
        const ticket = ++request.current;
        const controller = new AbortController();
        let timer: number | undefined;
        setLoading(true);
        setLoadError(null);
        const load = async () => {
            try {
                const params: Record<string, unknown> = { taskId, files: true, pageNum: page, pageSize: size, search: query };
                if (status !== "")
                    params.status = Number(status);
                if (operation !== "")
                    params.type = Number(operation);
                if (rapidUpload === "1")
                    params.rapidUpload = 1;
                const res = await jobGetTaskItem(params, controller.signal);
                if (ticket !== request.current || controller.signal.aborted)
                    return;
                const data = res.data ?? {};
                setLoading(false);
                setLoadError(null);
                onUpdate({ ...data, taskId });
                const lastPage = Math.max(1, Math.ceil((data.count ?? 0) / size));
                if (page > lastPage) {
                    setPage(lastPage);
                    return;
                }
                const nextRows = (data.dataList ?? []) as FileRow[];
                setRows(nextRows);
                setCount(data.count ?? 0);
                setCounts(data.summary?.num ?? {});
                setActive(Boolean(data.active));
                if (data.active || data.status < 2 || nextRows.some(row => row.retry && (row.retry.status ?? 0) < 2))
                    timer = window.setTimeout(load, 1200);
            }
            catch (error) {
                if (ticket !== request.current || controller.signal.aborted) return;
                setLoading(false);
                if (error instanceof ApiError && error.code === 404) {
                    setLoadError("missing");
                    setRows([]);
                    setCounts({});
                    setCount(0);
                    setActive(false);
                    onUpdate(null);
                    return;
                }
                setLoadError("failed");
                timer = window.setTimeout(load, 3000);
            }
        };
        void load();
        return () => { controller.abort(); window.clearTimeout(timer); ++request.current; };
    }, [taskId, status, operation, rapidUpload, query, page, size, refresh, onUpdate]);
    const retryFile = async (row: FileRow) => {
        if (row.id == null || submitting.has(row.id))
            return;
        setSubmitting(previous => new Set(previous).add(row.id!));
        try {
            await jobPut({ action: "retryFile", taskId, itemId: row.id });
            setRefresh(value => value + 1);
        }
        catch { /* reported globally */ }
        finally {
            setSubmitting(previous => { const next = new Set(previous); next.delete(row.id!); return next; });
        }
    };
    const retryAll = async () => {
        setBusy(true);
        try {
            const res = await jobPut({ action: "retryAll", taskId });
            const added = res.data?.count ?? 0;
            message.success(added ? t("taskDetail.addedRetries", { count: added }) : t("taskDetail.noRetries"));
            setRefresh(value => value + 1);
        }
        catch { /* reported globally */ }
        finally {
            setBusy(false);
        }
    };
    const columns: Column<FileRow>[] = [
        { key: "fileName", title: t("design.fileName"), render: row => <span className="task-file-name" title={row.fileName || row.dstPath}>{row.fileName || row.dstPath || "--"} {row.rapidUpload ? <Tag variant="success">{t("taskDetail.instantUpload")}</Tag> : null}</span> },
        { key: "type", title: t("common.operate"), render: row => t(row.type === 1 ? "taskDetail.delete" : row.type === 2 ? "taskDetail.move" : row.isPath ? "taskDetail.create" : "taskDetail.copy") },
        { key: "fileSize", title: t("design.fileSize"), render: row => row.fileSize == null ? "--" : parseSize(row.fileSize) },
        { key: "status", title: t("task.status"), render: row => <><Tag variant={row.status === 2 ? "success" : row.status === 7 ? "danger" : row.status === 1 ? "info" : "warning"}>{taskItemStatus(row.status)}</Tag>
      {row.retry ? <span className="file-retry" role="status">{row.retry.queued ? t("taskDetail.retryQueued") : row.retry.status === 2 ? t("taskDetail.retrySucceeded") : row.retry.status === 3 || row.retry.status === 6 ? t("taskDetail.retryFailed") : t("taskDetail.retryStatus", { status: taskStatus(row.retry.status ?? 0) })}</span> : null}
      {!active && row.id != null && row.status === 7 && !row.isPath && row.fileName && (!row.retry || (row.retry.status ?? 0) > 2) ? <Button icon="refresh" size="small" variant="text" loading={submitting.has(row.id)} onClick={() => void retryFile(row)}>{t("retry")}</Button> : null}
    </> },
        { key: "progress", title: t("taskFiles.progress"), render: row => { const percent = row.status === 2 ? 100 : Math.max(0, Math.min(100, Number(row.progress ?? 0))); return <div className={"file-transfer-progress" + (row.status === 2 ? " is-success" : "")}><Progress ariaLabel={t("taskFiles.progress") + ": " + (row.fileName || row.dstPath || "--")} percent={percent}/><span>{Math.round(percent)}%</span></div>; } },
        { key: "paths", title: t("taskFiles.paths"), render: row => <div className="task-file-paths"><span title={row.srcPath}>{t("taskFiles.source")}: {row.srcPath || "--"}</span><span title={row.dstPath}>{t("taskFiles.target")}: {row.dstPath || "--"}</span></div> },
    ];
    const total = Object.values(counts).reduce((sum, value) => sum + value, 0);
    return <section className="card task-files-panel" id="task-files" aria-labelledby="task-files-title" aria-busy={loading}>
    <div className="row row--between task-files-heading"><div className="row"><h2 className="card__title" id="task-files-title">{t("taskFiles.title")}</h2><span className="small muted">{t(active ? "taskFiles.live" : "taskFiles.recorded")}</span></div><div className="row">
      <Input size="small" aria-label={t("taskFiles.search")} placeholder={t("taskFiles.search")} value={search} onChange={event => setSearch(event.target.value)}/>
      <Button icon="refresh" variant="text" size="small" aria-label={t("taskFiles.refresh")} title={t("taskFiles.refresh")} onClick={() => setRefresh(value => value + 1)}/>
    </div></div>
    <Tabs label={t("taskFiles.filter")} value={status} onChange={value => { setStatus(value); setPage(1); }} options={["", "1", "0", "2", "7", "-1"].map(value => ({ value, label: t(statusKeys[value]) + " " + (value === "" ? total : counts[buckets[value]] ?? 0) }))}/>
    <div className="row task-file-filters">
      <Select size="small" aria-label={t("taskDetail.filterStatus")} value={status} placeholder={t("taskDetail.filterStatus")} onChange={event => { setStatus(event.target.value); setPage(1); }} options={taskItemStatusKeys.map((key, index) => ({ label: t(key), value: String(index) }))}/>
      <Select size="small" aria-label={t("taskDetail.filterType")} value={operation} placeholder={t("taskDetail.filterType")} onChange={event => { setOperation(event.target.value); setPage(1); }} options={[{ label: t("taskDetail.copyCreate"), value: "0" }, { label: t("taskDetail.delete"), value: "1" }, { label: t("taskDetail.move"), value: "2" }]}/>
      <Select size="small" aria-label={t("taskDetail.transferMethod")} value={rapidUpload} onChange={event => { setRapidUpload(event.target.value); setPage(1); }} options={[{ label: t("taskDetail.allTransfers"), value: "all" }, { label: t("taskDetail.rapidOnly"), value: "1" }]}/>
      {!active && counts.fail > 0 ? <Button size="small" loading={busy} onClick={() => void retryAll()}>{t("taskDetail.retryAll")}</Button> : null}
    </div>
    <div className="task-file-table-region" tabIndex={0} role="region" aria-labelledby="task-files-title">
      <Table columns={columns} data={rows} rowKey={fileKey} empty={t(loading ? "loading" : loadError === "missing" ? "taskFiles.notFound" : loadError === "failed" ? "taskFiles.loadFailed" : "taskFiles.empty")} expandable={() => true} expandHeader="" expandedKeys={expanded} onToggleExpand={key => setExpanded(previous => { const next = new Set(previous); next.has(key) ? next.delete(key) : next.add(key); return next; })} expandedRender={row => <dl className="task-file-expanded"><dt>{t("taskDetail.sourcePath")}</dt><dd>{row.srcPath || "--"}</dd><dt>{t("taskDetail.targetPath")}</dt><dd>{row.dstPath || "--"}</dd><dt>{t("common.createdAt")}</dt><dd>{parseTime(row.createTime) || "--"}</dd>{row.failedReason || row.errMsg ? <><dt>{t("taskFiles.originalFailure")}</dt><dd className="file-error">{row.failedReason || row.errMsg}</dd></> : null}
        {row.retry?.errMsg ? <><dt>{t("taskFiles.retryFailure")}</dt><dd className="file-error">{row.retry.errMsg}</dd></> : null}</dl>}/>
    </div>
    <div className="row row--between task-files-footer"><Pagination page={page} pageSize={size} total={count} pageSizes={TASK_CURRENT_PAGE_SIZES} onChange={setPage} onPageSizeChange={value => { setSize(value); saveTaskCurrentPageSize(value); setPage(1); }}/></div>
  </section>;
}
