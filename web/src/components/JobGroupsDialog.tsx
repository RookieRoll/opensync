import { useEffect, useState } from "react";

import { addJobGroup, deleteJobGroup, getJobGroups, updateJobGroup } from "@/api/job";
import { Button, Checkbox, Dialog, Form, FormItem, Input, message } from "@/ui";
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
  const [jobs, setJobs] = useState<Array<{ id: number; remark: string; groupId: number | null }>>([]);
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
        setJobs((res.data?.jobs as Array<{ id: number; remark: string; groupId: number | null }>) ?? []);
      })
      .catch(() => undefined);
    return () => controller.abort();
  };

  useEffect(() => {
    if (!open) return undefined;
    setName("");
    setRenaming(null);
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
    return !query || `${job.remark ?? ""}`.toLowerCase().includes(query) || String(job.id).includes(query);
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

  return (
    <Dialog open={open} title={t("jobGroups.title")} onClose={onClose} size="md" footer={<Button onClick={onClose}>{t("common.close")}</Button>}>
      <form
        onSubmit={(event) => {
          event.preventDefault();
          void create();
        }}
        noValidate
      >
        <Form>
          <FormItem label={t("jobGroups.name")} htmlFor="group-name" error={error} required>
            <div className="row">
              <Input
                id="group-name"
                value={name}
                placeholder={t("jobGroups.namePlaceholder")}
                invalid={Boolean(error)}
                onChange={(event) => setName(event.target.value)}
              />
              <Button type="submit" variant="primary" loading={busy}>
                {t("jobGroups.create")}
              </Button>
            </div>
          </FormItem>
        </Form>
      </form>
      {groups.length === 0 ? (
        <p className="muted">{t("jobGroups.empty")}</p>
      ) : (
        <table className="ui-table">
          <thead>
            <tr>
              <th scope="col">{t("jobGroups.name")}</th>
              <th scope="col">{t("jobGroups.jobCount")}</th>
              <th scope="col">{t("common.operate")}</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((group) => (
              <tr key={group.id}>
                <td>
                  {renaming === group.id ? (
                    <Input value={renameValue} onChange={(event) => setRenameValue(event.target.value)} aria-label={t("jobGroups.rename")} />
                  ) : (
                    group.name
                  )}
                </td>
                <td>{group.jobCount ?? 0}</td>
                <td>
                  <div className="row">
                    {renaming === group.id ? (
                      <>
                        <Button size="small" variant="primary" loading={busy} onClick={() => rename(group)}>
                          {t("common.save")}
                        </Button>
                        <Button size="small" onClick={() => setRenaming(null)}>
                          {t("common.cancel")}
                        </Button>
                      </>
                    ) : (
                      <>
                        <Button size="small" onClick={() => openAssign(group)}>
                          {t("jobGroups.manageJobs")}
                        </Button>
                        <Button
                          size="small"
                          onClick={() => {
                            setRenaming(group.id);
                            setRenameValue(group.name);
                          }}
                        >
                          {t("jobGroups.rename")}
                        </Button>
                        <Button size="small" variant="danger" onClick={() => remove(group)}>
                          {t("common.delete")}
                        </Button>
                      </>
                    )}
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <Dialog
        open={assignGroup !== null}
        title={`${t("jobGroups.manageJobsTitle")}${assignGroup ? `: ${assignGroup.name}` : ""}`}
        onClose={() => setAssignGroup(null)}
        size="md"
        footer={
          <>
            <Button onClick={() => setAssignGroup(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={busy} onClick={saveAssign}>
              {t("jobGroups.saveJobs")}
            </Button>
          </>
        }
      >
        <div className="row" style={{ marginBottom: 10 }}>
          <Input
            aria-label={t("jobGroups.searchJobs")}
            placeholder={t("jobGroups.searchJobs")}
            value={assignQuery}
            onChange={(event) => setAssignQuery(event.target.value)}
          />
          <Button size="small" onClick={() => setAssignIds(filteredJobs.map((job) => job.id))}>
            {t("jobGroups.selectAll")}
          </Button>
          <Button size="small" onClick={() => setAssignIds([])}>
            {t("jobGroups.clearSelection")}
          </Button>
        </div>
        <p className="muted small">
          {t("jobGroups.selectedCount", { count: assignIds.length })} · {t("jobGroups.willMoveHere")}
        </p>
        <div className="stack" style={{ maxHeight: 320, overflowY: "auto" }}>
          {filteredJobs.map((job) => (
            <Checkbox
              key={job.id}
              checked={assignIds.includes(job.id)}
              label={`${job.remark || `#${job.id}`}${job.groupId && job.groupId !== assignGroup?.id ? ` · ${t("jobGroups.currentGroup")}` : ""}`}
              onChange={(checked) =>
                setAssignIds((current) => (checked ? [...current, job.id] : current.filter((id) => id !== job.id)))
              }
            />
          ))}
          {filteredJobs.length === 0 ? <p className="muted small">{t("jobGroups.noMatchingJobs")}</p> : null}
        </div>
      </Dialog>
    </Dialog>
  );
}
