import { t } from "@/i18n";
import { Progress } from "@/ui";
import taskStatus from "@/utils/taskStatus";
export interface RunSummary {
    num?: Record<string, number>;
    duration?: number;
}
export default function TaskRunSummary({ summary, status }: {
    summary: RunSummary;
    status: number;
}) {
    const counts = summary.num ?? {};
    const total = Object.values(counts).reduce((sum, value) => sum + Number(value), 0);
    const progress = total ? Number(counts.success ?? 0) / total * 100 : 0;
    const seconds = Number(summary.duration ?? 0);
    const duration = [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, Math.floor(seconds) % 60]
        .slice(seconds >= 3600 ? 0 : 1).map(value => String(value).padStart(2, "0")).join(":");
    return <div className="task-metric-grid">
    <div className="task-metric"><span>{t("design.taskProgress")}</span><strong>{status === 0 ? taskStatus(0) : total === 0 && status === 1 ? t("current.scanningOnly") : total === 0 && status === 2 ? t("task.noNeedSync") : `${progress.toFixed(0)}%`}</strong><Progress ariaLabel={t("design.taskProgress")} percent={progress}/></div>
    <div className="task-metric"><span>{t("design.successFiles")}</span><strong>{counts.success ?? 0}</strong></div>
    <div className="task-metric"><span>{t("current.fail")}</span><strong>{counts.fail ?? 0}</strong></div>
    <div className="task-metric"><span>{t("design.executionDuration")}</span><strong>{duration}</strong></div>
  </div>;
}
