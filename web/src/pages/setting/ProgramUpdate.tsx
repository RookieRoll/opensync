import { useCallback, useEffect, useRef, useState } from "react";

import { getUpdateInfo, uploadProgram } from "@/api/update";
import { formatByteSize } from "@/utils/programUpdate";
import { Alert, Button, Upload, confirm, message } from "@/ui";
import { t } from "@/i18n";

interface UpdateInfo {
  architecture?: string;
  target?: string;
  version?: string;
  supported?: boolean;
  manualSupported?: boolean;
  mode?: "executable" | "unsupported";
  maxBytes?: number;
  container?: boolean;
  result?: Record<string, any>;
}

export function ProgramUpdate() {
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [busy, setBusy] = useState(false);
  const [state, setState] = useState<Record<string, any> | null>(null);
  const pollTimer = useRef<number | null>(null);

  const pollController = useRef<AbortController | null>(null);

  const poll = useCallback((id: string) => {
    pollController.current?.abort();
    if (pollTimer.current) window.clearTimeout(pollTimer.current);
    const controller = new AbortController();
    pollController.current = controller;
    const deadline = Date.now() + 180000;
    const tick = async () => {
      if (controller.signal.aborted) return;
      try {
        const { data } = await getUpdateInfo(controller.signal);
        const receipt = (data as UpdateInfo)?.result;
        if (receipt?.id === id && ["started", "rollback"].includes(receipt.status)) {
          setState({ phase: receipt.status });
          return;
        }
      } catch {
        // The HTTP server goes away briefly during a restart.
      }
      if (controller.signal.aborted) return;
      if (Date.now() >= deadline) {
        setState({ phase: "unknown" });
        return;
      }
      pollTimer.current = window.setTimeout(tick, 2000);
    };
    pollTimer.current = window.setTimeout(tick, 1000);
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    async function load() {
      try {
        const response = await getUpdateInfo(controller.signal);
        const deployment = response.data as UpdateInfo;
        setInfo(deployment);
      } catch {
        /* reported globally */
      }
    }
    void load();
    return () => {
      controller.abort();
      pollController.current?.abort();
      if (pollTimer.current) window.clearTimeout(pollTimer.current);
    };
  }, [poll]);

  const upload = async (file: File) => {
    if (info?.maxBytes && file.size > info.maxBytes) {
      message.error(t("programUpdate.fileSize"));
      return;
    }
    const ok = await confirm({
      title: t("programUpdate.confirmTitle"),
      message: t("programUpdate.confirm", { name: file.name }),
      confirmText: t("programUpdate.install"),
      cancelText: t("common.cancel"),
    });
    if (!ok) return;
    setBusy(true);
    try {
      const { data } = await uploadProgram(file);
      setState({ phase: "restarting" });
      poll((data as { id: string }).id);
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="card">
      <h2 className="card__title">{t("setting.goToProgramUpdate")}</h2>
      <p className="muted small">
        {t("programUpdate.version", { version: info?.version ?? "--" })}
        {info?.container ? ` · ${t("programUpdate.container")}` : ""}
      </p>
      {info?.mode === "unsupported" ? <Alert variant="warning">{t("programUpdate.unsupported")}</Alert> : null}

      <div className="row" style={{ marginBottom: 12 }}>
        <a href="https://github.com/RookieRoll/opensync/releases" target="_blank" rel="noreferrer noopener">
          {t("programUpdate.source")}
        </a>
      </div>

      {info?.manualSupported ? (
        <div style={{ marginTop: 12 }}>
          <Alert variant="warning">{t("programUpdate.source")}</Alert>
          <Upload
            label={t("programUpdate.select")}
            hint={t("programUpdate.hint")}
            onFile={upload}
            disabled={busy || state?.phase === "restarting"}
          />
        </div>
      ) : null}

      {state?.phase === "restarting" ? <Alert variant="info">{t("programUpdate.restarting")}</Alert> : null}
      {state?.phase === "unknown" ? <Alert variant="warning">{t("programUpdate.unknown")}</Alert> : null}
      {state?.phase === "started" ? (
        <Alert variant="success" title={t("programUpdate.started")}>
          <Button size="small" onClick={() => window.location.reload()}>
            {t("programUpdate.reload")}
          </Button>
        </Alert>
      ) : null}
      {state?.phase === "rollback" ? <Alert variant="error">{t("programUpdate.rollback")}</Alert> : null}
      {info?.maxBytes ? <p className="muted small">{formatByteSize(info.maxBytes)}</p> : null}
    </div>
  );
}
