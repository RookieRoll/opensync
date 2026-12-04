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
    return <span className="muted small">{t("home.noLastRun")}</span>;
  }
  const total = Math.max(0, Number(task.allNum) || 0);
  const success = Math.max(0, Number(task.successNum) || 0);
  const failed = Math.max(0, Number(task.failNum) || 0);
  const status = Number(task.status ?? 0);
  const noNeedSync = status === 2 && total === 0;
  const statusText = noNeedSync ? t("task.noNeedSync") : taskStatus(status);
  const successRate = total === 0 ? "--" : `${success}/${total} (${Math.round((success / total) * 100)}%)`;

  return <span title={[
    t("home.executionTime") + ": " + (parseTime(task.runTime || task.createTime) || "--"),
    t("home.duration") + ": " + (task.duration == null ? "--" : formatDuration(task.duration, t)),
    t("home.successRate") + ": " + successRate,
    t("task.fail") + ": " + failed + " · " + parseSize(task.failFileSize ?? 0),
  ].join("\n")}><Tag variant={status === 2 ? "success" : status >= 7 ? "danger" : "info"}>{statusText}</Tag></span>;
}
