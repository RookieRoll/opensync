import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";

import { getJobGroups, jobDelete, jobGetJob, jobPost, jobPut, openListGet } from "@/api/job";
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
import { Button, Dialog, Form, FormItem, Input, Pagination, Select, Table, Textarea, Tabs, Tag, confirm, focusFirstInvalid, message, type Column } from "@/ui";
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
  alistId: number;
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
  alistId: null as unknown as number,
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
  alistId: "job-engine",
  srcPath: "job-src-path",
  dstPath: "job-dst-path",
  scanIntervalT: "job-scan-target",
  scanIntervalS: "job-scan-source",
};

export default function JobListPage() {
  const navigate = useNavigate();
  const [jobs, setJobs] = useState<Job[]>([]);
  const [count, setCount] = useState(0);
  const [pageNum, setPageNum] = useState(1);
  const [pageSize, setPageSize] = useState(() => loadJobPageSize());
  const [groups, setGroups] = useState<JobGroup[]>([]);
  const [summary, setSummary] = useState({ totalCount: 0, ungroupedCount: 0 });
  const [selectedGroup, setSelectedGroup] = useState(() => loadSelectedJobGroup());
  const [expanded, setExpanded] = useState<Set<number>>(new Set());
  const [engines, setEngines] = useState<OpenListEngine[]>([]);
  const [editor, setEditor] = useState<EditJob | null>(null);
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const [excludeInput, setExcludeInput] = useState("");
  const [saving, setSaving] = useState(false);
  const [busy, setBusy] = useState(false);
  const [pathTarget, setPathTarget] = useState<null | "src" | "dst">(null);
  const [groupsOpen, setGroupsOpen] = useState(false);
  const [linksOpen, setLinksOpen] = useState(false);
  const abortRef = useRef<AbortController | null>(null);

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
      const params = { pageNum, pageSize, ...buildJobGroupQuery(selectedGroup) };
      const res = await jobGetJob(params, options.signal);
      const data = res.data as { dataList: Job[]; count: number };
      const rows = data?.dataList ?? [];
      if (pageNum > 1 && rows.length === 0 && (data?.count ?? 0) > 0) {
        setPageNum(Math.max(1, Math.ceil(data.count / pageSize)));
        return;
      }
      setJobs(rows);
      setCount(data?.count ?? 0);
      setExpanded((current) => {
        const ids = new Set(rows.map((row) => row.id));
        return new Set([...current].filter((id) => ids.has(id)));
      });
    },
    [pageNum, pageSize, selectedGroup]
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
      if (pause !== false) {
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
    if (!editor.alistId) next.alistId = t("home.requiredEngine");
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
    const name = engine.url || engine.displayName || engine.userName || t("engine.alist");
    return engine.remark ? `${name} [${engine.remark}]` : name;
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
      title: t("home.jobName"),
      render: (row) => (
        <div>
          <div>{row.remark || `#${row.id}`}</div>
          <div className="small muted">{row.groupName || t("jobGroups.ungrouped")}</div>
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
    { key: "srcPath", title: t("home.sourcePath"), render: (row) => <div className="mono small">{row.srcPath}</div> },
    {
      key: "dstPath",
      title: t("home.targetPath"),
      render: (row) => (
        <div className="mono small">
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
          <Button size="small" variant="primary" disabled={busy} onClick={() => putJob(row)}>
            {t("home.manualRun")}
          </Button>
          <Button size="small" onClick={() => navigate(`/home/task?jobId=${row.id}`)}>
            {t("home.detail")}
          </Button>
          <Button size="small" onClick={() => openEdit(row)}>
            {t("home.editJob")}
          </Button>
          <Button size="small" onClick={() => putJob(row, !row.enable)}>
            {row.enable ? t("common.disabled") : t("common.enabled")}
          </Button>
          <Button size="small" variant="danger" onClick={() => removeJob(row)}>
            {t("common.delete")}
          </Button>
        </div>
      ),
    },
  ];

  const expandRow = (row: Job) => (
    <div className="form-box" style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(220px, 1fr))", gap: 8 }}>
      <Detail label={t("home.engine")} value={engines.find((engine) => engine.id === row.alistId)?.remark || row.alistId} />
      <Detail label={t("home.method")} value={methodText(Number(row.method))} />
      <Detail label={t("home.sourceMode")} value={Number(row.sourceMode) === 1 ? t("common.enabled") : t("common.disabled")} />
      <Detail label={t("home.targetScan")} value={`${Number(row.useCacheT) ? t("home.useCache") : t("home.noCache")} · ${t("home.operateInterval", { seconds: row.scanIntervalT })}`} />
      <Detail label={t("home.sourceScan")} value={`${Number(row.useCacheS) ? t("home.useCache") : t("home.noCache")} · ${t("home.operateInterval", { seconds: row.scanIntervalS })}`} />
      <Detail label={t("home.callType")} value={cronText(Number(row.isCron))} />
      <Detail label={t("home.excludeRules")} value={row.exclude || t("home.noLimit")} />
      <Detail label={t("home.fileSizeFilter")} value={sizeText(row)} />
      <Detail label={t("common.createdAt")} value={row.createTime ? parseTime(row.createTime as number) : "--"} />
      <div style={{ gridColumn: "1 / -1" }}>
        <div className="small muted" style={{ marginBottom: 4 }}>
          {t("home.lastRun")}
        </div>
        <JobLastRun task={row.lastTask} />
      </div>
    </div>
  );

  return (
    <div className="stack">
      <div className="card">
        <div className="row row--between">
          <div className="row">
            <Button variant="success" size="small" onClick={openCreate}>
              {t("home.newJob")}
            </Button>
            <Button size="small" disabled={busy} onClick={runAll}>
              {t("home.runAll")}
            </Button>
            <Button size="small" disabled={busy} onClick={() => toggleAll(true)}>
              {t("home.enableAll")}
            </Button>
            <Button size="small" disabled={busy} onClick={() => toggleAll(false)}>
              {t("home.disableAll")}
            </Button>
            <Button size="small" onClick={() => navigate("/home/task")}>
              {t("task.records")}
            </Button>
          </div>
          <div className="row">
            <Select
              aria-label={t("home.jobGroup")}
              style={{ width: 200 }}
              value={String(selectedGroup)}
              onChange={(event) => changeGroup(event.target.value)}
              options={[
                { label: `${t("jobGroups.all")} (${summary.totalCount})`, value: JOB_GROUP_ALL },
                { label: `${t("jobGroups.ungrouped")} (${summary.ungroupedCount})`, value: JOB_GROUP_UNGROUPED },
                ...groups.map((group) => ({ label: `${group.name} (${group.jobCount ?? 0})`, value: String(group.id) })),
              ]}
            />
            <Button size="small" onClick={() => setGroupsOpen(true)}>
              {t("jobGroups.title")}
            </Button>
            <Button size="small" onClick={() => setLinksOpen(true)}>
              {t("jobLinks.title")}
            </Button>
            <Button size="small" onClick={refreshAll}>
              {t("common.refresh")}
            </Button>
          </div>
        </div>
      </div>

      <Table
        columns={columns}
        data={jobs}
        rowKey={(row) => row.id}
        empty={t("common.noData")}
        expandable={() => true}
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

      <Dialog
        open={editor !== null}
        title={editor?.id ? t("home.editJob") : t("home.newJob")}
        onClose={() => setEditor(null)}
        size="lg"
        footer={
          <>
            <Button onClick={() => setEditor(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={saving} onClick={submit}>
              {t("common.save")}
            </Button>
          </>
        }
      >
        {editor ? (
          <Form>
            <FormItem label={t("home.jobName")} htmlFor={FIELD_IDS.jobRemark}>
              <Input
                id={FIELD_IDS.jobRemark}
                value={editor.remark ?? ""}
                placeholder={t("home.jobRemarkPlaceholder")}
                onChange={(event) => setEditor({ ...editor, remark: event.target.value })}
              />
            </FormItem>
            <FormItem label={t("home.engine")} htmlFor={FIELD_IDS.alistId} required error={errors.alistId}>
              <Select
                id={FIELD_IDS.alistId}
                value={editor.alistId ?? ""}
                placeholder={t("home.selectEngineFirst")}
                onChange={(event) => {
                  setEditor({ ...editor, alistId: Number(event.target.value), srcPath: "", dstPathList: [] });
                }}
                options={engines.map((engine) => ({ label: engineLabel(engine), value: engine.id }))}
              />
            </FormItem>
            <FormItem label={t("home.srcPath")} htmlFor={FIELD_IDS.srcPath} required error={errors.srcPath}>
              <div className="row">
                <Input id={FIELD_IDS.srcPath} value={editor.srcPath} onChange={(event) => setEditor({ ...editor, srcPath: event.target.value })} />
                <Button onClick={() => setPathTarget("src")} disabled={!editor.alistId}>
                  {t("home.selectDir")}
                </Button>
              </div>
            </FormItem>
            <FormItem label={t("home.dstPath")} required error={errors.dstPath}>
              <div className="stack">
                {editor.dstPathList.map((path) => (
                  <div className="row" key={path}>
                    <span className="mono small">{path}</span>
                    <Button size="small" variant="danger" onClick={() => setEditor({ ...editor, dstPathList: editor.dstPathList.filter((item) => item !== path) })}>
                      {t("home.deleteDir")}
                    </Button>
                  </div>
                ))}
                <div>
                  <Button size="small" onClick={() => setPathTarget("dst")} disabled={!editor.alistId}>
                    {t("home.addDir")}
                  </Button>
                </div>
              </div>
            </FormItem>
            <FormItem label={t("home.jobGroup")} htmlFor="job-group">
              <Select
                id="job-group"
                value={editor.groupId ?? ""}
                placeholder={t("jobGroups.ungrouped")}
                onChange={(event) => setEditor({ ...editor, groupId: event.target.value === "" ? null : Number(event.target.value) })}
                options={groups.map((group) => ({ label: group.name, value: group.id }))}
              />
            </FormItem>
            <FormItem label={t("home.method")} hint={t("home.methodView")}>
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
            <FormItem label={t("home.sourceMode")} hint={t("home.sourceModeTip")}>
              <Tabs
                label={t("home.sourceMode")}
                value={String(editor.sourceMode)}
                onChange={(value) => setEditor({ ...editor, sourceMode: Number(value) })}
                options={[
                  { label: t("common.disabled"), value: "0" },
                  { label: t("common.enabled"), value: "1" },
                ]}
              />
            </FormItem>
            <FormItem label={t("home.targetInterval")} htmlFor={FIELD_IDS.scanIntervalT} error={errors.scanIntervalT}>
              <div className="row">
                <Select
                  aria-label={t("home.targetCache")}
                  style={{ width: 140 }}
                  value={editor.useCacheT}
                  onChange={(event) => setEditor({ ...editor, useCacheT: Number(event.target.value) })}
                  options={[
                    { label: t("home.useCache"), value: 1 },
                    { label: t("home.noCache"), value: 0 },
                  ]}
                />
                <Input
                  id={FIELD_IDS.scanIntervalT}
                  type="number"
                  min={0}
                  style={{ width: 120 }}
                  value={editor.scanIntervalT}
                  onChange={(event) => setEditor({ ...editor, scanIntervalT: Number(event.target.value) })}
                />
                <span className="muted small">{t("home.second")}</span>
              </div>
            </FormItem>
            <FormItem label={t("home.sourceInterval")} htmlFor={FIELD_IDS.scanIntervalS} error={errors.scanIntervalS}>
              <div className="row">
                <Select
                  aria-label={t("home.sourceCache")}
                  style={{ width: 140 }}
                  value={editor.useCacheS}
                  onChange={(event) => setEditor({ ...editor, useCacheS: Number(event.target.value) })}
                  options={[
                    { label: t("home.useCache"), value: 1 },
                    { label: t("home.noCache"), value: 0 },
                  ]}
                />
                <Input
                  id={FIELD_IDS.scanIntervalS}
                  type="number"
                  min={0}
                  style={{ width: 120 }}
                  value={editor.scanIntervalS}
                  onChange={(event) => setEditor({ ...editor, scanIntervalS: Number(event.target.value) })}
                />
                <span className="muted small">{t("home.second")}</span>
              </div>
            </FormItem>
            <FormItem label={t("home.callType")}>
              <div className="stack">
                <Tabs
                  label={t("home.callType")}
                  value={String(editor.isCron)}
                  onChange={(value) => setEditor({ ...editor, isCron: Number(value) })}
                  options={[
                    { label: t("home.intervalCall"), value: "0" },
                    { label: t("home.cronCall"), value: "1" },
                    { label: t("home.manualOnly"), value: "2" },
                  ]}
                />
                {editor.isCron === 0 ? (
                  <div className="row">
                    <Input
                      id="job-interval"
                      type="number"
                      min={1}
                      style={{ width: 140 }}
                      value={editor.interval ?? ""}
                      invalid={Boolean(errors.interval)}
                      onChange={(event) => setEditor({ ...editor, interval: event.target.value === "" ? null : Number(event.target.value) })}
                    />
                    <span className="muted small">{t("time.minute")}</span>
                    {errors.interval ? <span className="ui-form-error">{errors.interval}</span> : null}
                  </div>
                ) : null}
                {editor.isCron === 1 ? (
                  <div className="row">
                    {CRON_FIELDS.map((field) => (
                      <label key={field.key} className="stack" style={{ width: 150 }}>
                        <span className="small muted">{field.key}</span>
                        <Input
                          aria-label={field.key}
                          placeholder={field.place}
                          value={(editor[field.key] as string) ?? ""}
                          onChange={(event) => setEditor({ ...editor, [field.key]: event.target.value })}
                        />
                      </label>
                    ))}
                    {errors.cron ? <p className="ui-form-error">{errors.cron}</p> : null}
                  </div>
                ) : null}
              </div>
            </FormItem>
            <FormItem label={t("home.excludeRules")} hint={t("home.excludeSyntaxTip")}>
              <div className="stack">
                {editor.excludeList.map((item) => (
                  <div className="row" key={item}>
                    <span className="mono small">{item}</span>
                    <Button size="small" variant="danger" onClick={() => setEditor({ ...editor, excludeList: editor.excludeList.filter((value) => value !== item) })}>
                      {t("common.delete")}
                    </Button>
                  </div>
                ))}
                <div className="row">
                  <Textarea
                    aria-label={t("home.excludeRules")}
                    placeholder={t("home.excludePlaceholder")}
                    value={excludeInput}
                    onChange={(event) => setExcludeInput(event.target.value)}
                    style={{ minHeight: 60 }}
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
            <FormItem label={t("home.fileSizeFilter")} error={errors.fileSize}>
              <FileSizeRange
                idPrefix="job-size"
                min={editor.minFileSize}
                max={editor.maxFileSize}
                onChange={({ min, max }) => setEditor({ ...editor, minFileSize: min, maxFileSize: max })}
              />
            </FormItem>
            <FormItem label={t("common.enabled")}>
              <Select
                value={editor.enable ? 1 : 0}
                onChange={(event) => setEditor({ ...editor, enable: Number(event.target.value) })}
                options={[
                  { label: t("common.enabled"), value: 1 },
                  { label: t("common.disabled"), value: 0 },
                ]}
              />
            </FormItem>
          </Form>
        ) : null}
      </Dialog>

      <PathPicker
        open={pathTarget !== null}
        alistId={editor?.alistId ?? null}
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
    </div>
  );
}

function Detail({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div>
      <div className="small muted">{label}</div>
      <div>{value ?? "--"}</div>
    </div>
  );
}

