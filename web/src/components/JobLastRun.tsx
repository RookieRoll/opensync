import taskStatus from "@/utils/taskStatus";
import { formatDuration, parseSize, parseTime } from "@/utils/utils";
import { Tag } from "@/ui";
import { t } from "@/i18n";

export interface LastTask {
  status?: number;
  allNum?: number;
  successNum?: number;
  failNum?: number;
  runTime?: number;
  createTime?: number;
  duration?: number | null;
  successFileNum?: number;
  successFileSize?: number;
  failFileSize?: number;
}

/** Last run summary of a job, mirroring the frozen jobLastRun card. */
export function JobLastRun({ task }: { task?: LastTask | null }) {
  if (!task) {
    return <p className="muted small">{t("home.noLastRun")}</p>;
  }
  const total = Math.max(0, Number(task.allNum) || 0);
  const success = Math.max(0, Number(task.successNum) || 0);
  const failed = Math.max(0, Number(task.failNum) || 0);
  const status = Number(task.status ?? 0);
  const noNeedSync = status === 2 && total === 0;
  const statusText = noNeedSync ? t("task.noNeedSync") : taskStatus(status);
  const successRate = total === 0 ? "--" : `${success}/${total} (${Math.round((success / total) * 100)}%)`;

  return (
    <div className="job-last-run">
      <div className="row" style={{ marginBottom: 6 }}>
        <Tag variant={status === 2 ? "success" : status >= 7 ? "danger" : "info"}>{statusText}</Tag>
        <span className="small muted">
          {t("home.executionTime")}: {parseTime(task.runTime || task.createTime) || "--"}
        </span>
      </div>
      <div className="job-last-run__grid">
        <Field label={t("home.duration")} value={task.duration == null ? "--" : formatDuration(task.duration, t)} />
        <Field label={t("home.successRate")} value={successRate} />
        <Field
          label={t("task.success")}
          value={`${t("taskDetail.mobileItemCount", { count: task.successFileNum ?? 0 })} · ${parseSize(task.successFileSize ?? 0)}`}
        />
        {failed > 0 ? (
          <Field label={t("task.fail")} value={`${failed} · ${parseSize(task.failFileSize ?? 0)}`} danger />
        ) : null}
      </div>
    </div>
  );
}

function Field({ label, value, danger }: { label: string; value: string; danger?: boolean }) {
  return (
    <div>
      <div className="small muted">{label}</div>
      <div className={danger ? "ui-form-error" : undefined} style={{ margin: 0 }}>
        {value}
      </div>
    </div>
  );
}
