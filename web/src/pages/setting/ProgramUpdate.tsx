import { useCallback, useEffect, useRef, useState } from "react";

import { checkUpdate, getOnlineUpdateState, getReleases, getUpdateInfo, startOnlineUpdate, uploadProgram } from "@/api/update";
import { buildVersionOptions, compareVersions, formatByteSize, formatSourceLabel, parseVersion } from "@/utils/programUpdate";
import { Alert, Button, Form, FormItem, Select, Tag, Upload, confirm, message } from "@/ui";
import { t } from "@/i18n";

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

interface Release {
  version: string;
  prerelease?: boolean;
  assets?: Array<{ name: string; url: string; size?: number; digest?: string }>;
}

export function ProgramUpdate() {
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [releases, setReleases] = useState<Release[]>([]);
  const [selectedVersion, setSelectedVersion] = useState("latest");
  const [selectedSource, setSelectedSource] = useState("");
  const [checking, setChecking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [state, setState] = useState<Record<string, any> | null>(null);
  const [latest, setLatest] = useState<string>("");
  const pollTimer = useRef<number | null>(null);

  const loadInfo = useCallback(async () => {
    try {
      const res = await getUpdateInfo();
      setInfo((res.data as UpdateInfo) ?? null);
    } catch {
      /* reported globally */
    }
  }, []);

  useEffect(() => {
    void loadInfo();
    return () => {
      if (pollTimer.current) window.clearTimeout(pollTimer.current);
    };
  }, [loadInfo]);

  const stopPolling = () => {
    if (pollTimer.current) window.clearTimeout(pollTimer.current);
    pollTimer.current = null;
  };

  const poll = useCallback(() => {
    stopPolling();
    const tick = async () => {
      try {
        const res = await getOnlineUpdateState();
        const data = (res.data as Record<string, any>) ?? {};
        setState(data);
        if (data.phase && ["started", "rollback", "failed", "complete"].includes(String(data.phase))) {
          return;
        }
      } catch {
        /* reported globally */
      }
      pollTimer.current = window.setTimeout(tick, 2000);
    };
    pollTimer.current = window.setTimeout(tick, 1000);
  }, []);

  const check = async () => {
    setChecking(true);
    try {
      const res = await checkUpdate();
      const data = (res.data as Record<string, any>) ?? {};
      setLatest(String(data.version ?? data.latest ?? ""));
      const currentVersion = String(info?.version ?? "");
      const comparison = Number(compareVersions(String(data.version ?? ""), currentVersion) ?? 0);
      if (data.version && currentVersion && comparison > 0) {
        message.success(t("setting.updateAvailableTitle", { latest: data.version }));
      } else {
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
      const list = ((res.data as any)?.releases ?? res.data ?? []) as Release[];
      setReleases(list);
      const sources = (list.find((item) => item.version === selectedVersion)?.assets ?? []).map((asset) => asset.url);
      setSelectedSource(sources[0] ?? "");
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const startOnline = async () => {
    if (!selectedVersion || selectedVersion === "latest") {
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
      await startOnlineUpdate({ version: selectedVersion, source: selectedSource || undefined });
      poll();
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
      await uploadProgram(file);
      poll();
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const versionOptions = releases.length
    ? buildVersionOptions(releases as any, info?.version ?? "", {}).map((option: any) => ({
        label: option.prerelease ? `${option.version} (DEV)` : option.version,
        value: option.version,
      }))
    : [{ label: t("programUpdate.latestStable"), value: "latest" }];

  const currentRelease = releases.find((release) => release.version === selectedVersion);
  const sourceOptions = (currentRelease?.assets ?? []).map((asset) => ({
    label: formatSourceLabel({ url: asset.url, name: asset.name }, "zh-CN"),
    value: asset.url,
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
              <Select id="update-source" value={selectedSource} onChange={(event) => setSelectedSource(event.target.value)} options={sourceOptions} />
            </FormItem>
          ) : null}
          <div className="row">
            <Button variant="primary" loading={busy} onClick={startOnline}>
              {t("programUpdate.install")}
            </Button>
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
            disabled={busy}
          />
        </div>
      ) : null}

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
