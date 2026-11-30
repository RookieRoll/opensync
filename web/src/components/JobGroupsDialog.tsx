import { useEffect, useState } from "react";

import { addJobGroup, deleteJobGroup, getJobGroups, updateJobGroup } from "@/api/job";
import { Button, Dialog, Form, FormItem, Input, message } from "@/ui";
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
  const [name, setName] = useState("");
  const [renaming, setRenaming] = useState<number | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const load = () => {
    const controller = new AbortController();
    getJobGroups({ includeJobs: true }, controller.signal)
      .then((res) => setGroups((res.data?.groups as JobGroup[]) ?? []))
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
    </Dialog>
  );
}
