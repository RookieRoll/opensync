import { useCallback, useEffect, useMemo, useState } from "react";

import {
  openListDelete,
  openListGet,
  openListPost,
  openListPut,
  storageAliyunAuthPoll,
  storageAliyunAuthStart,
  storageDelete,
  storageGet,
  storageLocalBrowse,
  storagePost,
  storagePut,
  storageSmbDiscover,
  storageSmbShares,
  storageSftpTest,
} from "@/api/job";
import { Button, Dialog, Empty, Form, FormItem, Input, Select, Switch, Table, Tag, confirm, focusFirstInvalid, message, type Column } from "@/ui";
import { CloudFiles } from "./CloudFiles";
import { t } from "@/i18n";

interface OpenListEngine {
  id: number;
  engineType?: string;
  displayName?: string;
  remark?: string;
  url?: string;
  userName?: string;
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

const DRIVERS = ["local", "smb", "ftp", "sftp", "aliyun", "crypt"] as const;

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
    aliyun: { auth_mode: "service", client_id: "", client_secret: "", refresh_token: "", drive_type: "resource", root_folder_id: "root", remove_way: "trash", rapid_upload: true },
    crypt: { target_mount_id: null, target_path: "/", encryption_key: "", encrypt_dir_names: false },
  })[driverType] ?? {};

const driverLabel = (driverType: string) => driverType;

export default function EnginePage() {
  const [engines, setEngines] = useState<OpenListEngine[]>([]);
  const [engineForm, setEngineForm] = useState<{ id?: number; remark: string; url: string; token: string } | null>(null);
  const [engineErrors, setEngineErrors] = useState<Record<string, string | undefined>>({});
  const [mounts, setMounts] = useState<Mount[]>([]);
  const [mountsOpen, setMountsOpen] = useState(false);
  const [cloudMount, setCloudMount] = useState<Mount | null>(null);
  const [currentEngine, setCurrentEngine] = useState<OpenListEngine | null>(null);
  const [mountForm, setMountForm] = useState<Mount | null>(null);
  const [mountErrors, setMountErrors] = useState<Record<string, string | undefined>>({});
  const [concurrency, setConcurrency] = useState<{ id: number; value: number; name?: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [browseOpen, setBrowseOpen] = useState(false);
  const [browseRoot, setBrowseRoot] = useState<{ path: string; directories: string[]; roots: string[]; parent: string | null }>({
    path: "",
    directories: [],
    roots: [],
    parent: null,
  });
  const [smbDevices, setSmbDevices] = useState<string[]>([]);
  const [smbShares, setSmbShares] = useState<string[]>([]);
  const [sftpTestResult, setSftpTestResult] = useState("");
  const [aliyun, setAliyun] = useState<{ handle: string; qrCode: string; url: string; status: string } | null>(null);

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

  const openMountForm = (mount: Mount | null) => {
    setMountErrors({});
    setSftpTestResult("");
    setAliyun(null);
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
      setMountForm(null);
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

  const browseLocal = async (path?: string) => {
    try {
      const res = await storageLocalBrowse(path);
      setBrowseRoot({
        path: res.data?.path ?? "",
        directories: res.data?.directories ?? [],
        roots: res.data?.roots ?? [],
        parent: res.data?.parent ?? null,
      });
      setBrowseOpen(true);
    } catch {
      /* reported globally */
    }
  };

  const discoverSmb = async () => {
    try {
      const res = await storageSmbDiscover();
      setSmbDevices((res.data as string[]) ?? []);
      message.success(t("engine.refreshDevices"));
    } catch {
      /* reported globally */
    }
  };

  const discoverSmbShares = async (host: string) => {
    if (!host) return;
    try {
      const res = await storageSmbShares({ host });
      setSmbShares((res.data as string[]) ?? []);
    } catch {
      /* reported globally */
    }
  };

  const testSftp = async () => {
    if (!mountForm) return;
    setBusy(true);
    setSftpTestResult("");
    try {
      await storageSftpTest({ action: "sftpTest", engineId: mountForm.engineId, config: mountForm.config });
      setSftpTestResult(t("engine.sftpTestSuccess"));
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const startAliyunAuth = async () => {
    if (!mountForm) return;
    setBusy(true);
    try {
      const res = await storageAliyunAuthStart(mountForm.engineId);
      const data = res.data ?? {};
      setAliyun({ handle: data.handle, qrCode: data.qrCode, url: data.authorizationUrl ?? "", status: data.status ?? "pending" });
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (!aliyun || aliyun.status !== "pending" || !mountForm) return undefined;
    const timer = window.setInterval(async () => {
      try {
        const res = await storageAliyunAuthPoll(mountForm.engineId, aliyun.handle);
        const data = res.data ?? {};
        if (data.status === "authorized") {
          setAliyun({ ...aliyun, status: "authorized" });
          setMountForm((form) => (form ? { ...form, config: { ...form.config, ...(data.config ?? {}) } } : form));
          message.success(t("engine.aliyunAuthSuccess"));
        }
      } catch {
        setAliyun({ ...aliyun, status: "failed" });
      }
    }, 2000);
    return () => window.clearInterval(timer);
  }, [aliyun, mountForm]);

  const config = mountForm?.config ?? {};
  const setConfig = (patch: Record<string, unknown>) => setMountForm((form) => (form ? { ...form, config: { ...form.config, ...patch } } : form));

  const engineColumns: Column<OpenListEngine>[] = [
    {
      key: "remark",
      title: t("engine.mountName"),
      render: (engine) => (
        <div>
          <div>{engine.remark || engine.url || `#${engine.id}`}</div>
          <div className="small muted">{engine.url}</div>
        </div>
      ),
    },
    { key: "type", title: t("engine.driverType"), render: (engine) => <Tag>{engine.engineType === "taosync" ? t("engine.internal") : "openlist"}</Tag> },
    { key: "user", title: t("engine.username"), render: (engine) => engine.userName || "--" },
    { key: "concurrency", title: t("engine.copyConcurrency"), render: (engine) => engine.copyConcurrency ?? 5 },
    {
      key: "operate",
      title: t("common.operate"),
      render: (engine) => (
        <div className="row">
          <Button size="small" onClick={() => openMounts(engine)}>
            {t("engine.directoryManagement")}
          </Button>
          <Button size="small" onClick={() => setConcurrency({ id: engine.id, value: engine.copyConcurrency ?? 5 })}>
            {t("engine.copyConcurrency")}
          </Button>
          {isTaoSync(engine) ? null : (
            <>
              <Button size="small" onClick={() => setEngineForm({ id: engine.id, remark: engine.remark ?? "", url: engine.url ?? "", token: "" })}>
                {t("common.edit")}
              </Button>
              <Button size="small" variant="danger" onClick={() => removeEngine(engine)}>
                {t("common.delete")}
              </Button>
            </>
          )}
        </div>
      ),
    },
  ];

  const mountColumns: Column<Mount>[] = [
    { key: "name", title: t("engine.mountName"), render: (mount) => mount.name },
    { key: "driver", title: t("engine.driverType"), render: (mount) => <Tag>{driverLabel(mount.driverType)}</Tag> },
    {
      key: "root",
      title: t("engine.rootPath"),
      render: (mount) => <span className="mono small">{mount.driverType === "crypt" ? mount.config?.target_path : mount.config?.root_path || mount.config?.root_folder_id || "--"}</span>,
    },
    { key: "concurrency", title: t("engine.copyConcurrency"), render: (mount) => mount.copyConcurrency ?? 5 },
    {
      key: "operate",
      title: t("common.operate"),
      render: (mount) => (
        <div className="row">
          {mount.driverType === "aliyun" && currentEngine?.engineType === "taosync" ? (
            <Button size="small" onClick={() => setCloudMount(mount)}>
              {t("engine.cloudFiles")}
            </Button>
          ) : null}
          <Button size="small" onClick={() => openMountForm(mount)}>
            {t("common.edit")}
          </Button>
          <Button size="small" onClick={() => setConcurrency({ id: mount.id, value: mount.copyConcurrency ?? 5, name: mount.name })}>
            {t("engine.copyConcurrency")}
          </Button>
          <Button size="small" variant="danger" onClick={() => removeMount(mount)}>
            {t("common.delete")}
          </Button>
        </div>
      ),
    },
  ];

  const mountOptions = useMemo(
    () => mounts.filter((mount) => mount.driverType !== "crypt").map((mount) => ({ label: mount.name, value: mount.id })),
    [mounts]
  );

  return (
    <div className="stack">
      <div className="card">
        <div className="row row--between">
          <h1 className="card__title" style={{ margin: 0 }}>
            {t("menu.engine")}
          </h1>
          <div className="row">
            <Button size="small" variant="success" onClick={() => setEngineForm({ remark: "", url: "", token: "" })}>
              {t("engine.addAlist")}
            </Button>
            <Button size="small" onClick={loadEngines}>
              {t("common.refresh")}
            </Button>
          </div>
        </div>
      </div>

      <Table columns={engineColumns} data={engines} rowKey={(engine) => engine.id} empty={t("engine.empty")} />

      <Dialog
        open={engineForm !== null}
        title={engineForm?.id ? t("common.edit") : t("engine.addAlist")}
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

      <Dialog open={mountsOpen} title={`${t("engine.directoryManagementTitle")}${currentEngine?.remark ? `: ${currentEngine.remark}` : ""}`} onClose={() => setMountsOpen(false)} size="xl" footer={<Button onClick={() => setMountsOpen(false)}>{t("common.close")}</Button>}>
        <div className="row row--between" style={{ marginBottom: 10 }}>
          <span className="muted small">{t("engine.directoryManagement")}</span>
          <Button size="small" variant="success" onClick={() => openMountForm(null)}>
            {t("engine.addDirectory")}
          </Button>
        </div>
        <Table columns={mountColumns} data={mounts} rowKey={(mount) => mount.id} empty={t("engine.directoryEmpty")} />
      </Dialog>

      <Dialog
        open={mountForm !== null}
        title={mountForm?.id ? t("engine.editDirectory") : t("engine.addDirectory")}
        onClose={() => setMountForm(null)}
        size="lg"
        footer={
          <>
            <Button onClick={() => setMountForm(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={busy} onClick={submitMount}>
              {t("common.save")}
            </Button>
          </>
        }
      >
        {mountForm ? (
          <Form>
            <FormItem label={t("engine.mountName")} htmlFor="mount-name" required error={mountErrors.name}>
              <Input id="mount-name" value={mountForm.name} placeholder={t("engine.mountNamePlaceholder")} invalid={Boolean(mountErrors.name)} onChange={(event) => setMountForm({ ...mountForm, name: event.target.value })} />
            </FormItem>
            <FormItem label={t("engine.driverType")} htmlFor="mount-driver" required>
              <Select
                id="mount-driver"
                value={mountForm.driverType}
                onChange={(event) => setMountForm({ ...mountForm, driverType: event.target.value, config: driverDefaults(event.target.value) })}
                options={DRIVERS.map((driver) => ({ label: driverLabel(driver), value: driver }))}
              />
            </FormItem>

            {mountForm.driverType === "crypt" ? (
              <>
                <FormItem label={t("engine.cryptTarget")} htmlFor="mount-crypt-target" required error={mountErrors.target_mount_id}>
                  <Select
                    id="mount-crypt-target"
                    value={config.target_mount_id ?? ""}
                    placeholder={t("engine.cryptNoTargets")}
                    onChange={(event) => setConfig({ target_mount_id: Number(event.target.value) })}
                    options={mountOptions}
                  />
                </FormItem>
                <FormItem label={t("engine.cryptFolder")} htmlFor="mount-crypt-path">
                  <Input id="mount-crypt-path" value={config.target_path ?? "/"} onChange={(event) => setConfig({ target_path: event.target.value })} />
                </FormItem>
                <FormItem label={t("engine.cryptKey")} htmlFor="mount-crypt-key" error={mountErrors.encryption_key} hint={t("engine.cryptKeyLossWarning")}>
                  <Input
                    id="mount-crypt-key"
                    type="password"
                    autoComplete="new-password"
                    value={config.encryption_key ?? ""}
                    placeholder={mountForm.id ? t("engine.cryptKeySaved") : ""}
                    onChange={(event) => setConfig({ encryption_key: event.target.value })}
                  />
                </FormItem>
                <FormItem label={t("engine.cryptDirNames")} htmlFor="mount-crypt-names">
                  <Switch id="mount-crypt-names" label={t("engine.cryptDirNames")} checked={Boolean(config.encrypt_dir_names)} onChange={(checked) => setConfig({ encrypt_dir_names: checked })} />
                </FormItem>
              </>
            ) : null}

            {mountForm.driverType === "local" ? (
              <FormItem label={t("engine.rootPath")} htmlFor="mount-root" required error={mountErrors.root_path}>
                <div className="row">
                  <Input id="mount-root" value={config.root_path ?? ""} placeholder={t("engine.localRootPlaceholder")} invalid={Boolean(mountErrors.root_path)} onChange={(event) => setConfig({ root_path: event.target.value })} />
                  <Button onClick={() => browseLocal(String(config.root_path || undefined))}>{t("engine.browseLocalDirectory")}</Button>
                </div>
              </FormItem>
            ) : null}

            {["smb", "ftp", "sftp"].includes(mountForm.driverType) ? (
              <>
                <FormItem label={t("engine.host")} htmlFor="mount-host" required error={mountErrors.host}>
                  <div className="row">
                    <Input id="mount-host" value={config.host ?? ""} placeholder={t("engine.hostPlaceholder")} invalid={Boolean(mountErrors.host)} onChange={(event) => setConfig({ host: event.target.value })} />
                    {mountForm.driverType === "smb" ? (
                      <>
                        <Button onClick={discoverSmb}>{t("engine.scanSmbDevices")}</Button>
                        <Button onClick={() => discoverSmbShares(String(config.host ?? ""))}>{t("engine.scanSmbShares")}</Button>
                      </>
                    ) : null}
                  </div>
                </FormItem>
                {smbDevices.length ? (
                  <FormItem label={t("engine.smbDiscoveryTitle")} htmlFor="mount-smb-device">
                    <Select id="mount-smb-device" value="" placeholder={t("engine.select")} onChange={(event) => setConfig({ host: event.target.value })} options={smbDevices.map((device) => ({ label: device, value: device }))} />
                  </FormItem>
                ) : null}
                {mountForm.driverType === "smb" && smbShares.length ? (
                  <FormItem label={t("engine.share")} htmlFor="mount-share">
                    <Select id="mount-share" value={config.share ?? ""} placeholder={t("engine.sharePlaceholder")} onChange={(event) => setConfig({ share: event.target.value })} options={smbShares.map((share) => ({ label: share, value: share }))} />
                  </FormItem>
                ) : null}
                <FormItem label={t("engine.port")} htmlFor="mount-port">
                  <Input id="mount-port" type="number" value={config.port ?? ""} onChange={(event) => setConfig({ port: Number(event.target.value) })} />
                </FormItem>
                <FormItem label={t("engine.rootPath")} htmlFor="mount-remote-root">
                  <Input id="mount-remote-root" value={config.root_path ?? ""} placeholder={t("engine.remoteRootPlaceholder")} onChange={(event) => setConfig({ root_path: event.target.value })} />
                </FormItem>
                <FormItem label={t("engine.username")} htmlFor="mount-username">
                  <Input id="mount-username" value={config.username ?? ""} placeholder={t("engine.usernamePlaceholder")} onChange={(event) => setConfig({ username: event.target.value })} />
                </FormItem>
                <FormItem label={t("engine.password")} htmlFor="mount-password">
                  <Input id="mount-password" type="password" autoComplete="new-password" value={config.password ?? ""} placeholder={t("engine.passwordPlaceholder")} onChange={(event) => setConfig({ password: event.target.value })} />
                </FormItem>
                {mountForm.driverType === "smb" ? (
                  <FormItem label={t("engine.domain")} htmlFor="mount-domain">
                    <Input id="mount-domain" value={config.domain ?? ""} onChange={(event) => setConfig({ domain: event.target.value })} />
                  </FormItem>
                ) : null}
                {mountForm.driverType === "ftp" ? (
                  <>
                    <FormItem label={t("engine.passiveMode")} htmlFor="mount-passive">
                      <Switch id="mount-passive" label={t("engine.passiveMode")} checked={Boolean(config.passive)} onChange={(checked) => setConfig({ passive: checked })} />
                    </FormItem>
                    <FormItem label={t("engine.tls")} htmlFor="mount-tls">
                      <Switch id="mount-tls" label={t("engine.tls")} checked={Boolean(config.tls)} onChange={(checked) => setConfig({ tls: checked })} />
                    </FormItem>
                  </>
                ) : null}
                {mountForm.driverType === "sftp" ? (
                  <>
                    <FormItem label={t("engine.authenticationMethod")} htmlFor="mount-auth-type">
                      <Select
                        id="mount-auth-type"
                        value={config.auth_type ?? "password"}
                        onChange={(event) => setConfig({ auth_type: event.target.value })}
                        options={[
                          { label: t("engine.passwordAuthentication"), value: "password" },
                          { label: t("engine.privateKeyAuthentication"), value: "privateKey" },
                        ]}
                      />
                    </FormItem>
                    {config.auth_type === "privateKey" ? (
                      <>
                        <FormItem label={t("engine.privateKey")} htmlFor="mount-private-key">
                          <textarea id="mount-private-key" className="ui-input ui-textarea" value={config.private_key ?? ""} onChange={(event) => setConfig({ private_key: event.target.value })} />
                        </FormItem>
                        <FormItem label={t("engine.privateKeyPassphrase")} htmlFor="mount-key-passphrase">
                          <Input id="mount-key-passphrase" type="password" autoComplete="new-password" value={config.private_key_passphrase ?? ""} onChange={(event) => setConfig({ private_key_passphrase: event.target.value })} />
                        </FormItem>
                      </>
                    ) : null}
                    <FormItem label={t("engine.connectionTimeout")} htmlFor="mount-timeout">
                      <Input id="mount-timeout" type="number" value={config.timeout ?? 30} onChange={(event) => setConfig({ timeout: Number(event.target.value) })} />
                    </FormItem>
                    <FormItem label={t("engine.hostKeyFingerprint")} htmlFor="mount-fingerprint">
                      <Input id="mount-fingerprint" value={config.host_key_fingerprint ?? ""} placeholder={t("engine.hostKeyFingerprintPlaceholder")} onChange={(event) => setConfig({ host_key_fingerprint: event.target.value })} />
                    </FormItem>
                    <div className="row">
                      <Button loading={busy} onClick={testSftp}>
                        {t("engine.testSftpConnection")}
                      </Button>
                      {sftpTestResult ? <span className="muted small">{sftpTestResult}</span> : null}
                    </div>
                  </>
                ) : null}
              </>
            ) : null}

            {mountForm.driverType === "aliyun" ? (
              <>
                <FormItem label={t("engine.clientId")} htmlFor="mount-client-id">
                  <Input id="mount-client-id" value={config.client_id ?? ""} onChange={(event) => setConfig({ client_id: event.target.value })} />
                </FormItem>
                <FormItem label={t("engine.clientSecret")} htmlFor="mount-client-secret">
                  <Input id="mount-client-secret" type="password" autoComplete="new-password" value={config.client_secret ?? ""} onChange={(event) => setConfig({ client_secret: event.target.value })} />
                </FormItem>
                <FormItem label={t("engine.refreshToken")} htmlFor="mount-refresh-token">
                  <Input id="mount-refresh-token" type="password" autoComplete="new-password" value={config.refresh_token ?? ""} onChange={(event) => setConfig({ refresh_token: event.target.value })} />
                </FormItem>
                <FormItem label={t("engine.scanAuthorization")}>
                  <div className="row">
                    <Button loading={busy} onClick={startAliyunAuth}>
                      {t("engine.startAuthorization")}
                    </Button>
                    {aliyun?.status === "authorized" ? <Tag variant="success">{t("engine.authorized")}</Tag> : null}
                    {aliyun?.status === "failed" ? <Tag variant="danger">{t("engine.authorizationFailed")}</Tag> : null}
                  </div>
                  {aliyun?.qrCode ? <img src={aliyun.qrCode} alt={t("engine.aliyunQrCode")} style={{ maxWidth: 200, marginTop: 8 }} /> : null}
                  {aliyun?.url ? (
                    <a href={aliyun.url} target="_blank" rel="noreferrer noopener">
                      {t("engine.openAuthorizationPage")}
                    </a>
                  ) : null}
                </FormItem>
              </>
            ) : null}

            <FormItem label={t("engine.copyConcurrency")} htmlFor="mount-concurrency">
              <Input id="mount-concurrency" type="number" min={1} value={mountForm.copyConcurrency ?? 5} onChange={(event) => setMountForm({ ...mountForm, copyConcurrency: Number(event.target.value) })} />
            </FormItem>
            <FormItem label={t("engine.cacheDays")} htmlFor="mount-cache-days" hint={t("engine.cacheDaysHint")}>
              <Input id="mount-cache-days" type="number" min={0} value={mountForm.cacheDays ?? 30} onChange={(event) => setMountForm({ ...mountForm, cacheDays: Number(event.target.value) })} />
            </FormItem>
          </Form>
        ) : null}
      </Dialog>

      <CloudFiles
        open={cloudMount !== null}
        engineId={currentEngine?.id ?? 0}
        mount={cloudMount}
        mounts={mounts}
        onClose={() => setCloudMount(null)}
      />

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

      <Dialog open={browseOpen} title={t("engine.localBrowserTitle")} onClose={() => setBrowseOpen(false)} size="md" footer={<Button onClick={() => setBrowseOpen(false)}>{t("common.close")}</Button>}>
        <p className="mono">{browseRoot.path || t("engine.diskRoots")}</p>
        <div className="row" style={{ marginBottom: 8 }}>
          {browseRoot.parent !== null ? <Button size="small" onClick={() => browseLocal(browseRoot.parent ?? undefined)}>{t("engine.parentDirectory")}</Button> : null}
          <Button size="small" onClick={() => browseLocal(undefined)}>
            {t("engine.diskRoots")}
          </Button>
          <Button
            size="small"
            variant="primary"
            onClick={() => {
              setConfig({ root_path: browseRoot.path });
              setBrowseOpen(false);
            }}
          >
            {t("engine.selectCurrentDirectory")}
          </Button>
        </div>
        <div className="row" style={{ flexWrap: "wrap" }}>
          {[...browseRoot.roots, ...browseRoot.directories].map((directory) => (
            <Button key={directory} size="small" onClick={() => browseLocal(directory)}>
              {directory}
            </Button>
          ))}
          {!browseRoot.roots.length && !browseRoot.directories.length ? <Empty>{t("engine.noSubdirectories")}</Empty> : null}
        </div>
      </Dialog>
    </div>
  );
}
