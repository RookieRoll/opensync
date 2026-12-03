import { useEffect, useState } from "react";

import { addJobGroup, deleteJobGroup, getJobGroups, updateJobGroup } from "@/api/job";
import { Button, Checkbox, Dialog, Input, Table, Tag, message, type Column } from "@/ui";
import { confirm } from "@/ui";
import { t } from "@/i18n";

export interface JobGroup {
  id: number;
  name: string;
  jobCount?: number;
}

export function JobGroupsDialog({
  open,
  onClose,
  onChanged,
}: {
  open: boolean;
  onClose: () => void;
  onChanged: () => void;
}) {
  const [groups, setGroups] = useState<JobGroup[]>([]);
  const [jobs, setJobs] = useState<Array<{ id: number; remark: string; groupId: number | null; srcPath?: string }>>([]);
  const [assignGroup, setAssignGroup] = useState<JobGroup | null>(null);
  const [assignIds, setAssignIds] = useState<number[]>([]);
  const [assignQuery, setAssignQuery] = useState("");
  const [name, setName] = useState("");
  const [renaming, setRenaming] = useState<number | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const load = () => {
    const controller = new AbortController();
    getJobGroups({ includeJobs: true }, controller.signal)
      .then((res) => {
        setGroups((res.data?.groups as JobGroup[]) ?? []);
        setJobs((res.data?.jobs as Array<{ id: number; remark: string; groupId: number | null; srcPath?: string }>) ?? []);
      })
      .catch(() => undefined);
    return () => controller.abort();
  };

  useEffect(() => {
    if (!open) return undefined;
    setName("");
    setRenaming(null);
    setAssignGroup(null);
    setError(null);
    return load();
  }, [open]);

  const create = async () => {
    const value = name.trim();
    if (!value) {
      setError(t("jobGroups.nameRequired"));
      document.getElementById("group-name")?.focus();
      return;
    }
    setBusy(true);
    try {
      await addJobGroup({ name: value });
      setName("");
      setError(null);
      message.success(t("jobGroups.created"));
      load();
      onChanged();
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const rename = async (group: JobGroup) => {
    const value = renameValue.trim();
    if (!value) {
      message.error(t("jobGroups.nameRequired"));
      return;
    }
    setBusy(true);
    try {
      await updateJobGroup({ id: group.id, name: value });
      setRenaming(null);
      message.success(t("jobGroups.renamed"));
      load();
      onChanged();
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const remove = async (group: JobGroup) => {
    const ok = await confirm({
      title: t("jobGroups.confirmTitle"),
      message: t("jobGroups.confirmRemove", { name: group.name }),
      danger: true,
      confirmText: t("common.delete"),
      cancelText: t("common.cancel"),
    });
    if (!ok) return;
    try {
      await deleteJobGroup({ id: group.id });
      message.success(t("jobGroups.removed"));
      load();
      onChanged();
    } catch {
      /* reported globally */
    }
  };

  const filteredJobs = jobs.filter((job) => {
    const query = assignQuery.trim().toLowerCase();
    return !query || `${job.remark ?? ""} ${job.id} ${job.srcPath ?? ""}`.toLowerCase().includes(query);
  });

  const openAssign = (group: JobGroup) => {
    setAssignGroup(group);
    setAssignQuery("");
    setAssignIds(jobs.filter((job) => job.groupId === group.id).map((job) => job.id));
  };

  const saveAssign = async () => {
    if (!assignGroup) return;
    setBusy(true);
    try {
      await updateJobGroup({ action: "setGroupJobs", id: assignGroup.id, jobIds: assignIds });
      message.success(t("jobGroups.jobsUpdated"));
      setAssignGroup(null);
      load();
      onChanged();
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const toggleFiltered = (checked: boolean) => setAssignIds(current => checked
    ? [...new Set([...current, ...filteredJobs.map(job => job.id)])]
    : current.filter(id => !filteredJobs.some(job => job.id === id)));
  const groupColumns: Column<JobGroup>[] = [
    { key: "name", title: t("jobGroups.name"), render: group => renaming === group.id ? <Input size="small" value={renameValue} aria-label={t("jobGroups.name")} onChange={event => setRenameValue(event.target.value)} onKeyDown={event => { if (event.key === "Enter" && !event.nativeEvent.isComposing) void rename(group); if (event.key === "Escape") { event.stopPropagation(); setRenaming(null); } }} /> : group.name },
    { key: "count", title: t("jobGroups.jobCount"), align: "center", render: group => <Tag>{group.jobCount ?? 0}</Tag> },
    { key: "actions", title: t("common.operate"), render: group => <div className="row group-actions">{renaming === group.id ? <>
      <Button icon="check" variant="text" loading={busy} onClick={() => rename(group)}>{t("common.confirm")}</Button><Button icon="close" variant="text" onClick={() => setRenaming(null)}>{t("common.cancel")}</Button>
    </> : <>
      <Button icon="operation" variant="text" onClick={() => openAssign(group)}>{t("jobGroups.manageJobs")}</Button><Button icon="edit" variant="text" onClick={() => { setRenaming(group.id); setRenameValue(group.name); }}>{t("jobGroups.rename")}</Button><Button icon="remove" variant="text" className="text-danger" onClick={() => remove(group)}>{t("common.delete")}</Button>
    </>}</div> },
  ];
  const jobColumns: Column<(typeof jobs)[number]>[] = [
    { key: "selected", title: <Checkbox label={<span className="ui-visually-hidden">{t("jobGroups.selectAll")}</span>} checked={filteredJobs.length > 0 && filteredJobs.every(job => assignIds.includes(job.id))} onChange={toggleFiltered} />, render: job => <Checkbox label={<span className="ui-visually-hidden">{job.remark || `#${job.id}`}</span>} checked={assignIds.includes(job.id)} onChange={checked => setAssignIds(current => checked ? [...current, job.id] : current.filter(id => id !== job.id))} /> },
    { key: "name", title: t("home.jobName"), render: job => <strong>{job.remark ? `${job.remark} (#${job.id})` : `#${job.id}`}</strong> },
    { key: "path", title: t("home.sourcePath"), render: job => job.srcPath || "--" },
    { key: "group", title: t("jobGroups.currentGroup"), render: job => <div className="stack small"><Tag>{groups.find(group => group.id === job.groupId)?.name || t("jobGroups.ungrouped")}</Tag>{job.groupId && job.groupId !== assignGroup?.id && assignIds.includes(job.id) ? <span className="muted">{t("jobGroups.willMoveHere")}</span> : null}</div> },
  ];
  return <Dialog className={`job-groups-dialog${assignGroup ? " job-groups-dialog--jobs" : ""}`} open={open} title={assignGroup ? t("jobGroups.manageJobsTitle", { name: assignGroup.name }) : t("jobGroups.title")} onClose={onClose} footer={assignGroup ? <>
    <Button icon="back" disabled={busy} onClick={() => setAssignGroup(null)}>{t("jobGroups.back")}</Button><Button variant="primary" loading={busy} onClick={saveAssign}>{t("jobGroups.saveJobs")}</Button>
  </> : <Button onClick={onClose}>{t("common.close")}</Button>}>
    {assignGroup ? <>
      <div className="group-create-row"><Input value={assignQuery} aria-label={t("jobGroups.searchJobs")} placeholder={t("jobGroups.searchJobs")} onChange={event => setAssignQuery(event.target.value)} /><span className="small muted">{t("jobGroups.selectedCount", { count: assignIds.length })}</span></div>
      <Table columns={jobColumns} data={filteredJobs} rowKey={job => job.id} empty={t("jobGroups.noMatchingJobs")} />
    </> : <>
      <form className="group-create-row" onSubmit={event => { event.preventDefault(); void create(); }} noValidate><Input id="group-name" value={name} aria-label={t("jobGroups.name")} placeholder={t("jobGroups.namePlaceholder")} invalid={Boolean(error)} onChange={event => setName(event.target.value)} /><Button icon="plus" type="submit" variant="primary" disabled={!name.trim()} loading={busy}>{t("jobGroups.create")}</Button></form>
      {error ? <p className="ui-form-error">{error}</p> : null}
      <Table columns={groupColumns} data={groups} rowKey={group => group.id} empty={t("jobGroups.empty")} />
      <p className="small muted group-summary">{t("jobGroups.summary", { total: jobs.length, ungrouped: jobs.filter(job => !job.groupId).length })}</p>
    </>}
  </Dialog>;
}
