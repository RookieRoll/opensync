import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";

import { getJobGroups, jobDelete, jobGetJob, jobPost, jobPut, openListGet, updateJobGroup } from "@/api/job";
import { FileSizeRange, validateFileSizeRange } from "@/components/FileSizeRange";
import { JobGroupsDialog, type JobGroup } from "@/components/JobGroupsDialog";
import { JobLastRun, type LastTask } from "@/components/JobLastRun";
import { JobLinksDialog } from "@/components/JobLinksDialog";
import { PathPicker } from "@/components/PathPicker";
import {
  JOB_GROUP_ALL,
  JOB_GROUP_UNGROUPED,
  buildJobGroupQuery,
  defaultGroupIdForNewJob,
  loadSelectedJobGroup,
  reconcileSelectedJobGroup,
  saveSelectedJobGroup,
} from "@/utils/jobGroupFilter";
import { JOB_PAGE_SIZES, loadJobPageSize, saveJobPageSize } from "@/utils/jobPagination";
import { parseSize, parseTime } from "@/utils/utils";
import { Button, Dialog, Form, FormItem, Icon, Input, Pagination, Select, Switch, Table, Tabs, Tag, confirm, focusFirstInvalid, message, type Column } from "@/ui";
import { t } from "@/i18n";

export interface OpenListEngine {
  id: number;
  engineType?: string;
  displayName?: string;
  remark?: string;
  url?: string;
  userName?: string;
}

export interface Job {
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
  lastTask?: LastTask | null;
  [key: string]: unknown;
}

const CRON_FIELDS = [
  { key: "year", place: "2024" },
  { key: "month", place: "1-12" },
  { key: "day", place: "1-31" },
  { key: "week", place: "1-53" },
  { key: "day_of_week", place: "0-6 or mon,tue,wed,thu,fri,sat,sun" },
  { key: "hour", place: "0-23" },
  { key: "minute", place: "0-59" },
  { key: "second", place: "0-59" },
  { key: "start_date", place: "2000-01-01" },
  { key: "end_date", place: "2040-12-31" },
];

interface EditJob extends Job {
  exclude: string;
  excludeList: string[];
  dstPathList: string[];
}

const NEW_JOB: EditJob = {
  id: 0,
  enable: 1,
  remark: "",
  srcPath: "",
  dstPath: "",
  openlistId: null as unknown as number,
  useCacheT: 1,
  scanIntervalT: 1,
  useCacheS: 0,
  scanIntervalS: 0,
  method: 0,
  sourceMode: 0,
  interval: 1440,
  isCron: 0,
  exclude: "",
  excludeList: [],
  dstPathList: [],
  minFileSize: null,
  maxFileSize: null,
  groupId: null,
};

const FIELD_IDS: Record<string, string> = {
  jobRemark: "job-remark",
  openlistId: "job-engine",
  srcPath: "job-src-path",
  dstPath: "job-dst-path",
  scanIntervalT: "job-scan-target",
  scanIntervalS: "job-scan-source",
};

export default function JobListPage() {
  const navigate = useNavigate();
  const [jobs, setJobs] = useState<Job[]>([]);
  const [count, setCount] = useState(0);
  const [statusFilter, setStatusFilter] = useState("all");
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [statusCounts, setStatusCounts] = useState({ all: 0, enabled: 0, disabled: 0 });
  useEffect(() => {
    if (query === search.trim()) return;
    const timer = window.setTimeout(() => { setQuery(search.trim()); setPageNum(1); }, 300);
    return () => window.clearTimeout(timer);
  }, [search, query]);
  const [pageNum, setPageNum] = useState(1);
  const [pageSize, setPageSize] = useState(() => loadJobPageSize());
  const [groups, setGroups] = useState<JobGroup[]>([]);
  const [summary, setSummary] = useState({ totalCount: 0, ungroupedCount: 0 });
  const [selectedGroup, setSelectedGroup] = useState(() => loadSelectedJobGroup());
  const [autoRefresh, setAutoRefresh] = useState(false);
  const [expanded, setExpanded] = useState<Set<number>>(new Set());
  const [engines, setEngines] = useState<OpenListEngine[]>([]);
  useEffect(() => {
    openListGet().then(res => setEngines((res.data as OpenListEngine[]) ?? [])).catch(() => undefined);
  }, []);
  const [editor, setEditor] = useState<EditJob | null>(null);
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const [excludeInput, setExcludeInput] = useState("");
  const [saving, setSaving] = useState(false);
  const [busy, setBusy] = useState(false);
  const [pathTarget, setPathTarget] = useState<null | "src" | "dst">(null);
  const [groupsOpen, setGroupsOpen] = useState(false);
  const [linksOpen, setLinksOpen] = useState(false);
  const [helpTopic, setHelpTopic] = useState<"cron" | "exclude" | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const listRequest = useRef(0);
  const advancedFields = useRef<HTMLDetailsElement>(null);
  const targetRemoveButtons = useRef(new Map<string, HTMLButtonElement>());
  const targetPickerButton = useRef<HTMLButtonElement>(null);

  const groupName = useMemo(() => {
    if (selectedGroup === JOB_GROUP_UNGROUPED) return t("jobGroups.ungrouped");
    if (typeof selectedGroup === "number") return groups.find((group) => group.id === selectedGroup)?.name ?? "";
    return "";
  }, [selectedGroup, groups]);

  const loadGroups = useCallback(async () => {
    try {
      const res = await getJobGroups({ includeJobs: true });
      const nextGroups = (res.data?.groups as JobGroup[]) ?? [];
      setGroups(nextGroups);
      setSummary({ totalCount: res.data?.totalCount ?? 0, ungroupedCount: res.data?.ungroupedCount ?? 0 });
      const reconciled = reconcileSelectedJobGroup(selectedGroup, nextGroups);
      if (reconciled !== selectedGroup) {
        setSelectedGroup(reconciled);
        saveSelectedJobGroup(reconciled);
        setPageNum(1);
      }
    } catch {
      /* reported globally */
    }
  }, [selectedGroup]);

  const loadJobs = useCallback(
    async (options: { signal?: AbortSignal } = {}) => {
      const request = ++listRequest.current;
      const params = { pageNum, pageSize, overview: 1, search: query, ...(statusFilter === "all" ? {} : { enable: statusFilter === "enabled" ? 1 : 0 }), ...buildJobGroupQuery(selectedGroup) };
      const res = await jobGetJob(params, options.signal);
      if (options.signal?.aborted || request !== listRequest.current) return;
      const data = res.data as { dataList: Job[]; count: number; stats?: typeof statusCounts };
      const rows = data?.dataList ?? [];
      if (pageNum > 1 && rows.length === 0 && (data?.count ?? 0) > 0) {
        setPageNum(Math.max(1, Math.ceil(data.count / pageSize)));
        return;
      }
      setJobs(rows);
      setCount(data?.count ?? 0);
      if (data?.stats) setStatusCounts(data.stats);
      setExpanded((current) => {
        const ids = new Set(rows.map((row) => row.id));
        return new Set([...current].filter((id) => ids.has(id)));
      });
    },
    [pageNum, pageSize, selectedGroup, statusFilter, query]
  );

  useEffect(() => {
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    loadJobs({ signal: controller.signal }).catch(() => undefined);
    return () => controller.abort();
  }, [loadJobs]);

  useEffect(() => {
    void loadGroups();
  }, [loadGroups]);

  useEffect(() => {
    if (!autoRefresh) return;
    const controller = new AbortController();
    const interval = 5273;
    let timer: number;
    const tick = async () => {
      try {
        await loadJobs({ signal: controller.signal });
      } catch {
        // Request errors are surfaced by the API client.
      } finally {
        if (!controller.signal.aborted) timer = window.setTimeout(tick, interval);
      }
    };
    timer = window.setTimeout(tick, interval);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [autoRefresh, loadJobs]);

  const refreshAll = async () => {
    await loadGroups();
    try {
      await loadJobs();
    } catch {
      /* reported globally */
    }
  };

  const ensureEngines = async () => {
    if (engines.length) return;
    try {
      const res = await openListGet();
      setEngines((res.data as OpenListEngine[]) ?? []);
    } catch {
      /* reported globally */
    }
  };

  const changeGroup = (value: string | number) => {
    const normalized = value === JOB_GROUP_UNGROUPED ? JOB_GROUP_UNGROUPED : value === JOB_GROUP_ALL ? JOB_GROUP_ALL : Number(value);
    if (normalized === selectedGroup) return;
    setSelectedGroup(normalized as number | string);
    saveSelectedJobGroup(normalized as any);
    setPageNum(1);
  };

  const runAll = async () => {
    const text = selectedGroup === JOB_GROUP_ALL ? t("home.runAllConfirm") : t("jobGroups.runGroupConfirm", { name: groupName });
    if (!(await confirm({ title: t("common.tips"), message: text, confirmText: t("common.confirm"), cancelText: t("common.cancel") }))) return;
    setBusy(true);
    try {
      const res = await jobPut({ ...buildJobGroupQuery(selectedGroup), pause: null });
      message.success(res.msg);
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const toggleAll = async (enabled: boolean) => {
    const text =
      selectedGroup === JOB_GROUP_ALL
        ? enabled
          ? t("home.enableAllConfirm")
          : t("home.disableAllConfirm")
        : enabled
          ? t("jobGroups.enableGroupConfirm", { name: groupName })
          : t("jobGroups.disableGroupConfirm", { name: groupName });
    if (!(await confirm({ title: t("common.tips"), message: text, confirmText: t("common.confirm"), cancelText: t("common.cancel") }))) return;
    setBusy(true);
    try {
      const res = await jobPut({ ...buildJobGroupQuery(selectedGroup), pause: !enabled });
      message.success(res.msg);
      await loadJobs();
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const putJob = async (row: Job, pause: boolean | null = null) => {
    if (row.enable !== 1 && pause !== false) {
      message.error(t("home.disabledRunTip"));
      return;
    }
    setBusy(true);
    try {
      const res = await jobPut({ id: row.id, pause });
      message.success(res.msg);
      if (pause === null) {
        navigate(`/home/task?jobId=${row.id}`);
      } else {
        await loadJobs();
      }
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const removeJob = async (row: Job) => {
    const ok = await confirm({
      title: t("common.tips"),
      message: t("home.deleteJobConfirm"),
      danger: true,
      confirmText: t("common.delete"),
      cancelText: t("common.cancel"),
    });
    if (!ok) return;
    try {
      const res = await jobDelete({ id: row.id });
      message.success(res.msg);
      await refreshAll();
    } catch {
      /* reported globally */
    }
  };

  const openCreate = async () => {
    await ensureEngines();
    const draft: EditJob = {
      ...NEW_JOB,
      groupId: defaultGroupIdForNewJob(selectedGroup),
    };
    CRON_FIELDS.forEach((field) => {
      draft[field.key] = null;
    });
    setErrors({});
    setExcludeInput("");
    setEditor(draft);
  };

  const openEdit = async (row: Job) => {
    await ensureEngines();
    setErrors({});
    setExcludeInput("");
    setEditor({
      ...row,
      dstPathList: String(row.dstPath ?? "").split(":").filter(Boolean),
      excludeList: row.exclude ? String(row.exclude).split(":") : [],
    });
  };

  const submit = async () => {
    if (!editor) return;
    const next: Record<string, string | undefined> = {};
    if (!editor.srcPath) next.srcPath = t("home.requiredSource");
    if (!editor.dstPathList.length) next.dstPath = t("home.requiredTarget");
    if (!editor.openlistId) next.openlistId = t("home.requiredEngine");
    for (const field of ["scanIntervalT", "scanIntervalS"] as const) {
      const raw = editor[field];
      if (raw === null || raw === undefined || !/^(0|[1-9]\d*)$/.test(String(raw))) {
        next[field] = t("home.nonNegativeInt");
      }
    }
    const sizeError = validateFileSizeRange(editor.minFileSize, editor.maxFileSize);
    if (sizeError) next.fileSize = sizeError;
    if (editor.isCron === 0 && (editor.interval === null || editor.interval === undefined)) {
      next.interval = t("home.intervalRequired");
    }
    if (editor.isCron === 1 && !CRON_FIELDS.some((field) => editor[field.key] != null && editor[field.key] !== "")) {
      next.cron = t("home.cronRequired");
    }
    setErrors(next);
    if (Object.keys(next).length) {
      if ((next.scanIntervalT || next.scanIntervalS || next.fileSize) && advancedFields.current) advancedFields.current.open = true;
      focusFirstInvalid({ ...FIELD_IDS, interval: "job-interval" }, next);
      return;
    }
    const payload: Record<string, unknown> = { ...editor };
    for (const key of Object.keys(payload)) {
      if (payload[key] === "") payload[key] = null;
    }
    payload.dstPath = editor.dstPathList.join(":");
    payload.exclude = editor.excludeList.join(":");
    payload.sourceMode = Number(editor.sourceMode) === 1 ? 1 : 0;
    delete payload.dstPathList;
    delete payload.excludeList;
    delete payload.groupName;
    if (!editor.id) delete payload.id;
    setSaving(true);
    try {
      const res = await jobPost(payload);
      message.success(res.msg);
      setEditor(null);
      await refreshAll();
    } catch {
      /* reported globally */
    } finally {
      setSaving(false);
    }
  };

  const engineLabel = (engine: OpenListEngine) => {
    if (engine.engineType === "taosync") return engine.displayName || "opensync";
    return engine.remark || engine.userName || engine.displayName || engine.url || t("engine.openlist");
  };

  const methodText = (value: number) =>
    value === 0 ? t("home.onlyAdd") : value === 1 ? t("home.fullSync") : t("home.moveMode");
  const cronText = (value: number) => (value === 0 ? t("home.intervalCall") : value === 1 ? t("home.cronCall") : t("home.manualOnly"));
  const sizeText = (job: Job) => {
    const min = job.minFileSize ?? null;
    const max = job.maxFileSize ?? null;
    if (min !== null && max !== null) return t("home.fileSizeBetween", { min: parseSize(min), max: parseSize(max) });
    if (min !== null) return t("home.fileSizeAtLeast", { size: parseSize(min) });
    if (max !== null) return t("home.fileSizeAtMost", { size: parseSize(max) });
    return t("home.noLimit");
  };

  const columns: Column<Job>[] = [
    {
      key: "remark",
      title: t("design.nameSchedule"),
      render: (row) => (
        <div>
          <div className="job-title">{row.remark || `#${row.id}`}</div>
          <div className="job-schedule"><Icon name={Number(row.isCron) === 2 ? "pointer" : "clock"} />{Number(row.isCron) === 2 ? t("home.manualOnly") : Number(row.isCron) === 1 ? t("home.cronCall") : t("design.everyMinutes", { count: row.interval })}</div>
          {row.groupName ? <div className="small muted">{row.groupName}</div> : null}
        </div>
      ),
    },
    {
      key: "enable",
      title: t("home.status"),
      render: (row) => (
        <Tag variant={row.enable ? "success" : "info"}>{row.enable ? t("common.enabled") : t("common.disabled")}</Tag>
      ),
    },
    { key: "srcPath", title: t("home.sourcePath"), render: (row) => <div className="job-path job-path--source">{row.srcPath}</div> },
    {
      key: "dstPath",
      title: t("home.targetPath"),
      render: (row) => (
        <div className="job-path job-path--target">
          {String(row.dstPath ?? "")
            .split(":")
            .filter(Boolean)
            .map((path) => (
              <div key={path}>{path}</div>
            ))}
        </div>
      ),
    },
    {
      key: "operate",
      title: t("common.operate"),
      render: (row) => (
        <div className="row">
          <Button icon="play" size="small" variant="primary" disabled={busy || !row.enable} onClick={() => putJob(row)}>
            {t("design.execute")}
          </Button>
          <Button variant="text" size="small" onClick={() => navigate(`/home/task?jobId=${row.id}`)}>
            {t("home.detail")}
          </Button>
          <Button variant="text" size="small" onClick={() => openEdit(row)}>{t("common.edit")}</Button>

        </div>
      ),
    },
  ];

  const allExpanded = jobs.length > 0 && jobs.every(job => expanded.has(job.id));
  const assignGroup = async (row: Job, value: string) => {
    setBusy(true);
    try {
      await updateJobGroup({ action: "assignJobs", groupId: value === "" ? null : Number(value), jobIds: [row.id] });
      await refreshAll();
    } catch { /* reported globally */ }
    finally { setBusy(false); }
  };

  const expandRow = (row: Job) => (
    <div className="job-expanded-details">
      <div className="job-expanded-meta">
      <Detail label={t("home.engine")} value={engineLabel(engines.find(engine => engine.id === row.openlistId) ?? { id: row.openlistId })} />
      <Detail label={t("home.methodView")} value={methodText(Number(row.method))} />
      <Detail label={t("home.targetScan")} value={`${Number(row.useCacheT) ? t("home.useCache") : t("home.noCache")}，${t("home.operateInterval", { seconds: row.scanIntervalT })}`} />
      <Detail label={t("home.sourceScan")} value={`${Number(row.useCacheS) ? t("home.useCache") : t("home.noCache")}，${t("home.operateInterval", { seconds: row.scanIntervalS })}`} />
      <Detail label={t("home.lastRun")} value={<JobLastRun task={row.lastTask} />} />
      <Detail label={t("design.fileStatistics")} value={row.lastTask ? `${t("taskDetail.mobileItemCount", { count: row.lastTask.allNum ?? 0 })} · ${parseSize(row.lastTask.successFileSize ?? 0)}` : "--"} />
      <Detail label={t("design.fileRules")} value={`${sizeText(row)} / ${row.exclude || t("design.noRules")}`} />
      <Detail label={t("design.scheduleActions")} value={<div className="job-expanded-actions" title={Number(row.isCron) === 1 ? CRON_FIELDS.map(field => `${field.key}: ${row[field.key] || "-"}`).join("\n") : `${cronText(Number(row.isCron))} ${row.interval ?? ""}`}>
        {Number(row.isCron) !== 2 ? <Button size="small" variant={row.enable ? "warning" : "success"} disabled={busy} onClick={() => putJob(row, row.enable === 1)}>{row.enable ? t("common.disabled") : t("common.enabled")}</Button> : null}
        {Number(row.isCron) === 2 ? <span className="muted">{t("design.manualScheduleHint")}</span> : null}
      </div>} />
      </div>
      <div className="job-expanded-footer" title={`${t("home.jobId")}: ${row.id}`}>
        <span>{t("common.createdAt")} {row.createTime ? parseTime(row.createTime as number) : "--"} ·</span>
        {groups.length ? <Select size="small" aria-label={t("home.jobGroup")} style={{ width: 168 }} value={row.groupId ?? ""} placeholder={t("jobGroups.ungrouped")} options={groups.map(group => ({ label: group.name, value: group.id }))} disabled={busy} onChange={event => void assignGroup(row, event.target.value)} /> : <span>{t("jobGroups.ungrouped")}</span>}
        <Button size="small" variant="text" disabled={busy} onClick={() => removeJob(row)}>{t("design.deleteJob")}</Button>
      </div>
    </div>
  );

  return (
    <div className="stack jobs-workspace">
      <div className="jobs-workspace__toolbar">
        <div className="row jobs-toolbar-actions">
          <Button icon="plus" variant="primary" size="small" onClick={openCreate}>{t("home.newJob")}</Button>
          <Button icon="play" size="small" disabled={busy} onClick={runAll}>{t("home.runAll")}</Button>
          <span className="toolbar-divider" aria-hidden="true" />
          <Button size="small" disabled={busy} onClick={() => toggleAll(true)}>{t("home.enableAll")}</Button>
          <Button size="small" disabled={busy} onClick={() => toggleAll(false)}>{t("home.disableAll")}</Button>
          <span className="toolbar-divider" aria-hidden="true" />
          <Button icon="link" size="small" onClick={() => setLinksOpen(true)}>{t("jobLinks.title")}</Button>
          <Button icon="folder" size="small" onClick={() => setGroupsOpen(true)}>{t("jobGroups.title")}</Button>
        </div>
        <div className="row jobs-toolbar-refresh">
          <label className="row" htmlFor="jobs-auto-refresh">{t("home.autoRefresh")}
            <Switch id="jobs-auto-refresh" label={t("home.autoRefresh")} checked={autoRefresh} onChange={setAutoRefresh} />
          </label>
          <Button icon="refresh" variant="text" size="small" aria-label={t("common.refresh")} title={t("common.refresh")} onClick={refreshAll} />
        </div>
      </div>
      <section className="jobs-list-panel">
      <div className="jobs-list-heading">
        <Tabs label={t("design.jobStatusFilter")} value={statusFilter} onChange={value => { setStatusFilter(value); setPageNum(1); }} options={["all", "enabled", "disabled"].map(value => ({ value, label: `${t(`design.${value}Jobs`)} ${statusCounts[value as keyof typeof statusCounts]}` }))} />
        <Input aria-label={t("design.searchJobs")} placeholder={t("design.searchJobs")} value={search} onChange={event => setSearch(event.target.value)} />
      </div>
      {groups.length > 0 || selectedGroup !== JOB_GROUP_ALL ? (
        <div className="job-group-bar" role="tablist" aria-label={t("jobGroups.title")} onKeyDown={event => {
          if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
          const tabs = [...event.currentTarget.querySelectorAll<HTMLButtonElement>("[role=tab]")];
          const current = tabs.indexOf(document.activeElement as HTMLButtonElement);
          const index = event.key === "Home" ? 0 : event.key === "End" ? tabs.length - 1 : (current + (event.key === "ArrowRight" ? 1 : -1) + tabs.length) % tabs.length;
          event.preventDefault(); tabs[index]?.focus(); tabs[index]?.click();
        }}>
          {[
            { label: t("jobGroups.all"), count: summary.totalCount, value: JOB_GROUP_ALL },
            ...groups.map(group => ({ label: group.name, count: group.jobCount ?? 0, value: String(group.id) })),
            { label: t("jobGroups.ungrouped"), count: summary.ungroupedCount, value: JOB_GROUP_UNGROUPED },
          ].map(group => {
            return <button key={group.value} type="button" role="tab" aria-selected={String(selectedGroup) === String(group.value)} tabIndex={String(selectedGroup) === String(group.value) ? 0 : -1} className={`group-pill${String(selectedGroup) === String(group.value) ? " is-active" : ""}`} onClick={() => changeGroup(group.value)}><span className="group-pill-name">{group.label}</span><span className="group-pill-count">{group.count}</span></button>;
          })}
          <Button icon="plus" size="small" className="group-add-btn" aria-label={t("jobGroups.create")} onClick={() => setGroupsOpen(true)} />
        </div>
      ) : null}

      <Table
        columns={columns}
        data={jobs}
        rowKey={(row) => row.id}
        empty={t("common.noData")}
        expandable={() => true}
        expandHeader={<Button icon="expandRows" className={allExpanded ? "ui-expand-all is-expanded" : "ui-expand-all"} variant="text" size="small" disabled={!jobs.length} aria-pressed={allExpanded} aria-label={allExpanded ? t("home.collapseAll") : t("home.expandAll")} title={allExpanded ? t("home.collapseAll") : t("home.expandAll")} onClick={() => setExpanded(allExpanded ? new Set() : new Set(jobs.map(job => job.id)))} />}
        expandedRender={expandRow}
        expandedKeys={expanded}
        onToggleExpand={(key) =>
          setExpanded((current) => {
            const next = new Set(current);
            if (next.has(key as number)) next.delete(key as number);
            else next.add(key as number);
            return next;
          })
        }
      />

      <Pagination
        page={pageNum}
        pageSize={pageSize}
        total={count}
        pageSizes={JOB_PAGE_SIZES}
        onChange={(next) => setPageNum(next)}
        onPageSizeChange={(size) => {
          setPageSize(size);
          saveJobPageSize(size);
          setPageNum(1);
        }}
      />
      </section>

      <Dialog
        open={editor !== null}
        className="job-editor-dialog"
        title={editor?.id ? t("home.editJob") : t("home.newJob")}
        onClose={() => setEditor(null)}
        size="lg"
        footer={
          <>
            <Button onClick={() => setEditor(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={saving} onClick={submit}>
              {t("design.saveJob")}
            </Button>
          </>
        }
      >
        {editor ? (
          <Form>
            <FormItem label={t("home.jobRemark")} htmlFor={FIELD_IDS.jobRemark}>
              <Input
                id={FIELD_IDS.jobRemark}
                value={editor.remark ?? ""}
                placeholder={t("home.jobRemarkPlaceholder")}
                onChange={(event) => setEditor({ ...editor, remark: event.target.value })}
              />
            </FormItem>
            <FormItem label={t("home.engine")} htmlFor={FIELD_IDS.openlistId} required error={errors.openlistId}>
              <Select
                id={FIELD_IDS.openlistId}
                value={editor.openlistId ?? ""}
                placeholder={t("home.selectEngineFirst")}
                onChange={(event) => {
                  setEditor({ ...editor, openlistId: Number(event.target.value), srcPath: "", dstPathList: [] });
                }}
                options={engines.map((engine) => ({ label: engineLabel(engine), value: engine.id }))}
              />
            </FormItem>
            <FormItem className="form-span-2" label={t("home.srcPath")} htmlFor={FIELD_IDS.srcPath} required error={errors.srcPath}>
              {!editor.openlistId ? <Input id={FIELD_IDS.srcPath} disabled placeholder={t("home.selectEngineFirst")} /> : <div className="job-directory-value">
                <Input id={FIELD_IDS.srcPath} readOnly value={editor.srcPath} placeholder={t("home.selectDir")} />
                <Button icon="folder" size="small" aria-label={t(editor.srcPath ? "home.changeDir" : "home.selectDir")} onClick={() => setPathTarget("src")} />
              </div>}
            </FormItem>
            <FormItem className="form-span-2" label={t("home.dstPath")} htmlFor={FIELD_IDS.dstPath} required error={errors.dstPath}>
              {!editor.openlistId ? <Input id={FIELD_IDS.dstPath} disabled placeholder={t("home.selectEngineFirst")} /> : <div className="stack">
                {editor.dstPathList.map((path, index) => (
                  <div className="job-directory-value" key={path}>
                    <Input id={index === 0 ? FIELD_IDS.dstPath : undefined} aria-label={t("home.dstPath")} readOnly value={path} title={path} />
                    <Button
                      ref={button => {
                        if (button) targetRemoveButtons.current.set(path, button);
                        else targetRemoveButtons.current.delete(path);
                      }}
                      icon="remove"
                      variant="danger"
                      size="small"
                      title={t("common.delete")}
                      aria-label={t("home.deleteDir", { path })}
                      onClick={() => {
                        const adjacent = editor.dstPathList[index + 1] ?? editor.dstPathList[index - 1];
                        const nextFocus = targetRemoveButtons.current.get(adjacent) ?? targetPickerButton.current;
                        nextFocus?.focus({ preventScroll: true });
                        setEditor({ ...editor, dstPathList: editor.dstPathList.filter(item => item !== path) });
                      }}
                    />
                  </div>
                ))}
                <div className="job-directory-value">
                  {!editor.dstPathList.length ? <Input id={FIELD_IDS.dstPath} readOnly placeholder={t("home.selectDir")} /> : null}
                  <Button ref={targetPickerButton} icon={editor.dstPathList.length ? "plus" : "folder"} size="small" aria-label={editor.dstPathList.length ? undefined : t("home.selectDir")} onClick={() => setPathTarget("dst")}>
                    {editor.dstPathList.length > 0 ? t("home.addDir") : null}
                  </Button>
                </div>
              </div>}
            </FormItem>
            <div className="job-form-section form-span-2">{t("design.syncSchedule")}</div>
            <FormItem label={t("home.method")}>
              <Select
                value={editor.method}
                onChange={(event) => setEditor({ ...editor, method: Number(event.target.value) })}
                options={[
                  { label: t("home.onlyAdd"), value: 0 },
                  { label: t("home.fullSync"), value: 1 },
                  { label: t("home.moveMode"), value: 2 },
                ]}
              />
            </FormItem>
            <FormItem label={t("home.callType")}>
                <Select
                  aria-label={t("home.callType")}
                  value={String(editor.isCron)}
                  onChange={event => setEditor({ ...editor, isCron: Number(event.target.value) })}
                  options={[
                    { label: t("home.intervalCall"), value: "0" },
                    { label: t("home.cronCall"), value: "1" },
                    { label: t("home.manualOnly"), value: "2" },
                  ]}
                />
            </FormItem>
            {editor.isCron === 0 ? (
              <FormItem label={t("home.syncInterval")} htmlFor="job-interval" error={errors.interval}>
                  <div className="input-with-unit">
                    <Input
                      id="job-interval"
                      type="number"
                      min={1}
                      value={editor.interval ?? ""}
                      invalid={Boolean(errors.interval)}
                      onChange={(event) => setEditor({ ...editor, interval: event.target.value === "" ? null : Number(event.target.value) })}
                    />
                    <span>{t("time.minute")}</span>
                  </div>
              </FormItem>
            ) : null}
            {editor.isCron === 0 ? <p className="job-form-tip form-span-2">{t("home.intervalTip")}</p> : null}
            {editor.isCron === 1 ? (
              <>
                <FormItem label={t("common.tips")} error={errors.cron}>
                  <Button variant="text" size="small" onClick={() => setHelpTopic("cron")}>{t("home.cronGuide")}</Button>
                </FormItem>
                {CRON_FIELDS.map((field) => (
                      <FormItem key={field.key} label={field.key} htmlFor={`job-cron-${field.key}`}>
                        <Input
                          id={`job-cron-${field.key}`}
                          placeholder={field.place}
                          value={(editor[field.key] as string) ?? ""}
                          onChange={(event) => setEditor({ ...editor, [field.key]: event.target.value })}
                        />
                      </FormItem>
                ))}
              </>
            ) : null}
            <FormItem label={t("home.targetCache")}>
              <Select aria-label={t("home.targetCache")} value={editor.useCacheT} onChange={event => setEditor({ ...editor, useCacheT: Number(event.target.value) })} options={[{ label: t("home.cacheEnabled"), value: 1 }, { label: t("home.cacheDisabled"), value: 0 }]} />
            </FormItem>
            <FormItem label={t("home.sourceCache")}>
              <Select aria-label={t("home.sourceCache")} value={editor.useCacheS} onChange={event => setEditor({ ...editor, useCacheS: Number(event.target.value) })} options={[{ label: t("home.cacheEnabled"), value: 1 }, { label: t("home.cacheDisabled"), value: 0 }]} />
            </FormItem>
            <FormItem className="form-span-2" label={t("home.excludeRules")}>
              <div className="stack">
                <div className="job-exclude-help"><span>{t("home.excludeSyntaxTip")}</span> <Button variant="text" size="small" onClick={() => setHelpTopic("exclude")}>{t("home.excludeGuide")}</Button></div>
                {editor.excludeList.map((item) => (
                  <div className="row" key={item}>
                    <span className="mono small">{item}</span>
                    <Button size="small" variant="danger" onClick={() => setEditor({ ...editor, excludeList: editor.excludeList.filter((value) => value !== item) })}>
                      {t("common.delete")}
                    </Button>
                  </div>
                ))}
                <div className="job-exclude-input">
                  <Input
                    aria-label={t("home.excludeRules")}
                    placeholder={t("home.excludePlaceholder")}
                    value={excludeInput}
                    onChange={(event) => setExcludeInput(event.target.value)}
                  />
                  <Button
                    onClick={() => {
                      if (!excludeInput) return;
                      setEditor({ ...editor, excludeList: [...editor.excludeList, excludeInput] });
                      setExcludeInput("");
                    }}
                  >
                    {t("common.add")}
                  </Button>
                </div>
              </div>
            </FormItem>
            <details className="job-advanced form-span-2" ref={advancedFields}>
              <summary>{t("design.advancedSettings")}</summary>
              <div className="job-advanced-body">
                <div className="job-advanced-grid">
                  <FormItem label={t("home.jobGroup")} htmlFor="job-group">
                    <Select
                      id="job-group"
                      value={editor.groupId ?? ""}
                      placeholder={t("jobGroups.ungrouped")}
                      onChange={event => setEditor({ ...editor, groupId: event.target.value === "" ? null : Number(event.target.value) })}
                      options={groups.map(group => ({ label: group.name, value: group.id }))}
                    />
                  </FormItem>
                  {editor.isCron !== 2 ? (
                    <div className="job-advanced-toggle">
                      <span>{t("common.enabled")}</span>
                      <Switch label={t("common.enabled")} checked={Boolean(editor.enable)} onChange={checked => setEditor({ ...editor, enable: checked ? 1 : 0 })} />
                    </div>
                  ) : null}
                </div>
                <fieldset className="job-advanced-section">
                  <legend>{t("home.directoryScan")}</legend>
                  <div className="job-advanced-grid">
                    <FormItem label={t("home.sourceInterval")} htmlFor={FIELD_IDS.scanIntervalS} error={errors.scanIntervalS}>
                      <div className="input-with-unit">
                        <Input id={FIELD_IDS.scanIntervalS} type="number" min={0} value={editor.scanIntervalS} onChange={event => setEditor({ ...editor, scanIntervalS: Number(event.target.value) })} />
                        <span>{t("home.second")}</span>
                      </div>
                    </FormItem>
                    <FormItem label={t("home.targetInterval")} htmlFor={FIELD_IDS.scanIntervalT} error={errors.scanIntervalT}>
                      <div className="input-with-unit">
                        <Input id={FIELD_IDS.scanIntervalT} type="number" min={0} value={editor.scanIntervalT} onChange={event => setEditor({ ...editor, scanIntervalT: Number(event.target.value) })} />
                        <span>{t("home.second")}</span>
                      </div>
                    </FormItem>
                  </div>
                  <p className="ui-form-hint">{t("home.scanIntervalHint")}</p>
                  <div className="job-advanced-toggle">
                    <span>{t("home.sourceMode")}</span>
                    <Switch label={t("home.sourceMode")} checked={Boolean(editor.sourceMode)} onChange={checked => setEditor({ ...editor, sourceMode: checked ? 1 : 0 })} />
                  </div>
                  {Boolean(editor.sourceMode) && <p className="ui-form-hint">{t("home.sourceModeTip")}</p>}
                </fieldset>
                <fieldset className="job-advanced-section">
                  <legend>{t("home.fileSizeFilter")}</legend>
                  <FormItem htmlFor="job-size-min" error={errors.fileSize}>
                    <FileSizeRange
                      idPrefix="job-size"
                      min={editor.minFileSize}
                      max={editor.maxFileSize}
                      onChange={({ min, max }) => setEditor({ ...editor, minFileSize: min, maxFileSize: max })}
                    />
                  </FormItem>
                </fieldset>
              </div>
            </details>
          </Form>
        ) : null}
      </Dialog>

      <PathPicker
        open={pathTarget !== null}
        openlistId={editor?.openlistId ?? null}
        physicalRoot={engines.find(engine => engine.id === editor?.openlistId)?.engineType !== "taosync"}
        onClose={() => setPathTarget(null)}
        onSelect={(path) => {
          if (!editor) return;
          if (pathTarget === "src") {
            setEditor({ ...editor, srcPath: path });
          } else if (!editor.dstPathList.includes(path)) {
            setEditor({ ...editor, dstPathList: [...editor.dstPathList, path] });
          } else {
            message.error(t("home.excludeExists"));
          }
          setPathTarget(null);
        }}
      />

      <JobGroupsDialog open={groupsOpen} onClose={() => setGroupsOpen(false)} onChanged={refreshAll} />
      <JobLinksDialog open={linksOpen} onClose={() => setLinksOpen(false)} />
      <Dialog open={helpTopic !== null} title={t(helpTopic === "cron" ? "home.cronGuide" : "home.excludeGuide")} onClose={() => setHelpTopic(null)} footer={<Button onClick={() => setHelpTopic(null)}>{t("common.close")}</Button>}>
        <p>{t(helpTopic === "cron" ? "home.cronSyntaxTip" : "home.excludeSyntaxHelp")}</p>
      </Dialog>
    </div>
  );
}

function Detail({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="form-box-item">
      <div className="form-box-item-label">{label}</div>
      <div className="form-box-item-value">{value ?? "--"}</div>
    </div>
  );
}

