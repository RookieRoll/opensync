import { useCallback, useEffect, useState } from "react";

import { addJobLink, deleteJobLinkData, getJobLinks, updateJobLink } from "@/api/job";
import { JobLinkGraph, type LinkRule } from "@/components/JobLinkGraph";
import { parseTime } from "@/utils/utils";
import { Button, Checkbox, Dialog, Form, FormItem, Input, Pagination, RadioGroup, Select, Table, Tag, message, type Column } from "@/ui";
import { confirm } from "@/ui";
import { t } from "@/i18n";

interface LinkJob {
  id: number;
  remark: string;
}



const EMPTY_RULE: LinkRule = { source: 0, targets: [], condition: "finished", minutes: 0 };

export function JobLinksDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [jobs, setJobs] = useState<LinkJob[]>([]);
  const [rules, setRules] = useState<LinkRule[]>([]);
  const [draft, setDraft] = useState<LinkRule>(EMPTY_RULE);
  const [editing, setEditing] = useState(false);
  const [delayed, setDelayed] = useState(false);
  const [targetQuery, setTargetQuery] = useState("");
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const [busy, setBusy] = useState(false);
  const [logRule, setLogRule] = useState<LinkRule | null>(null);
  const [logRows, setLogRows] = useState<Array<Record<string, any>>>([]);
  const [logCount, setLogCount] = useState(0);
  const [logPage, setLogPage] = useState(1);
  const [logLoading, setLogLoading] = useState(false);

  const load = () => {
    const controller = new AbortController();
    getJobLinks(undefined, controller.signal)
      .then((res) => {
        setJobs((res.data?.jobs as LinkJob[]) ?? []);
        setRules((res.data?.rules as LinkRule[]) ?? []);
      })
      .catch(() => undefined);
    return () => controller.abort();
  };

  useEffect(() => {
    if (!open) return undefined;
    setEditing(false);
    setLogRule(null);
    setDraft(EMPTY_RULE);
    setErrors({});
    return load();
  }, [open]);



  const loadLogs = useCallback(
    async (rule: LinkRule, page: number) => {
      if (!rule.id) return;
      setLogLoading(true);
      try {
        const res = await getJobLinks({ id: rule.id, page });
        setLogRows((res.data?.rows as Array<Record<string, any>>) ?? []);
        setLogCount(Number(res.data?.count ?? 0));
        setLogPage(page);
      } catch {
        /* reported globally */
      } finally {
        setLogLoading(false);
      }
    },
    []
  );

  const openLogs = (rule: LinkRule) => {
    setEditing(false);
    setLogRule(rule);
    setLogRows([]);
    setLogCount(0);
    setLogPage(1);
    void loadLogs(rule, 1);
  };

  const clearLogs = async (scope: "one" | "all") => {
    if (scope === "one" && !logRule?.id) return;
    const ok = await confirm({
      title: t("jobLinks.confirmTitle"),
      message: scope === "one" ? t("jobLinks.confirmClear") : t("jobLinks.confirmClearAll"),
      danger: true,
      confirmText: t("common.delete"),
      cancelText: t("common.cancel"),
    });
    if (!ok) return;
    try {
      await deleteJobLinkData(scope === "one" ? { action: "clearLogs", id: logRule?.id } : { action: "clearAllLogs" });
      message.success(t("jobLinks.cleared"));
      if (scope === "one" && logRule) await loadLogs(logRule, 1);
    } catch {
      /* reported globally */
    }
  };

  const logColumns: Column<Record<string, any>>[] = [
    { key: "runTime", title: t("jobLinks.dispatchedAt"), render: (row) => (row.runTime ? parseTime(row.runTime) : "--") },
    { key: "target", title: t("jobLinks.target"), render: (row) => (row.target != null ? jobLabel(Number(row.target)) : "--") },
    {
      key: "result",
      title: t("jobLinks.result"),
      render: (row) =>
        <Tag variant={row.result === "executed" ? "success" : row.result === "skipped" ? "warning" : "danger"}>{t(`jobLinks.${row.result === "executed" || row.result === "skipped" ? row.result : "failed"}`)}</Tag>,
    },
    { key: "detail", title: t("home.detail"), render: (row) => String(row.detail || "—") },
  ];

  const jobLabel = (id: number) => [jobs.find(job => job.id === id)?.remark, `#${id}`].filter(Boolean).join(" ");

  const startCreate = () => {
    setTargetQuery("");
    setDraft({ ...EMPTY_RULE, minutes: 5 });
    setDelayed(false);
    setLogRule(null);
    setEditing(true);
    setErrors({});
  };

  const startEdit = (rule: LinkRule) => {
    setTargetQuery("");
    setDraft({ id: rule.id, source: rule.source, targets: [...rule.targets], condition: rule.condition, minutes: rule.minutes || 5 });
    setDelayed(rule.minutes > 0);
    setLogRule(null);
    setEditing(true);
    setErrors({});
  };

  const submit = async () => {
    const next: Record<string, string | undefined> = {};
    if (!draft.source) next.source = t("jobLinks.selectSource");
    if (!draft.targets.length) next.targets = t("jobLinks.selectTargets");
    setErrors(next);
    if (Object.keys(next).length) return;
    setBusy(true);
    try {
      const payload = { source: draft.source, targets: draft.targets, condition: draft.condition, minutes: delayed ? Number(draft.minutes) : 0 };
      if (draft.id) {
        await updateJobLink({ id: draft.id, ...payload });
        message.success(t("jobLinks.updated"));
      } else {
        await addJobLink(payload);
        message.success(t("jobLinks.added"));
      }
      setEditing(false);
      load();
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const remove = async (rule: LinkRule) => {
    if (!rule.id) return;
    const ok = await confirm({
      title: t("jobLinks.confirmTitle"),
      message: t("jobLinks.confirmRemove"),
      danger: true,
      confirmText: t("common.delete"),
      cancelText: t("common.cancel"),
    });
    if (!ok) return;
    try {
      await deleteJobLinkData({ action: "remove", id: rule.id });
      message.success(t("jobLinks.removed"));
      load();
    } catch {
      /* reported globally */
    }
  };

  const view = editing ? "form" : logRule ? "logs" : "overview";
  const valid = Boolean(draft.source && draft.targets.length && (!delayed || Number.isInteger(draft.minutes) && draft.minutes > 0 && draft.minutes <= 2147483647));
  const back = () => { setEditing(false); setLogRule(null); };
  return <Dialog className={`job-links-dialog job-links-dialog--${view}`} open={open}
    title={editing ? t(draft.id ? "jobLinks.edit" : "jobLinks.add") : t(logRule ? "jobLinks.logs" : "jobLinks.title")} onClose={onClose}
    footer={<>{view !== "overview" ? <Button icon="back" disabled={busy} onClick={back}>{t("jobLinks.back")}</Button> : <Button onClick={onClose}>{t("jobLinks.close")}</Button>}{editing ? <Button variant="primary" loading={busy} disabled={!valid} onClick={submit}>{t("jobLinks.save")}</Button> : null}</>}>
    {view === "overview" ? <>
      <div className="row link-toolbar"><Button variant="primary" icon="plus" onClick={startCreate}>{t("jobLinks.add")}</Button><Button variant="warning" icon="remove" disabled={!rules.length} onClick={() => clearLogs("all")}>{t("jobLinks.clearAll")}</Button></div>
      <JobLinkGraph rules={rules} jobs={jobs} onEdit={startEdit} onLogs={openLogs} onRemove={remove} />
    </> : editing ? <Form className="link-form">
      <FormItem label={t("jobLinks.source")} htmlFor="link-source" error={errors.source}>
        <Select id="link-source" value={draft.source || ""} placeholder={t("jobLinks.selectSource")} options={jobs.map(job => ({ label: jobLabel(job.id), value: job.id }))}
          onChange={event => { const source = Number(event.target.value); setDraft({ ...draft, source, targets: draft.targets.filter(id => id !== source) }); }} />
      </FormItem>
      <FormItem label={t("jobLinks.condition")}><RadioGroup label={t("jobLinks.condition")} value={draft.condition} onChange={condition => setDraft({ ...draft, condition })} options={[{ label: t("jobLinks.finished"), value: "finished" }, { label: t("jobLinks.success"), value: "success" }]} /></FormItem>
      <FormItem label={t("jobLinks.timing")}><div className="row">
        <label className="link-timing"><input type="radio" name="link-timing" checked={!delayed} onChange={() => setDelayed(false)} />{t("jobLinks.onCompletion")}</label>
        <label className="link-timing"><input type="radio" name="link-timing" checked={delayed} onChange={() => setDelayed(true)} />{t("jobLinks.wait")}</label>
        {delayed ? <><Input type="number" className="link-minutes" min={1} max={2147483647} step={1} aria-label={t("jobLinks.delayMinutes")} value={draft.minutes} onChange={event => setDraft({ ...draft, minutes: Number(event.target.value) })} /><span>{t("jobLinks.minutesUnit")}</span></> : null}
      </div></FormItem>
      <FormItem label={t("jobLinks.targets")} error={errors.targets}>
        <details className="link-target-select"><summary aria-label={t("jobLinks.targets")}>{draft.targets.length ? draft.targets.map(id => <Tag key={id}>{jobLabel(id)}</Tag>) : <span className="muted">{t("jobLinks.selectTargets")}</span>}</summary><div className="link-target-options"><Input aria-label={t("jobGroups.searchJobs")} placeholder={t("jobGroups.searchJobs")} value={targetQuery} onChange={event => setTargetQuery(event.target.value)} />{jobs.filter(job => jobLabel(job.id).toLowerCase().includes(targetQuery.trim().toLowerCase())).map(job => <Checkbox key={job.id} checked={draft.targets.includes(job.id)} disabled={job.id === draft.source} label={jobLabel(job.id)} onChange={checked => setDraft({ ...draft, targets: checked ? [...draft.targets, job.id] : draft.targets.filter(id => id !== job.id) })} />)}</div></details>
      </FormItem>
    </Form> : logRule ? <>
      <strong>{jobLabel(logRule.source)} · {t(logRule.condition === "success" ? "jobLinks.success" : "jobLinks.finished")}</strong>
      <div className="row link-toolbar link-log-tools"><Button icon="refresh" loading={logLoading} onClick={() => loadLogs(logRule, 1)}>{t("jobLinks.refresh")}</Button><Button icon="remove" variant="warning" disabled={!logCount} onClick={() => clearLogs("one")}>{t("jobLinks.clear")}</Button></div>
      <Table columns={logColumns} data={logRows} rowKey={row => String(row.id)} empty={t("jobLinks.emptyLog")} />
      {logCount > 20 ? <Pagination page={logPage} pageSize={20} total={logCount} onChange={page => loadLogs(logRule, page)} /> : null}
    </> : null}
  </Dialog>;
}
