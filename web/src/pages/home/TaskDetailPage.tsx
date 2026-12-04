import { useCallback, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { jobPut } from "@/api/job";
import TaskFilesPanel, { type FilePage } from "@/components/TaskFilesPanel";
import TaskRunSummary from "@/components/TaskRunSummary";
import { Button, Tag, confirm, message } from "@/ui";
import { formatDuration, parseSize, parseTime } from "@/utils/utils";
import { averageSyncSpeed } from "@/utils/syncSpeed";
import taskStatus from "@/utils/taskStatus";
import { t } from "@/i18n";
export default function TaskDetailPage() {
    const navigate = useNavigate();
    const [params] = useSearchParams();
    const taskId = Number(params.get("taskId"));
    const [data, setData] = useState<FilePage | null>(null);
    const previous = useRef({ taskId: 0, duration: 0, done: 0, speed: 0 });
    const update = useCallback((next: FilePage | null) => {
        if (!next) {
            setData(null);
            return;
        }
        const done = (next.summary.size?.success ?? 0) + (next.summary.runningDoneSize ?? 0);
        const duration = next.summary.duration ?? 0;
        const prior = previous.current;
        const speed = prior.taskId === next.taskId && duration > prior.duration ? Math.max(0, (done - prior.done) / (duration - prior.duration)) : prior.taskId === next.taskId ? prior.speed : 0;
        previous.current = { taskId: next.taskId, duration, done, speed };
        setData({ ...next, summary: { ...next.summary, instantSpeed: speed } });
    }, []);
    const [busy, setBusy] = useState(false);
    const viewed = data?.taskId === taskId ? data : null;
    const jobId = viewed?.task?.jobId;
    const done = (viewed?.summary.size?.success ?? 0) + (viewed?.summary.runningDoneSize ?? 0);
    const remaining = (viewed?.summary.size?.wait ?? 0) + (viewed?.summary.size?.running ?? 0) - (viewed?.summary.runningDoneSize ?? 0);
    const average = viewed ? averageSyncSpeed(viewed.summary, done) : 0;
    const abort = async () => {
        if (!jobId || !(await confirm({ title: t("common.tips"), message: t("current.abortConfirm"), confirmText: t("common.confirm"), cancelText: t("common.cancel") })))
            return;
        setBusy(true);
        try {
            await jobPut({ pause: true, id: jobId, taskId, abort: true });
            message.success(t("current.abortSent"));
        }
        catch { /* reported globally */ }
        finally {
            setBusy(false);
        }
    };
    if (!taskId)
        return <div className="card"><h1>{t("taskDetail.title")}</h1><p>{t("task.noTask")}</p></div>;
    return <div className="stack task-detail-workspace task-detail-workspace--execution">
    <div className="task-page-toolbar row row--between"><Button icon="back" size="small" onClick={() => navigate(jobId ? "/home/task?jobId=" + jobId : "/home")}>{t("taskFiles.backToJob")}</Button><strong>{t("taskDetail.title")}</strong></div>
    <div className="task-status-panel"><div><div className="row"><h1>{t("taskDetail.title")} #{taskId}</h1>{viewed ? <Tag variant={viewed.status === 2 ? "success" : viewed.status >= 6 ? "danger" : "info"}>{taskStatus(viewed.status)}</Tag> : null}</div>
      <p>{t("common.createdAt")}: {parseTime(viewed?.task?.createTime) || "--"} · {t("current.startAt")}: {parseTime(viewed?.task?.runTime) || "--"}{viewed?.task?.endTime ? " · " + t("taskDetail.endTime") + ": " + parseTime(viewed.task.endTime) : ""}</p>
      {viewed?.task?.errMsg ? <p className="file-error">{viewed.task.errMsg}</p> : null}
    </div>{viewed && viewed.status < 2 && jobId ? <Button variant="danger" loading={busy} onClick={() => void abort()}>{t("current.abort")}</Button> : null}</div>
    {viewed ? <TaskRunSummary summary={viewed.summary} status={viewed.status}/> : null}
    <TaskFilesPanel key={taskId} taskId={taskId} onUpdate={update}/>
    {viewed?.active ? <details className="current-summary runtime-details"><summary>{t("design.runtimeDetails")}</summary><div className="current-metric-grid">
      <div>{t("current.currentStatus")}: {t(viewed.summary.fileRetry ? "current.retrying" : viewed.summary.scanFinish ? "current.scanDoneSyncing" : viewed.summary.firstSync == null ? "current.scanningOnly" : "current.scanningSyncing")}</div>
      <div>{t("taskFiles.transferredBytes")}: {parseSize(done)}</div>
      <div>{t("taskFiles.remainingBytes")}: {parseSize(remaining)}</div>
      <div title={t("current.speedTip")}>{t("current.avgSpeed")}: {parseSize(Math.round(average))}/s</div>
      <div>{t("current.instantSpeed")}: {parseSize(Math.round(viewed.summary.instantSpeed ?? 0))}/s</div>
      <div>{t("current.remaining")}: {average > 0 ? formatDuration(Math.floor(remaining / average), t) : "--"}</div>
    </div></details> : null}
  </div>;
}
