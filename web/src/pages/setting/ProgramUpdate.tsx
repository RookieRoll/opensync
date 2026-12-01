import { useCallback, useEffect, useRef, useState } from "react";

import { checkUpdate, getOnlineUpdateState, getReleases, getUpdateInfo, startOnlineUpdate, uploadProgram } from "@/api/update";
import { buildUpdateCheckFromReleases, buildSourceOptions, reconcileSelectedSource, resolveSelectedVersionEntry, buildVersionOptions, formatByteSize, formatSourceLabel, parseVersion } from "@/utils/programUpdate";
import { Alert, Button, Form, FormItem, Select, Switch, Tag, Upload, confirm, message } from "@/ui";
import { t, useLocale } from "@/i18n";

interface UpdateInfo {
  architecture?: string;
  target?: string;
  version?: string;
  supported?: boolean;
  onlineSupported?: boolean;
  manualSupported?: boolean;
  mode?: "executable" | "android" | "unsupported";
  maxBytes?: number;
  container?: boolean;
  result?: Record<string, any>;
}

interface ReleaseCatalog {
  currentVersion?: string;
  latestVersion?: string;
  hasUpdate?: boolean;
  versions?: Array<{ version: string; channel: string; sources?: Array<{ id: string; name: string }> }>;
}

export function ProgramUpdate() {
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [releases, setReleases] = useState<ReleaseCatalog | null>(null);
  const locale = useLocale();
  const [includeDev, setIncludeDev] = useState(false);
  const [selectedVersion, setSelectedVersion] = useState("latest");
  const [selectedSource, setSelectedSource] = useState("auto");
  const [checking, setChecking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [state, setState] = useState<Record<string, any> | null>(null);
  const [latest, setLatest] = useState<string>("");
  const pollTimer = useRef<number | null>(null);

  const pollController = useRef<AbortController | null>(null);

  const poll = useCallback((id: string, restarting = false) => {
    pollController.current?.abort();
    if (pollTimer.current) window.clearTimeout(pollTimer.current);
    const controller = new AbortController();
    pollController.current = controller;
    const deadline = Date.now() + 180000;
    const tick = async () => {
      if (controller.signal.aborted) return;
      try {
        if (restarting) {
          const { data } = await getUpdateInfo(controller.signal);
          const receipt = (data as UpdateInfo)?.result;
          if (receipt?.id === id && ["started", "rollback"].includes(receipt.status)) {
            setState({ phase: receipt.status });
            return;
          }
        } else {
          const { data } = await getOnlineUpdateState(controller.signal);
          const attempt = data as Record<string, any>;
          if (attempt.id && attempt.id !== id) return;
          if (attempt.phase === "failed") {
            setState(attempt);
            return;
          }
          restarting = attempt.phase === "idle" || attempt.phase === "restarting";
          setState(restarting ? { phase: "restarting" } : attempt);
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
        if (deployment.onlineSupported) {
          const response = await getReleases(controller.signal);
          const catalog = response.data as ReleaseCatalog;
          setReleases(catalog);
          setLatest(buildUpdateCheckFromReleases(catalog, deployment.version)?.latestVersion ?? "");
          const { data } = await getOnlineUpdateState(controller.signal);
          const attempt = data as Record<string, any>;
          setState(attempt);
          if (attempt.id && !["idle", "failed"].includes(attempt.phase)) poll(attempt.id, attempt.phase === "restarting");
        }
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

  const check = async () => {
    setChecking(true);
    try {
      if (info?.onlineSupported) { await loadReleases(); return; }
      const res = await checkUpdate();
      const data = (res.data as Record<string, any>) ?? {};
      setLatest(String(data.latestVersion ?? ""));
      if (data.hasUpdate && data.latestVersion) {
        message.success(t("setting.updateAvailableTitle", { latest: data.latestVersion }));
      } else if (!data.checked) {
        message.info(t("programUpdate.unknown"));
      }
    } catch {
      /* reported globally */
    } finally {
      setChecking(false);
    }
  };

  const loadReleases = async () => {
    setBusy(true);
    try {
      const res = await getReleases();
      const catalog = res.data as ReleaseCatalog;
      setReleases(catalog);
      const summary = buildUpdateCheckFromReleases(catalog, info?.version);
      setLatest(summary?.latestVersion ?? "");
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const startOnline = async () => {
    if (!resolveSelectedVersionEntry(releases, selectedVersion, info?.version, { includeDev })) {
      message.error(t("programUpdate.noVersion"));
      return;
    }
    const ok = await confirm({
      title: t("programUpdate.confirmTitle"),
      message: t("programUpdate.confirm", { name: selectedVersion }),
      confirmText: t("programUpdate.install"),
      cancelText: t("common.cancel"),
    });
    if (!ok) return;
    setBusy(true);
    try {
      const { data } = await startOnlineUpdate({ version: selectedVersion, source: sourceChoice });
      const attempt = data as Record<string, any>;
      setState(attempt);
      poll(attempt.id);
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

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
      poll((data as { id: string }).id, true);
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const options = { includeDev };
  const downloading = state?.phase === "downloading";
  const active = downloading || ["probing", "verifying", "restarting"].includes(state?.phase);
  const downloadMessage = downloading ? t(state.totalBytes ? "programUpdate.downloadingTotal" : "programUpdate.downloading", {
    source: formatSourceLabel(state.source, locale),
    loaded: formatByteSize(state.downloadedBytes),
    total: formatByteSize(state.totalBytes),
  }) : "";
  const versionOptions = buildVersionOptions(releases, info?.version, options).map(option => ({
    label: option.isLatestOption ? t("programUpdate.latestStable") : option.version,
    value: option.value,
  }));
  const sourceChoice = reconcileSelectedSource(releases, selectedVersion, selectedSource, info?.version, options);
  const sourceOptions = buildSourceOptions(releases, selectedVersion, info?.version, options).map(source => ({
    label: source.isAutoOption ? t("programUpdate.autoSource") : formatSourceLabel(source, locale),
    value: source.value,
  }));

  return (
    <div className="card">
      <h2 className="card__title">{t("setting.goToProgramUpdate")}</h2>
      <p className="muted small">
        {t("programUpdate.version", { version: info?.version ?? "--" })}
        {info?.container ? ` · ${t("programUpdate.container")}` : ""}
      </p>
      {info?.mode === "unsupported" ? <Alert variant="warning">{t("programUpdate.unsupported")}</Alert> : null}

      <div className="row" style={{ marginBottom: 12 }}>
        <Button size="small" loading={checking} onClick={check}>
          {t("programUpdate.check")}
        </Button>
        {latest ? <Tag variant="info">{t("programUpdate.latest")}: {latest}</Tag> : null}
        <Button size="small" loading={busy} onClick={loadReleases}>
          {t("programUpdate.releases")}
        </Button>
        <a href="https://github.com/dr34m-cn/taosync/releases" target="_blank" rel="noreferrer noopener">
          {t("programUpdate.source")}
        </a>
      </div>

      {info?.onlineSupported ? (
        <Form>
          <FormItem label={t("programUpdate.previewChannel")} htmlFor="update-preview">
            <Switch id="update-preview" checked={includeDev} label={t("programUpdate.previewChannel")} onChange={(next) => { setIncludeDev(next); setSelectedVersion("latest"); }} />
          </FormItem>
          <FormItem label={t("programUpdate.versionLabel")} htmlFor="update-version">
            <Select
              id="update-version"
              value={selectedVersion}
              onChange={(event) => setSelectedVersion(event.target.value)}
              options={versionOptions}
            />
          </FormItem>
          {sourceOptions.length > 1 ? (
            <FormItem label={t("programUpdate.sourceLabel")} htmlFor="update-source">
              <Select id="update-source" value={sourceChoice} onChange={(event) => setSelectedSource(event.target.value)} options={sourceOptions} />
            </FormItem>
          ) : null}
          <div className="row">
            <Button variant="primary" loading={busy} disabled={active || versionOptions.length === 0} onClick={startOnline}>
              {t("programUpdate.install")}
            </Button>
            {downloadMessage && <span role="status">{downloadMessage}</span>}
            {state?.phase === "probing" && <span role="status">{t("programUpdate.probing")}</span>}
            {state?.phase === "verifying" && <span role="status">{t("programUpdate.verifying")}</span>}
            {state?.message ? <span className="muted small">{String(state.message)}</span> : null}
          </div>
        </Form>
      ) : null}

      {info?.manualSupported ? (
        <div style={{ marginTop: 12 }}>
          <Alert variant="warning">{t("programUpdate.source")}</Alert>
          <Upload
            label={t("programUpdate.select")}
            hint={t("programUpdate.hint")}
            onFile={upload}
            disabled={busy || active}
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
      {parseVersion(info?.version ?? "") ? null : <span className="muted small">{t("programUpdate.unknown")}</span>}
    </div>
  );
}
