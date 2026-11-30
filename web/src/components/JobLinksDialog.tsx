import { useEffect, useMemo, useState } from "react";

import { addJobLink, deleteJobLinkData, getJobLinks, updateJobLink } from "@/api/job";
import { buildJobLinkGraph } from "@/utils/jobLinkGraph";
import { Button, Checkbox, Dialog, Empty, Form, FormItem, Input, Select, message } from "@/ui";
import { confirm } from "@/ui";
import { t } from "@/i18n";

interface LinkJob {
  id: number;
  remark: string;
}

interface LinkRule {
  id?: number;
  source: number;
  targets: number[];
  condition: "finished" | "success";
  minutes: number;
}

const EMPTY_RULE: LinkRule = { source: 0, targets: [], condition: "finished", minutes: 0 };

export function JobLinksDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [jobs, setJobs] = useState<LinkJob[]>([]);
  const [rules, setRules] = useState<LinkRule[]>([]);
  const [draft, setDraft] = useState<LinkRule>(EMPTY_RULE);
  const [editing, setEditing] = useState(false);
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const [busy, setBusy] = useState(false);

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
    setDraft(EMPTY_RULE);
    setErrors({});
    return load();
  }, [open]);

  const graph = useMemo(() => buildJobLinkGraph(rules, jobs), [rules, jobs]);

  const jobLabel = (id: number) => jobs.find((job) => job.id === id)?.remark || `#${id}`;

  const startCreate = () => {
    setDraft({ ...EMPTY_RULE, source: jobs[0]?.id ?? 0 });
    setEditing(true);
    setErrors({});
  };

  const startEdit = (rule: LinkRule) => {
    setDraft({ id: rule.id, source: rule.source, targets: [...rule.targets], condition: rule.condition, minutes: rule.minutes ?? 0 });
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
      const payload = { source: draft.source, targets: draft.targets, condition: draft.condition, minutes: Number(draft.minutes) || 0 };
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

  return (
    <Dialog open={open} title={t("jobLinks.title")} onClose={onClose} size="xl" footer={<Button onClick={onClose}>{t("common.close")}</Button>}>
      <div className="row row--between" style={{ marginBottom: 10 }}>
        <span className="muted small">{t("jobLinks.overviewHint")}</span>
        <Button variant="primary" size="small" onClick={startCreate} disabled={!jobs.length}>
          {t("jobLinks.add")}
        </Button>
      </div>

      {graph.nodes.length === 0 ? (
        <Empty>{t("jobLinks.empty")}</Empty>
      ) : (
        <div style={{ overflowX: "auto", border: "1px solid var(--border-color)", borderRadius: 8 }}>
          <svg
            width={Math.max(graph.width, 320)}
            height={Math.max(graph.height, 160)}
            role="img"
            aria-label={t("jobLinks.title")}
            style={{ background: "var(--home-item-background-color)" }}
          >
            {graph.edges.map((edge: any) => (
              <g key={edge.id}>
                <path d={edge.path} fill="none" stroke="var(--border-color)" strokeWidth={2} />
                <text x={edge.labelX} y={edge.labelY} fontSize={10} textAnchor="middle" fill="var(--text-muted)">
                  {edge.primaryRule?.condition === "success" ? t("jobLinks.success") : t("jobLinks.finished")}
                  {edge.hasDelay ? ` · ${edge.primaryRule?.minutes}${t("jobLinks.minutesUnit")}` : ""}
                </text>
              </g>
            ))}
            {graph.nodes.map((node: any) => (
              <g key={node.id}>
                <rect
                  x={node.x}
                  y={node.y}
                  width={node.width}
                  height={node.height}
                  rx={8}
                  fill="var(--tag-bg)"
                  stroke="var(--border-color)"
                />
                <text x={node.x + node.width / 2} y={node.y + node.height / 2 + 4} fontSize={12} textAnchor="middle" fill="var(--text-primary)">
                  {node.remark || `#${node.id}`}
                </text>
              </g>
            ))}
          </svg>
        </div>
      )}

      {editing ? (
        <div className="card" style={{ marginTop: 12 }}>
          <Form>
            <FormItem label={t("jobLinks.source")} htmlFor="link-source" required error={errors.source}>
              <Select
                id="link-source"
                value={draft.source}
                onChange={(event) => setDraft({ ...draft, source: Number(event.target.value) })}
                options={jobs.map((job) => ({ label: jobLabel(job.id), value: job.id }))}
              />
            </FormItem>
            <FormItem label={t("jobLinks.condition")} htmlFor="link-condition">
              <Select
                id="link-condition"
                value={draft.condition}
                onChange={(event) => setDraft({ ...draft, condition: event.target.value as LinkRule["condition"] })}
                options={[
                  { label: t("jobLinks.finished"), value: "finished" },
                  { label: t("jobLinks.success"), value: "success" },
                ]}
              />
            </FormItem>
            <FormItem label={t("jobLinks.delayMinutes")} htmlFor="link-minutes">
              <Input
                id="link-minutes"
                type="number"
                min={0}
                value={draft.minutes}
                onChange={(event) => setDraft({ ...draft, minutes: Number(event.target.value) })}
              />
            </FormItem>
            <FormItem label={t("jobLinks.targets")} required error={errors.targets}>
              <div className="stack">
                {jobs
                  .filter((job) => job.id !== draft.source)
                  .map((job) => (
                    <Checkbox
                      key={job.id}
                      checked={draft.targets.includes(job.id)}
                      label={jobLabel(job.id)}
                      onChange={(checked) =>
                        setDraft({
                          ...draft,
                          targets: checked ? [...draft.targets, job.id] : draft.targets.filter((id) => id !== job.id),
                        })
                      }
                    />
                  ))}
              </div>
            </FormItem>
          </Form>
          <div className="row row--end">
            <Button onClick={() => setEditing(false)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={busy} onClick={submit}>
              {t("common.save")}
            </Button>
          </div>
        </div>
      ) : null}

      {rules.length ? (
        <table className="ui-table" style={{ marginTop: 12 }}>
          <thead>
            <tr>
              <th scope="col">{t("jobLinks.source")}</th>
              <th scope="col">{t("jobLinks.targets")}</th>
              <th scope="col">{t("jobLinks.condition")}</th>
              <th scope="col">{t("common.operate")}</th>
            </tr>
          </thead>
          <tbody>
            {rules.map((rule) => (
              <tr key={rule.id ?? `${rule.source}-${rule.targets.join("-")}`}>
                <td>{jobLabel(rule.source)}</td>
                <td>{rule.targets.map(jobLabel).join(", ")}</td>
                <td>
                  {rule.condition === "success" ? t("jobLinks.success") : t("jobLinks.finished")}
                  {Number(rule.minutes) > 0 ? ` · ${rule.minutes}${t("jobLinks.minutesUnit")}` : ""}
                </td>
                <td>
                  <div className="row">
                    <Button size="small" onClick={() => startEdit(rule)}>
                      {t("jobLinks.edit")}
                    </Button>
                    <Button size="small" variant="danger" onClick={() => remove(rule)}>
                      {t("common.delete")}
                    </Button>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : null}
    </Dialog>
  );
}
