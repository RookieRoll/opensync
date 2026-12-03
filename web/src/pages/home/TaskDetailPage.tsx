import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";

import { jobGetTaskItem, jobPut } from "@/api/job";
import { TASK_DETAIL_PAGE_SIZES, loadTaskDetailPageSize, saveTaskDetailPageSize } from "@/utils/jobPagination";
import { parseSize, parseTime } from "@/utils/utils";
import taskItemStatus, { taskItemStatusKeys } from "@/utils/taskItemStatus";
import taskStatus from "@/utils/taskStatus";
import { Button, Pagination, Progress, Select, Table, Tag, message, type Column } from "@/ui";
import { t } from "@/i18n";

interface RetryState {
  id?: number;
  status?: number;
  queued?: boolean;
  progress?: number;
  errMsg?: string;
}

interface ItemRow {
  id?: number;
  type?: number;
  isPath?: number;
  srcPath?: string;
  dstPath?: string;
  fileName?: string;
  fileSize?: number;
  progress?: number;
  status?: number;
  createTime?: number;
  failedReason?: string;
  retry?: RetryState;
  [key: string]: unknown;
}

const rowKey = (row: ItemRow) =>
  row.id != null
    ? `id:${row.id}`
    : JSON.stringify([row.createTime, row.type, row.isPath, row.srcPath, row.dstPath, row.fileName]);

export default function TaskDetailPage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const taskId = searchParams.get("taskId");

  const [pageNum, setPageNum] = useState(1);
  const [pageSize, setPageSize] = useState(() => loadTaskDetailPageSize());
  const [status, setStatus] = useState("");
  const [type, setType] = useState("");
  const [rapidUpload, setRapidUpload] = useState<"all" | "1">("all");
  const [rows, setRows] = useState<ItemRow[]>([]);
  const [count, setCount] = useState(0);
  const [loading, setLoading] = useState(false);
  const [expanded, setExpanded] = useState<Set<string | number>>(new Set());
  const [submitting, setSubmitting] = useState<Set<number>>(new Set());
  const [busy, setBusy] = useState(false);
  const requestId = useRef(0);
  const pollTimer = useRef<number | null>(null);
  const abortRef = useRef<AbortController | null>(null);

  const load = useCallback(
    async (background = false) => {
      if (!taskId) return;
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      const ticket = ++requestId.current;
      if (!background) setLoading(true);
      try {
        const query: Record<string, unknown> = { taskId, pageNum, pageSize };
        if (status !== "") query.status = status;
        if (type !== "") query.type = type;
        if (rapidUpload === "1") query.rapidUpload = 1;
        const res = await jobGetTaskItem(query, controller.signal);
        if (ticket !== requestId.current) return;
        const data = (res.data ?? {}) as { dataList: ItemRow[]; count: number };
        const list = (data.dataList ?? []).map((row) => ({ ...row, progress: Math.min(parseInt(String(row.progress ?? 0), 10) || 0, 100) }));
        setRows(list);
        setCount(data.count ?? 0);
        if (list.some((row) => row.retry && (row.retry.status ?? 0) < 2)) {
          pollTimer.current = window.setTimeout(() => void load(true), 1200);
        }
      } catch {
        /* reported globally; aborts are ignored by the client */
      } finally {
        if (ticket === requestId.current) setLoading(false);
      }
    },
    [taskId, pageNum, pageSize, status, type, rapidUpload]
  );

  useEffect(() => {
    void load();
    return () => {
      abortRef.current?.abort();
      if (pollTimer.current) window.clearTimeout(pollTimer.current);
    };
  }, [load]);

  const resetPage = () => setPageNum(1);

  const retryFile = async (row: ItemRow) => {
    if (!taskId || row.id == null || submitting.has(row.id)) return;
    setSubmitting((current) => new Set(current).add(row.id as number));
    try {
      const res = await jobPut({ action: "retryFile", taskId, itemId: row.id });
      setRows((current) =>
        current.map((item) => (item.id === row.id ? { ...item, retry: { id: res.data?.id, status: 0, queued: true } } : item))
      );
    } catch {
      /* reported globally */
    } finally {
      setSubmitting((current) => {
        const next = new Set(current);
        next.delete(row.id as number);
        return next;
      });
      void load(true);
    }
  };

  const retryAll = async () => {
    if (!taskId) return;
    setBusy(true);
    try {
      const res = await jobPut({ action: "retryAll", taskId });
      const added = res.data?.count ?? 0;
      message.success(added ? t("taskDetail.addedRetries", { count: added }) : t("taskDetail.noRetries"));
      void load(true);
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const renderRetry = (row: ItemRow) => {
    if (row.id == null || row.status !== 7 || row.isPath || !row.fileName || ![0, 1, 2].includes(Number(row.type))) return null;
    const retry = row.retry;
    return <div className="file-retry">
      {retry ? <span role="status">{retry.queued ? t("taskDetail.retryQueued") : retry.status === 2 ? t("taskDetail.retrySucceeded") : retry.status === 3 || retry.status === 6 ? t("taskDetail.retryFailed") : t("taskDetail.retryStatus", { status: taskStatus(retry.status ?? 0) })}</span> : null}
      {!retry || (retry.status ?? 0) > 2 ? <Button icon="refresh" size="small" variant="primary" loading={submitting.has(row.id)} onClick={() => retryFile(row)}>{t("retry")}</Button> : null}
    </div>;
  };

  const columns: Column<ItemRow>[] = [
    { key: "fileName", title: t("taskDetail.fileName"), render: row => <>{row.fileName || row.dstPath || "--"} {row.rapidUpload ? <Tag variant="success">{t("taskDetail.instantUpload")}</Tag> : null}</> },
    { key: "fileSize", title: t("taskDetail.fileSize"), render: row => row.fileSize != null ? parseSize(row.fileSize) : "--" },
    { key: "type", title: t("taskDetail.operateType"), render: row => <Tag className="file-operation" variant={Number(row.type) === 0 ? "info" : "warning"}>{Number(row.type) === 0 ? t(row.isPath ? "taskDetail.create" : "taskDetail.copy") : Number(row.type) === 1 ? t("taskDetail.delete") : t("taskDetail.move")}</Tag> },
    { key: "status", title: t("task.status"), render: row => <>
      {row.status === 1 ? <Progress percent={Number(row.progress ?? 0)} label={`${Math.round(Number(row.progress ?? 0))}%`} /> : <span title={String(row.failedReason || row.errMsg || "")}><Tag className="file-status" variant={row.status === 2 ? "success" : row.status === 7 ? "danger" : "info"}>{row.status === 7 ? t("taskDetail.failedReason") : row.status != null ? taskItemStatus(row.status) : "--"}</Tag></span>}
      {renderRetry(row)}
    </> },
  ];

  if (!taskId) {
    return (
      <div className="card">
        <h1 className="card__title">{t("taskDetail.title")}</h1>
        <p className="muted">{t("task.noTask")}</p>
      </div>
    );
  }

  return (
    <div className="stack task-detail-workspace task-detail-workspace--files">
      <div className="card">
        <div className="row row--between">
          <div className="row">
            <Button icon="back" variant="primary" size="small" onClick={() => navigate(-1)}>
              {t("common.back")}
            </Button>
            <Select
              aria-label={t("taskDetail.filterStatus")}
              style={{ width: 160 }}
              value={status}
              placeholder={t("taskDetail.filterStatus")}
              onChange={(event) => {
                setStatus(event.target.value);
                resetPage();
              }}
              options={taskItemStatusKeys.map((key, index) => ({ label: t(key), value: String(index) }))}
            />
            <Select
              aria-label={t("taskDetail.filterType")}
              style={{ width: 150 }}
              value={type}
              placeholder={t("taskDetail.filterType")}
              onChange={(event) => {
                setType(event.target.value);
                resetPage();
              }}
              options={[
                { label: t("taskDetail.copyCreate"), value: "0" },
                { label: t("taskDetail.delete"), value: "1" },
                { label: t("taskDetail.move"), value: "2" },
              ]}
            />
            <Select
              aria-label={t("taskDetail.transferMethod")}
              style={{ width: 150 }}
              value={rapidUpload}
              onChange={(event) => {
                setRapidUpload(event.target.value as "all" | "1");
                resetPage();
              }}
              options={[
                { label: t("taskDetail.allTransfers"), value: "all" },
                { label: t("taskDetail.rapidOnly"), value: "1" },
              ]}
            />
            {status === "7" && !loading && count > 0 ? (
              <Button size="small" variant="primary" loading={busy} onClick={retryAll}>
                {t("taskDetail.retryAll")}
              </Button>
            ) : null}
          </div>
          <strong className="detail-page-title">{t("taskDetail.title")}</strong>
          <div className="row">
            <Button icon="refresh" className="detail-refresh" size="small" aria-label={t("common.refresh")} title={t("common.refresh")} onClick={() => void load()} />
          </div>
        </div>
      </div>

      <div className="card">
        <Table
          columns={columns}
          data={rows}
          rowKey={rowKey}
          empty={t("empty")}
          expandable={() => true}
        expandHeader="--"
          expandedRender={(row) => (
            <div className="file-expanded-details">
              {Number(row.type) !== 1 ? <div className="form-box-item"><div className="form-box-item-label">{t("taskDetail.sourcePath")}</div><div className="form-box-item-value">{row.srcPath || "--"}</div></div> : null}
              <div className="form-box-item"><div className="form-box-item-label">{t("taskDetail.targetPath")}</div><div className="form-box-item-value">{row.dstPath || "--"}</div></div>
              <div className="form-box-item"><div className="form-box-item-label">{t("common.createdAt")}</div><div className="form-box-item-value">{row.createTime ? parseTime(row.createTime) : "--"}</div></div>
              {row.failedReason || row.errMsg ? <div className="file-error ui-form-error">{String(row.failedReason || row.errMsg)}</div> : null}
              {row.retry?.errMsg ? <div className="file-error ui-form-error">{row.retry.errMsg}</div> : null}
            </div>
          )}
          expandedKeys={expanded}
          onToggleExpand={(key) =>
            setExpanded((current) => {
              const next = new Set(current);
              if (next.has(key)) next.delete(key);
              else next.add(key);
              return next;
            })
          }
        />
        <Pagination
          page={pageNum}
          pageSize={pageSize}
          total={count}
          pageSizes={TASK_DETAIL_PAGE_SIZES}
          onChange={setPageNum}
          onPageSizeChange={(size) => {
            setPageSize(size);
            saveTaskDetailPageSize(size);
            setPageNum(1);
          }}
        />
      </div>
    </div>
  );
}
