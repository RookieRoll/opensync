import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { jobGetTaskItem } from "@/api/job";
import { t } from "@/i18n";
import { parseSize, parseTime } from "@/utils/utils";
import taskStatus from "@/utils/taskStatus";
import taskItemStatus from "@/utils/taskItemStatus";
import { TASK_CURRENT_PAGE_SIZES, loadTaskCurrentPageSize, saveTaskCurrentPageSize } from "@/utils/jobPagination";
import { Button, Input, Pagination, Progress, Select, Table, Tabs, Tag, type Column } from "@/ui";

interface FileRow {
  id?: number; fileName?: string; srcPath?: string; dstPath?: string; fileSize?: number;
  type: number; isPath?: boolean | number; status: number; progress?: number; createTime?: number;
  failedReason?: string; errMsg?: string;
}
export interface FileTask { id: number; status: number; createTime?: number }
const statusKeys: Record<string, string> = { "": "taskFiles.all", "1": "current.running", "7": "current.fail", "0": "current.wait", "2": "current.success", "-1": "current.other" };
const buckets: Record<string, string> = { "1": "running", "7": "fail", "0": "wait", "2": "success", "-1": "other" };
const fileKey = (row: FileRow) => JSON.stringify([row.srcPath, row.dstPath, row.fileName, row.type]);

export default function TaskFilesPanel({ taskId, tasks, onSelect, onStatus, onSummary }: { taskId: number | null; tasks: FileTask[]; onSelect: (id: number) => void; onStatus: (id: number, status: number) => void; onSummary: (summary: any) => void }) {
  const navigate = useNavigate();
  const [rows, setRows] = useState<FileRow[]>([]);
  const [count, setCount] = useState(0);
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [status, setStatus] = useState("");
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);
  const [size, setSize] = useState(() => loadTaskCurrentPageSize());
  const [expanded, setExpanded] = useState<Set<string | number>>(new Set());
  const [refresh, setRefresh] = useState(0);
  const [active, setActive] = useState(false);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState(false);
  const request = useRef(0);

  useEffect(() => {
    if (query === search.trim()) return;
    const timer = window.setTimeout(() => { setQuery(search.trim()); setPage(1); }, 300);
    return () => window.clearTimeout(timer);
  }, [search, query]);
  useEffect(() => { setPage(1); setExpanded(new Set()); setRows([]); setCount(0); setCounts({}); setActive(false); }, [taskId]);
  useEffect(() => {
    const ticket = ++request.current;
    const controller = new AbortController();
    let timer: number | undefined;
    if (!taskId) { setRows([]); setCount(0); setCounts({}); setActive(false); setLoading(false); setLoadError(false); return; }
    setLoading(true);
    setLoadError(false);
    const load = async () => {
      try {
        const params: Record<string, unknown> = { taskId, files: true, pageNum: page, pageSize: size, search: query };
        if (status !== "") params.status = Number(status);
        const res = await jobGetTaskItem(params, controller.signal);
        if (ticket !== request.current || controller.signal.aborted) return;
        const data = res.data ?? {};
        setLoading(false); setLoadError(false);
        onStatus(taskId, data.status);
        onSummary({ ...data.summary, taskId, status: data.status });
        const lastPage = Math.max(1, Math.ceil((data.count ?? 0) / size));
        if (page > lastPage) { setPage(lastPage); return; }
        setRows(data.dataList ?? []); setCount(data.count ?? 0); setCounts(data.summary?.num ?? {}); setActive(Boolean(data.active));
        if (data.active || data.status < 2) timer = window.setTimeout(load, 1200);
      } catch {
        if (!controller.signal.aborted) { setLoading(false); setLoadError(true); timer = window.setTimeout(load, 3000); }
      }
    };
    void load();
    return () => { controller.abort(); window.clearTimeout(timer); ++request.current; };
  }, [taskId, status, query, page, size, refresh, onStatus, onSummary]);

  const columns: Column<FileRow>[] = [
    { key: "fileName", title: t("design.fileName"), render: row => <span className="task-file-name" title={row.fileName || row.dstPath}>{row.fileName || row.dstPath || "--"}</span> },
    { key: "type", title: t("common.operate"), render: row => t(row.type === 1 ? "taskDetail.delete" : row.type === 2 ? "taskDetail.move" : row.isPath ? "taskDetail.create" : "taskDetail.copy") },
    { key: "fileSize", title: t("design.fileSize"), render: row => row.fileSize == null ? "--" : parseSize(row.fileSize) },
    { key: "status", title: t("task.status"), render: row => <Tag variant={row.status === 2 ? "success" : row.status === 7 ? "danger" : row.status === 1 ? "info" : "warning"}>{taskItemStatus(row.status)}</Tag> },
    { key: "progress", title: t("taskFiles.progress"), render: row => { const percent = row.status === 2 ? 100 : Math.max(0, Math.min(100, Number(row.progress ?? 0))); return <div className={`file-transfer-progress${row.status === 2 ? " is-success" : ""}`}><Progress percent={percent} /><span>{Math.round(percent)}%</span></div>; } },
    { key: "paths", title: t("taskFiles.paths"), render: row => <div className="task-file-paths"><span title={row.srcPath}>{t("taskFiles.source")}: {row.srcPath || "--"}</span><span title={row.dstPath}>{t("taskFiles.target")}: {row.dstPath || "--"}</span></div> },
  ];
  const total = Object.values(counts).reduce((sum, value) => sum + value, 0);
  return <section className="card task-files-panel" id="task-files" aria-labelledby="task-files-title" aria-busy={loading}>
    <div className="row row--between task-files-heading"><div className="row"><h2 className="card__title" id="task-files-title">{t("taskFiles.title")}</h2><span className="small muted">{t(active ? "taskFiles.live" : "taskFiles.recorded")}</span></div><div className="row">
      <Select size="small" aria-label={t("taskFiles.selectTask")} value={taskId ?? ""} options={tasks.map(task => ({ value: task.id, label: `${parseTime(task.createTime) || `#${task.id}`} · ${taskStatus(task.status)}` }))} onChange={event => onSelect(Number(event.target.value))} />
      <Input size="small" aria-label={t("taskFiles.search")} placeholder={t("taskFiles.search")} value={search} onChange={event => setSearch(event.target.value)} />
      <Button icon="refresh" variant="text" size="small" aria-label={t("taskFiles.refresh")} title={t("taskFiles.refresh")} onClick={() => setRefresh(value => value + 1)} />
    </div></div>
    <Tabs label={t("taskFiles.filter")} value={status} onChange={value => { setStatus(value); setPage(1); }} options={["", "1", "0", "2", "7", "-1"].map(value => [value, statusKeys[value]]).map(([value, key]) => ({ value, label: `${t(key)} ${value === "" ? total : counts[buckets[value]] ?? 0}` }))} />
    <div className="task-file-table-region" tabIndex={0} role="region" aria-labelledby="task-files-title">
      <Table columns={columns} data={rows} rowKey={fileKey} empty={t(loading ? "loading" : loadError ? "taskFiles.loadFailed" : taskId ? "taskFiles.empty" : "task.noTask")} expandable={() => true} expandHeader="" expandedKeys={expanded}
        onToggleExpand={key => setExpanded(previous => { const next = new Set(previous); next.has(key) ? next.delete(key) : next.add(key); return next; })}
        expandedRender={row => <dl className="task-file-expanded"><dt>{t("taskDetail.sourcePath")}</dt><dd>{row.srcPath || "--"}</dd><dt>{t("taskDetail.targetPath")}</dt><dd>{row.dstPath || "--"}</dd><dt>{t("common.createdAt")}</dt><dd>{parseTime(row.createTime) || "--"}</dd>{row.failedReason || row.errMsg ? <><dt>{t("common.reason")}</dt><dd className="file-error">{row.failedReason || row.errMsg}</dd></> : null}</dl>} />
    </div>
    <div className="row row--between task-files-footer"><Button variant="text" size="small" disabled={!taskId} onClick={() => navigate(`/home/task/detail?taskId=${taskId}`)}>{t("taskFiles.fullDetails")}</Button><Pagination page={page} pageSize={size} total={count} pageSizes={TASK_CURRENT_PAGE_SIZES} onChange={setPage} onPageSizeChange={value => { setSize(value); saveTaskCurrentPageSize(value); setPage(1); }} /></div>
  </section>;
}
