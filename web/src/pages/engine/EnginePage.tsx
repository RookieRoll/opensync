import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { ApiError } from "@/api/client";
import {
  openListDelete,
  openListGet,
  openListGetPath,
  openListCreateDirectory,
  openListPost,
  openListPut,
  storageDelete,
  storageGet,
  storageLocalBrowse,
  storagePost,
  storagePut,
  storageSmbDiscover,
  storageSmbShares,
  storageSftpTest,
  storageFolder,
} from "@/api/job";
import { Alert, Button, Dialog, Icon, Empty, Form, FormItem, Input, Select, Switch, Table, Tag, confirm, focusFirstInvalid, message, type Column } from "@/ui";
import { t } from "@/i18n";
import { PathPicker } from "@/components/PathPicker";
import { joinRemotePath, normalizeRemoteRoot } from "@/utils/remoteFolderPicker";

interface OpenListEngine {
  id: number;
  engineType?: string;
  displayName?: string;
  remark?: string;
  url?: string;
  userName?: string;
  directoryCount?: number;
  copyConcurrency?: number;
}

interface Mount {
  id: number;
  engineId: number;
  name: string;
  driverType: string;
  copyConcurrency?: number;
  cacheDays?: number;
  config?: Record<string, any>;
  secretState?: Record<string, boolean>;
}

const DRIVERS = ["local", "smb", "ftp", "sftp", "crypt"] as const;

const driverDefaults = (driverType: string): Record<string, any> =>
  ({
    local: { root_path: "" },
    smb: { host: "", port: 445, share: "", root_path: "", domain: "", username: "", password: "" },
    ftp: { host: "", port: 21, root_path: "", username: "", password: "", passive: true, tls: false },
    sftp: {
      host: "",
      port: 22,
      username: "",
      root_path: "/",
      timeout: 30,
      auth_type: "password",
      password: "",
      private_key: "",
      private_key_passphrase: "",
      host_key_fingerprint: "",
    },
    crypt: { target_mount_id: null, target_path: "/", encryption_key: "", encrypt_dir_names: false },
  })[driverType] ?? {};

const driverLabel = (driverType: string) => t(`engine.drivers.${driverType}`);
interface LocalFolder { name: string; path: string }

export default function EnginePage() {
  const [engines, setEngines] = useState<OpenListEngine[]>([]);
  const [engineForm, setEngineForm] = useState<{ id?: number; remark: string; url: string; token: string } | null>(null);
  const [engineErrors, setEngineErrors] = useState<Record<string, string | undefined>>({});
  const [mounts, setMounts] = useState<Mount[]>([]);
  const [mountsOpen, setMountsOpen] = useState(false);
  const [currentEngine, setCurrentEngine] = useState<OpenListEngine | null>(null);
  const [mountForm, setMountForm] = useState<Mount | null>(null);
  const [mountErrors, setMountErrors] = useState<Record<string, string | undefined>>({});
  const [concurrency, setConcurrency] = useState<{ id: number; value: number; name?: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [browseOpen, setBrowseOpen] = useState(false);
  const [browseError, setBrowseError] = useState("");
  const browseRequest = useRef<AbortController | null>(null);
  const [browseRoot, setBrowseRoot] = useState<{ path: string; directories: LocalFolder[]; roots: LocalFolder[]; parent: string | null; canSelect: boolean }>({
    path: "",
    directories: [],
    roots: [],
    parent: null,
    canSelect: false,
  });
  const [smbDevices, setSmbDevices] = useState<Array<{ address: string; name: string }>>([]);
  const [smbDevicesOpen, setSmbDevicesOpen] = useState(false);
  const [smbSharesOpen, setSmbSharesOpen] = useState(false);
  const [remoteBase, setRemoteBase] = useState<string | null>(null);
  const [cryptPickerOpen, setCryptPickerOpen] = useState(false);
  const [smbShares, setSmbShares] = useState<string[]>([]);
  const [sftpTestResult, setSftpTestResult] = useState("");

  const loadEngines = useCallback(async () => {
    try {
      const res = await openListGet();
      setEngines((res.data as OpenListEngine[]) ?? []);
    } catch {
      /* reported globally */
    }
  }, []);

  useEffect(() => {
    void loadEngines();
  }, [loadEngines]);

  useEffect(() => () => browseRequest.current?.abort(), []);

  const loadMounts = useCallback(async (engineId: number) => {
    try {
      const res = await storageGet(engineId);
      setMounts((res.data as Mount[]) ?? []);
    } catch {
      /* reported globally */
    }
  }, []);

  const openMounts = async (engine: OpenListEngine) => {
    setCurrentEngine(engine);
    setMountsOpen(true);
    setMounts([]);
    await loadMounts(engine.id);
  };

  const isTaoSync = (engine: OpenListEngine) => engine.engineType === "taosync";

  const submitEngine = async () => {
    if (!engineForm) return;
    const next: Record<string, string | undefined> = {};
    if (!engineForm.url.trim()) next.url = t("engine.addressRule");
    if (!engineForm.id && !engineForm.token.trim()) next.token = t("engine.tokenRule");
    setEngineErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid({ url: "engine-url", token: "engine-token" }, next);
      return;
    }
    setBusy(true);
    try {
      const payload: Record<string, unknown> = { remark: engineForm.remark, url: engineForm.url.trim() };
      if (engineForm.id) {
        payload.id = engineForm.id;
        if (engineForm.token) payload.token = engineForm.token;
        await openListPut(payload);
      } else {
        payload.token = engineForm.token;
        await openListPost(payload);
      }
      message.success(t("common.success"));
      setEngineForm(null);
      await loadEngines();
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const removeEngine = async (engine: OpenListEngine) => {
    const ok = await confirm({ title: t("common.tips"), message: t("engine.deleteConfirm", { name: engine.remark ?? engine.url ?? "" }), danger: true, confirmText: t("common.delete"), cancelText: t("common.cancel") });
    if (!ok) return;
    try {
      const res = await openListDelete(engine.id);
      message.success(res.msg);
      await loadEngines();
    } catch {
      /* reported globally */
    }
  };

  const submitConcurrency = async () => {
    if (!concurrency) return;
    setBusy(true);
    try {
      if (concurrency.name) {
        await storagePut({ id: concurrency.id, copyConcurrency: concurrency.value });
        if (currentEngine) await loadMounts(currentEngine.id);
      } else {
        await openListPut({ id: concurrency.id, copyConcurrency: concurrency.value });
        await loadEngines();
      }
      message.success(t("common.success"));
      setConcurrency(null);
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const closeLocalBrowser = () => {
    browseRequest.current?.abort();
    setBrowseOpen(false);
  };

  const closeMountForm = () => {
    closeLocalBrowser();
    setMountForm(null);
  };

  const openMountForm = (mount: Mount | null) => {
    closeLocalBrowser();
    setMountErrors({});
    setSftpTestResult("");
    if (!currentEngine) return;
    if (mount) {
      setMountForm({
        ...mount,
        config: { ...driverDefaults(mount.driverType), ...(mount.config ?? {}), ...(mount.driverType === "crypt" ? { encryption_key: "" } : {}) },
      });
    } else {
      setMountForm({ id: 0, engineId: currentEngine.id, name: "", driverType: "local", copyConcurrency: 5, cacheDays: 30, config: driverDefaults("local") });
    }
  };

  const submitMount = async () => {
    if (!mountForm) return;
    const next: Record<string, string | undefined> = {};
    if (!mountForm.name.trim()) next.name = t("engine.mountNameRule");
    const config = mountForm.config ?? {};
    if (mountForm.driverType !== "crypt" && mountForm.driverType !== "local" && !String(config.host ?? "").trim()) {
      next.host = t("engine.hostRule");
    }
    if (mountForm.driverType === "local" && !String(config.root_path ?? "").trim()) {
      next.root_path = t("engine.rootPathRule");
    }
    if (mountForm.driverType === "crypt") {
      if (!config.target_mount_id) next.target_mount_id = t("engine.cryptTargetRule");
    }
    setMountErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid({ name: "mount-name", host: "mount-host", root_path: "mount-root", target_mount_id: "mount-crypt-target" }, next);
      return;
    }
    setBusy(true);
    try {
      const payload: Record<string, unknown> = {
        name: mountForm.name.trim(),
        engineId: mountForm.engineId,
        driverType: mountForm.driverType,
        copyConcurrency: mountForm.copyConcurrency ?? 5,
        cacheDays: mountForm.cacheDays ?? 30,
        config,
      };
      if (mountForm.id) {
        payload.id = mountForm.id;
        await storagePut(payload);
      } else {
        await storagePost(payload);
      }
      message.success(t("common.success"));
      closeMountForm();
      await loadMounts(mountForm.engineId);
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const removeMount = async (mount: Mount) => {
    const ok = await confirm({ title: t("common.tips"), message: t("engine.mountDeleteConfirm", { name: mount.name }), danger: true, confirmText: t("common.delete"), cancelText: t("common.cancel") });
    if (!ok) return;
    try {
      const res = await storageDelete(mount.id);
      message.success(res.msg);
      if (currentEngine) await loadMounts(currentEngine.id);
    } catch {
      /* reported globally */
    }
  };

  const browseLocal = async (path?: string, fromField = false) => {
    browseRequest.current?.abort();
    const controller = new AbortController();
    browseRequest.current = controller;
    const { signal } = controller;
    setBrowseError("");
    try {
      const res = await storageLocalBrowse(path, signal).catch(error => {
        if (signal.aborted || !fromField || !path || !(error instanceof ApiError) || error.code === 401) throw error;
        setBrowseError(error.message);
        return storageLocalBrowse(undefined, signal);
      });
      if (signal.aborted) return;
      setBrowseRoot({
        path: res.data?.path ?? "",
        directories: res.data?.directories ?? [],
        roots: res.data?.roots ?? [],
        parent: res.data?.parent ?? null,
        canSelect: res.data?.canSelect === true,
      });
      setBrowseOpen(true);
    } catch (error) {
      if (signal.aborted || !(error instanceof ApiError) || error.code === 401) return;
      if (fromField) setMountErrors(current => ({ ...current, root_path: error.message }));
      else setBrowseError(error.message);
    } finally {
      if (browseRequest.current === controller) browseRequest.current = null;
    }
  };

  const discoverSmb = async () => {
    try {
      const res = await storageSmbDiscover();
      setSmbDevices(res.data?.devices ?? []);
      setSmbDevicesOpen(true);
    } catch {
      /* reported globally */
    }
  };

  const discoverSmbShares = async (host: string) => {
    if (!host) return;
    try {
      const res = await storageSmbShares({ engineId: mountForm?.engineId, mountId: mountForm?.id || undefined, config: { ...mountForm?.config, host } });
      setSmbShares(res.data?.shares ?? []);
      setSmbSharesOpen(true);
    } catch {
      /* reported globally */
    }
  };

  const testSftp = async () => {
    if (!mountForm) return;
    setBusy(true);
    setSftpTestResult("");
    try {
      await storageSftpTest({ action: "sftpTest", engineId: mountForm.engineId, mountId: mountForm.id || undefined, config: mountForm.config });
      setSftpTestResult(t("engine.sftpTestSuccess"));
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const config = mountForm?.config ?? {};
  const cryptTarget = mounts.find(mount => mount.id === Number(config.target_mount_id));
  const setConfig = (patch: Record<string, unknown>) => setMountForm((form) => (form ? { ...form, config: { ...form.config, ...patch } } : form));

  const renderEngineActions = (engine: OpenListEngine) => (
    <div className="row">
      {isTaoSync(engine) ? (
        <Button icon="folder" variant="primary" size="small" onClick={() => openMounts(engine)}>{t("engine.directoryManagement")}</Button>
      ) : <>
        <Button variant="text" size="small" onClick={() => setEngineForm({ id: engine.id, remark: engine.remark ?? "", url: engine.url ?? "", token: "" })}>{t("common.edit")}</Button>
        <Button icon="remove" variant="danger" size="small" onClick={() => removeEngine(engine)}>{t("common.delete")}</Button>
        <Button variant="text" size="small" onClick={() => setConcurrency({ id: engine.id, value: engine.copyConcurrency ?? 5 })}>{t("engine.copyConcurrency")}</Button>
      </>}
    </div>
  );

  const mountOptions = useMemo(
    () => mounts.filter((mount) => mount.driverType !== "crypt").map((mount) => ({ label: mount.name, value: mount.id })),
    [mounts]
  );

  return (
    <div className="stack engines-workspace">
      <div className="page-heading"><div><h1>{t("design.enginesTitle")}</h1><p>{t("design.enginesHint")}</p></div></div>
      <div className="engine-cards">
        {engines.map((engine) => (
          <article className={isTaoSync(engine) ? "engine-card engine-card--internal" : "engine-card"} key={engine.id}>
            <div className="engine-card__heading">
              {isTaoSync(engine) ? <img className="engine-logo" src="/logo.png" width="40" height="40" alt="" /> : <Icon name="link" />}
              <div className="engine-card__info">
                <h2>{isTaoSync(engine) ? "opensync" : engine.remark || engine.userName || `#${engine.id}`}</h2>
                {isTaoSync(engine) ? <Tag variant="success">{t("engine.internal")}</Tag> : <span className="small muted">{t("engine.openlist")}</span>}
              </div>
            </div>
            <p className="engine-description">{isTaoSync(engine) ? t("design.storageDrivers") : engine.url}</p>
            <div className="engine-card__footer">{isTaoSync(engine) ? <span className="small muted">{t("engine.directoryCount", { count: engine.directoryCount ?? 0 })}</span> : null}{renderEngineActions(engine)}</div>
          </article>
        ))}
        <button type="button" className="engine-card workspace-add-card" onClick={() => setEngineForm({ remark: "", url: "", token: "" })}>
          <Icon name="plus" />{t("engine.addOpenList")}
        </button>
      </div>

      <Dialog
        className="engine-editor-dialog"
        open={engineForm !== null}
        title={engineForm?.id ? t("common.edit") : t("engine.addOpenList")}
        onClose={() => setEngineForm(null)}
        size="md"
        footer={
          <>
            <Button onClick={() => setEngineForm(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={busy} onClick={submitEngine}>
              {t("common.confirm")}
            </Button>
          </>
        }
      >
        {engineForm ? (
          <Form>
            <FormItem label={t("engine.remark")} htmlFor="engine-remark">
              <Input id="engine-remark" value={engineForm.remark} placeholder={t("engine.remarkPlaceholder")} onChange={(event) => setEngineForm({ ...engineForm, remark: event.target.value })} />
            </FormItem>
            <FormItem label={t("engine.address")} htmlFor="engine-url" required error={engineErrors.url}>
              <Input id="engine-url" value={engineForm.url} placeholder={t("engine.addressPlaceholder")} invalid={Boolean(engineErrors.url)} onChange={(event) => setEngineForm({ ...engineForm, url: event.target.value })} />
            </FormItem>

            <FormItem
              label={t("engine.token")}
              htmlFor="engine-token"
              required={!engineForm.id}
              error={engineErrors.token}
            >
              <Input
                id="engine-token"
                type="password"
                autoComplete="new-password"
                value={engineForm.token}
                placeholder={engineForm.id ? t("engine.tokenPlaceholderEdit") : t("engine.tokenPlaceholderAdd")}
                invalid={Boolean(engineErrors.token)}
                onChange={(event) => setEngineForm({ ...engineForm, token: event.target.value })}
              />
            </FormItem>
          </Form>
        ) : null}
      </Dialog>

      <Dialog className="mount-list-dialog" open={mountsOpen} title={t("engine.directoryManagementTitle", { name: currentEngine?.remark || currentEngine?.displayName || "opensync" })} onClose={() => setMountsOpen(false)} size="xl" footer={<Button onClick={() => setMountsOpen(false)}>{t("common.close")}</Button>}>
        <div className="row row--between" style={{ marginBottom: 10 }}>
          <span className="muted small">{t("engine.directoryCount", { count: mounts.length })}</span>
          <Button icon="plus" variant="primary" onClick={() => openMountForm(null)}>
            {t("engine.addDirectory")}
          </Button>
        </div>
        <div className="mount-list">
          {mounts.map(mount => (
            <article className="mount-item" key={mount.id}>
              <div className="mount-main"><Icon name="folder" /><div className="mount-info">
                <div className="row"><strong>{mount.name}</strong><Tag>{t(`engine.drivers.${mount.driverType}`)}</Tag><Tag>{t("engine.copyConcurrencyValue", { count: mount.copyConcurrency ?? 5 })}</Tag></div>
                <div className="small muted">{mount.driverType === "crypt" ? mount.config?.target_path : mount.config?.root_path || "/"}</div>
              </div></div>
              <div className="row">
                <Button icon="setting" size="small" aria-label={t("engine.copyConcurrency")} title={t("engine.copyConcurrency")} onClick={() => setConcurrency({ id: mount.id, value: mount.copyConcurrency ?? 5, name: mount.name })} />
                <Button icon="edit" size="small" variant="primary" onClick={() => openMountForm(mount)}>{t("common.edit")}</Button>
                <Button icon="remove" size="small" variant="danger" onClick={() => removeMount(mount)}>{t("common.delete")}</Button>
              </div>
            </article>
          ))}
          {!mounts.length ? <Empty>{t("engine.directoryEmpty")}</Empty> : null}
        </div>
      </Dialog>

      <Dialog
        className="mount-editor-dialog"
        open={mountForm !== null}
        title={mountForm?.id ? t("engine.editDirectory") : t("engine.addDirectory")}
        onClose={closeMountForm}
        size="lg"
        footer={
          <>
            <Button onClick={closeMountForm}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={busy} onClick={submitMount}>
              {t("common.save")}
            </Button>
          </>
        }
      >
        {mountForm ? (
          <Form>
            <FormItem label={t("engine.mountName")} htmlFor="mount-name" required error={mountErrors.name}>
              <Input id="mount-name" disabled={Boolean(mountForm.id)} value={mountForm.name} placeholder={t("engine.mountNamePlaceholder")} invalid={Boolean(mountErrors.name)} onChange={(event) => setMountForm({ ...mountForm, name: event.target.value })} />
            </FormItem>
            <FormItem label={t("engine.driverType")} htmlFor="mount-driver" required>
              <Select
                id="mount-driver"
                disabled={Boolean(mountForm.id)}
                value={mountForm.driverType}
                onChange={(event) => {
                  closeLocalBrowser();
                  setMountForm({ ...mountForm, driverType: event.target.value, config: driverDefaults(event.target.value) });
                }}
                options={DRIVERS.map((driver) => ({ label: driverLabel(driver), value: driver }))}
              />
            </FormItem>

            <FormItem label={t("engine.copyConcurrency")} htmlFor="mount-concurrency">
              <Input id="mount-concurrency" type="number" min={1} value={mountForm.copyConcurrency ?? 5} onChange={(event) => setMountForm({ ...mountForm, copyConcurrency: Number(event.target.value) })} />
            </FormItem>
            <FormItem label={<span title={t("engine.cacheDaysHint")}>{t("engine.cacheDays")}</span>} htmlFor="mount-cache-days">
              <Input id="mount-cache-days" type="number" min={-1} value={mountForm.cacheDays ?? 30} onChange={(event) => setMountForm({ ...mountForm, cacheDays: Number(event.target.value) })} />
            </FormItem>

            {mountForm.driverType === "crypt" ? (
              <>
                <FormItem label={t("engine.cryptTarget")} htmlFor="mount-crypt-target" required error={mountErrors.target_mount_id}>
                  <Select
                    id="mount-crypt-target"
                    disabled={Boolean(mountForm.id)}
                    value={config.target_mount_id ?? ""}
                    placeholder={t(mountOptions.length ? "engine.select" : "engine.cryptNoTargets")}
                    onChange={(event) => setConfig({ target_mount_id: Number(event.target.value), target_path: "/" })}
                    options={mountOptions}
                  />
                </FormItem>
                <FormItem label={t("engine.cryptFolder")} htmlFor="mount-crypt-path">
                  <div className="input-with-action"><Input id="mount-crypt-path" disabled={Boolean(mountForm.id)} readOnly value={config.target_path ?? "/"} onClick={() => { if (cryptTarget) setCryptPickerOpen(true); }} /><Button icon="folder" disabled={Boolean(mountForm.id) || !cryptTarget} aria-label={t("pathSelect.title")} title={t("pathSelect.title")} onClick={() => setCryptPickerOpen(true)} /></div>
                </FormItem>
                <FormItem label={t("engine.cryptKey")} htmlFor="mount-crypt-key" required error={mountErrors.encryption_key}>
                  <Input
                    id="mount-crypt-key"
                    disabled={Boolean(mountForm.id)}
                    type="password"
                    autoComplete="new-password"
                    value={config.encryption_key ?? ""}
                    placeholder={mountForm.id ? t("engine.cryptKeySaved") : ""}
                    onChange={(event) => setConfig({ encryption_key: event.target.value })}
                  />
                </FormItem>
                <FormItem label={t("engine.cryptDirNames")} htmlFor="mount-crypt-names">
                  <Switch id="mount-crypt-names" disabled={Boolean(mountForm.id)} label={t("engine.cryptDirNames")} checked={Boolean(config.encrypt_dir_names)} onChange={(checked) => setConfig({ encrypt_dir_names: checked })} />
                </FormItem>
                <div className="form-span-2 crypt-warnings"><Alert variant="warning">{t("engine.cryptWarning")}</Alert><Alert variant="error">{t("engine.cryptKeyLossWarning")}</Alert>{mountForm.id ? <p className="ui-form-hint">{t("engine.cryptLocked")}</p> : null}</div>
              </>
            ) : null}

            {mountForm.driverType === "local" ? (
              <FormItem className="form-span-2" label={t("engine.rootPath")} htmlFor="mount-root" required error={mountErrors.root_path}>
                <div className="input-with-action">
                  <Input id="mount-root" value={config.root_path ?? ""} placeholder={t("engine.localRootPlaceholder")} invalid={Boolean(mountErrors.root_path)} aria-describedby={mountErrors.root_path ? "mount-root-error" : undefined} onChange={(event) => {
                    browseRequest.current?.abort();
                    setConfig({ root_path: event.target.value });
                    setMountErrors(current => ({ ...current, root_path: undefined }));
                  }} />
                  <Button icon="folder" aria-label={t("engine.browseLocalDirectory")} title={t("engine.browseLocalDirectory")} onClick={() => browseLocal(config.root_path || undefined, true)} />
                </div>
              </FormItem>
            ) : null}

            {["smb", "ftp", "sftp"].includes(mountForm.driverType) ? <>
              <FormItem label={t("engine.host")} htmlFor="mount-host" required error={mountErrors.host}>
                <div className="input-with-action"><Input id="mount-host" value={config.host ?? ""} placeholder={t("engine.hostPlaceholder")} onChange={event => setConfig({ host: event.target.value })} />{mountForm.driverType === "smb" ? <Button icon="search" aria-label={t("engine.scanSmbDevices")} title={t("engine.scanSmbDevices")} onClick={discoverSmb} /> : null}</div>
              </FormItem>
              <FormItem label={t("engine.port")} htmlFor="mount-port"><Input id="mount-port" type="number" value={config.port ?? ""} onChange={event => setConfig({ port: Number(event.target.value) })} /></FormItem>
              {mountForm.driverType === "smb" ? <FormItem label={t("engine.share")} htmlFor="mount-share" required><div className="input-with-action"><Input id="mount-share" value={config.share ?? ""} placeholder={t("engine.sharePlaceholder")} onChange={event => setConfig({ share: event.target.value })} /><Button icon="search" disabled={!config.host} aria-label={t("engine.scanSmbShares")} title={t("engine.scanSmbShares")} onClick={() => discoverSmbShares(config.host)} /></div></FormItem> : null}
              {mountForm.driverType === "sftp" ? <FormItem label={t("engine.username")} htmlFor="mount-username" required><Input id="mount-username" autoComplete="username" value={config.username ?? ""} placeholder={t("engine.usernamePlaceholder")} onChange={event => setConfig({ username: event.target.value })} /></FormItem> : null}
              <FormItem label={t("engine.rootPath")} htmlFor="mount-remote-root"><div className="input-with-action"><Input id="mount-remote-root" value={config.root_path ?? ""} placeholder={t("engine.remoteRootPlaceholder")} onChange={event => setConfig({ root_path: event.target.value })} /><Button icon="folder" aria-label={t("pathSelect.title")} title={t("pathSelect.title")} disabled={!config.host || (mountForm.driverType === "smb" && !config.share)} onClick={() => setRemoteBase(normalizeRemoteRoot(config.root_path))} /></div></FormItem>
              {mountForm.driverType === "smb" ? <FormItem label={t("engine.domain")} htmlFor="mount-domain"><Input id="mount-domain" value={config.domain ?? ""} placeholder={t("engine.optional")} onChange={event => setConfig({ domain: event.target.value })} /></FormItem> : null}
              {mountForm.driverType !== "sftp" ? <FormItem label={t("engine.username")} htmlFor="mount-username"><Input id="mount-username" autoComplete="username" value={config.username ?? ""} placeholder={t(mountForm.driverType === "ftp" ? "engine.anonymousPlaceholder" : "engine.optional")} onChange={event => setConfig({ username: event.target.value })} /></FormItem> : null}
              {mountForm.driverType === "sftp" ? <>
                <FormItem label={t("engine.authenticationMethod")}><div className="segmented-controls" role="group" aria-label={t("engine.authenticationMethod")}>{["password", "private_key"].map(value => <Button key={value} variant={(config.auth_type || "password") === value ? "primary" : "default"} aria-pressed={(config.auth_type || "password") === value} onClick={() => setConfig({ auth_type: value })}>{t(value === "password" ? "engine.passwordAuthentication" : "engine.privateKeyAuthentication")}</Button>)}</div></FormItem>
                <FormItem label={t("engine.connectionTimeout")} htmlFor="mount-timeout"><Input id="mount-timeout" type="number" value={config.timeout ?? 30} onChange={event => setConfig({ timeout: Number(event.target.value) })} /></FormItem>
              </> : null}
              {mountForm.driverType !== "sftp" || (config.auth_type || "password") === "password" ? <FormItem className="form-span-2" label={t("engine.password")} htmlFor="mount-password"><Input id="mount-password" type="password" autoComplete="new-password" value={config.password ?? ""} placeholder={t(mountForm.id ? "engine.secretPlaceholderEdit" : mountForm.driverType === "sftp" ? "engine.passwordPlaceholder" : "engine.optional")} onChange={event => setConfig({ password: event.target.value })} /></FormItem> : <>
                <FormItem className="form-span-2" label={t("engine.privateKey")} htmlFor="mount-private-key"><textarea id="mount-private-key" className="ui-input ui-textarea" rows={6} value={config.private_key ?? ""} placeholder={t(mountForm.id ? "engine.secretPlaceholderEdit" : "engine.privateKeyPlaceholder")} onChange={event => setConfig({ private_key: event.target.value })} /></FormItem>
                <FormItem className="form-span-2" label={t("engine.privateKeyPassphrase")} htmlFor="mount-key-passphrase"><Input id="mount-key-passphrase" type="password" autoComplete="new-password" value={config.private_key_passphrase ?? ""} onChange={event => setConfig({ private_key_passphrase: event.target.value })} /></FormItem>
              </>}
              {mountForm.driverType === "ftp" ? <>
                <FormItem label={t("engine.passiveMode")}><Switch label={t("engine.passiveMode")} checked={Boolean(config.passive)} onChange={checked => setConfig({ passive: checked })} /></FormItem>
                <FormItem label={t("engine.tls")}><Switch label={t("engine.tls")} checked={Boolean(config.tls)} onChange={checked => setConfig({ tls: checked })} /></FormItem>
              </> : null}
              {mountForm.driverType === "sftp" ? <>
                <div className="row form-span-2 sftp-test-actions"><Button icon="link" loading={busy} disabled={!config.host || !config.username || (!mountForm.id && !(config.auth_type === "private_key" ? config.private_key : config.password))} onClick={testSftp}>{t("engine.testSftpConnection")}</Button>{sftpTestResult ? <Tag variant="success">{sftpTestResult}</Tag> : null}</div>
                <FormItem className="form-span-2" label={t("engine.hostKeyFingerprint")} htmlFor="mount-fingerprint"><Input id="mount-fingerprint" value={config.host_key_fingerprint ?? ""} placeholder={t("engine.hostKeyFingerprintPlaceholder")} onChange={event => setConfig({ host_key_fingerprint: event.target.value })} /></FormItem>
              </> : null}
            </> : null}

          </Form>
        ) : null}
      </Dialog>


      <Dialog
        open={concurrency !== null}
        title={t("engine.copyConcurrency")}
        onClose={() => setConcurrency(null)}
        size="sm"
        footer={
          <>
            <Button onClick={() => setConcurrency(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={busy} onClick={submitConcurrency}>
              {t("common.save")}
            </Button>
          </>
        }
      >
        {concurrency ? (
          <Form>
            <FormItem label={t("engine.copyConcurrency")} htmlFor="concurrency-value">
              <Input id="concurrency-value" type="number" min={1} value={concurrency.value} onChange={(event) => setConcurrency({ ...concurrency, value: Number(event.target.value) })} />
            </FormItem>
          </Form>
        ) : null}
      </Dialog>

      <PathPicker open={cryptPickerOpen} openlistId={currentEngine?.id ?? null} canCreate={!cryptTarget?.config?.read_only} onClose={() => setCryptPickerOpen(false)} onSelect={path => { setConfig({ target_path: path }); setCryptPickerOpen(false); }}
        listFolders={async path => { const prefix = `/${cryptTarget!.name}`; const res = await openListGetPath(currentEngine!.id, `${prefix}${path.endsWith("/") ? path : path + "/"}`); return (res.data ?? []).map((folder: { path: string }) => ({ label: folder.path, path: `${path.endsWith("/") ? path : path + "/"}${folder.path}/` })); }}
        makeFolder={async (path, name) => { const prefix = `/${cryptTarget!.name}`; const res = await openListCreateDirectory(currentEngine!.id, `${prefix}${path}`, name); return { label: name, path: String(res.data).slice(prefix.length) }; }} />
      <PathPicker open={remoteBase !== null} openlistId={null} canCreate={!config.read_only} onClose={() => setRemoteBase(null)} onSelect={path => { setConfig({ root_path: joinRemotePath(remoteBase || "/", path) }); setRemoteBase(null); }}
        listFolders={async path => { const res = await storageFolder({ action: "remoteBrowse", engineId: mountForm!.engineId, mountId: mountForm!.id || undefined, driverType: mountForm!.driverType, config: { ...config, root_path: remoteBase }, path }); return (res.data?.directories ?? []).map((folder: LocalFolder) => ({ label: folder.name, path: folder.path })); }}
        makeFolder={async (path, name) => { const res = await storageFolder({ action: "remoteMkdir", engineId: mountForm!.engineId, mountId: mountForm!.id || undefined, driverType: mountForm!.driverType, config: { ...config, root_path: remoteBase }, path, name }); return { label: res.data.directory.name, path: res.data.directory.path }; }} />
      <Dialog open={smbDevicesOpen} title={t("engine.smbDiscoveryTitle")} onClose={() => setSmbDevicesOpen(false)} className="discovery-dialog" footer={<Button onClick={() => setSmbDevicesOpen(false)}>{t("common.close")}</Button>}>
        <div className="row row--between"><span className="muted small">{t("engine.smbDiscoveryDescription")}</span><Button icon="refresh" onClick={discoverSmb}>{t("engine.refreshDevices")}</Button></div>
        <div className="directory-grid">{smbDevices.map(device => <Button key={device.address} icon="folder" onClick={() => { setConfig({ host: device.address }); setSmbDevicesOpen(false); }}>{device.name || device.address}</Button>)}</div>{!smbDevices.length ? <Empty>{t("engine.noSmbDevices")}</Empty> : null}
      </Dialog>
      <Dialog open={smbSharesOpen} title={t("engine.smbShareDiscoveryTitle")} onClose={() => setSmbSharesOpen(false)} className="discovery-dialog" footer={<Button onClick={() => setSmbSharesOpen(false)}>{t("common.close")}</Button>}>
        <div className="directory-grid">{smbShares.map(share => <Button key={share} icon="folder" onClick={() => { setConfig({ share }); setSmbSharesOpen(false); }}>{share}</Button>)}</div>{!smbShares.length ? <Empty>{t("engine.noSmbShares")}</Empty> : null}
      </Dialog>
      <Dialog open={browseOpen} title={t("engine.localBrowserTitle")} onClose={closeLocalBrowser} className="local-browser-dialog" footer={<>
        <Button onClick={closeLocalBrowser}>{t("common.cancel")}</Button>
        <Button variant="primary" disabled={!browseRoot.canSelect} onClick={() => {
          setConfig({ root_path: browseRoot.path });
          setMountErrors(current => ({ ...current, root_path: undefined }));
          closeLocalBrowser();
        }}>{t("engine.selectCurrentDirectory")}</Button>
      </>}>
        {browseError ? <Alert variant="error">{browseError}</Alert> : null}
        <div className="row row--between"><div className="small">{t("engine.currentDirectory")} <strong>{browseRoot.path || t("engine.diskRoots")}</strong></div><div className="row"><Button icon="up" disabled={browseRoot.parent === null} aria-label={t("engine.parentDirectory")} title={t("engine.parentDirectory")} onClick={() => browseLocal(browseRoot.parent ?? undefined)} /><Button icon="refresh" aria-label={t("engine.refreshDirectory")} title={t("engine.refreshDirectory")} onClick={() => browseLocal(browseRoot.path)} /></div></div>
        {!browseRoot.canSelect ? <p className="small muted">{t("engine.localBrowseOnly")}</p> : null}
        <h3 className="small muted">{t("engine.diskRoots")}</h3><div className="row">{browseRoot.roots.map(root => <Button key={root.path} icon="folder" onClick={() => browseLocal(root.path)}>{root.name}</Button>)}</div>
        <h3 className="small muted">{t("engine.subdirectories")}</h3><div className="directory-grid">{browseRoot.directories.map(directory => <Button key={directory.path} icon="folder" onClick={() => browseLocal(directory.path)}>{directory.name}</Button>)}</div>{!browseRoot.directories.length ? <Empty>{t("engine.noSubdirectories")}</Empty> : null}
      </Dialog>
    </div>
  );
}
