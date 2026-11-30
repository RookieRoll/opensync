import { useCallback, useEffect, useRef, useState } from "react";

import { storageCloudCancel, storageCloudList, storageCloudMove, storageCloudRename, storageCloudTask } from "@/api/job";
import { parseSize } from "@/utils/utils";
import { Button, Dialog, Empty, Form, FormItem, Input, Table, message, type Column } from "@/ui";
import { t } from "@/i18n";

interface CloudEntry {
  name: string;
  is_dir: boolean;
  size: number | null;
}

interface MountLike {
  id: number;
  name: string;
  driverType: string;
}

const TERMINAL_STATES = [2, 4, 7];

export function cloudNameError(name: string) {
  if (!name || name === "." || name === "..") return t("engine.cloudInvalidName");
  if (/[\\/]/.test(name)) return t("engine.cloudInvalidName");
  if ([...name].some((char) => char.charCodeAt(0) < 32)) return t("engine.cloudInvalidName");
  return null;
}

export function joinCloudPath(base: string, name: string) {
  return `${base.replace(/\/+$/, "")}/${name}`;
}

/**
 * Cloud file management for Aliyun mounts of the internal engine.
 * Mirrors the frozen flow: browse -> rename/move -> wait for the copy task,
 * with the task cancelled when the dialog closes.
 */
export function CloudFiles({
  open,
  engineId,
  mount,
  mounts,
  onClose,
}: {
  open: boolean;
  engineId: number;
  mount: MountLike | null;
  mounts: MountLike[];
  onClose: () => void;
}) {
  const roots = mounts.filter((item) => item.driverType === "aliyun").map((item) => `/${item.name}`);
  const [path, setPath] = useState("");
  const [entries, setEntries] = useState<CloudEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [taskId, setTaskId] = useState<number | null>(null);
  const [renameEntry, setRenameEntry] = useState<CloudEntry | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [renameError, setRenameError] = useState<string | null>(null);
  const [moveEntry, setMoveEntry] = useState<CloudEntry | null>(null);
  const [movePath, setMovePath] = useState("/");
  const [moveEntries, setMoveEntries] = useState<CloudEntry[]>([]);
  const [moveTarget, setMoveTarget] = useState("");
  const epoch = useRef(0);
  const loadId = useRef(0);

  const browse = useCallback(
    async (destination: string) => {
      if (!engineId) return;
      const ticket = ++loadId.current;
      setLoading(true);
      try {
        const res = await storageCloudList(engineId, destination);
        if (ticket !== loadId.current) return;
        setEntries((res.data as CloudEntry[]) ?? []);
        setPath(destination);
      } catch {
        /* the shared request layer reports the failure */
      } finally {
        if (ticket === loadId.current) setLoading(false);
      }
    },
    [engineId]
  );

  useEffect(() => {
    if (!open) return;
    epoch.current += 1;
    loadId.current += 1;
    setEntries([]);
    setRenameEntry(null);
    setMoveEntry(null);
    setTaskId(null);
    const root = mount ? `/${mount.name}` : roots[0] ?? "/";
    void browse(root);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, mount, engineId]);

  // Cancel the running copy task when the dialog goes away.
  const taskIdRef = useRef<number | null>(null);
  useEffect(() => {
    taskIdRef.current = taskId;
  }, [taskId]);
  useEffect(() => {
    return () => {
      epoch.current += 1;
      const pending = taskIdRef.current;
      if (pending) void storageCloudCancel(engineId, pending).catch(() => undefined);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const run = async (action: "fileRename" | "fileMove", payload: Record<string, unknown>, refreshPath?: string) => {
    const currentEpoch = epoch.current;
    setBusy(true);
    try {
      const res = await (action === "fileRename"
        ? storageCloudRename(engineId, String(payload.path), String(payload.name))
        : storageCloudMove(engineId, String(payload.path), String(payload.destination)));
      const nextTaskId = Number((res.data as { taskId?: number })?.taskId ?? 0);
      setTaskId(nextTaskId || null);
      while (currentEpoch === epoch.current) {
        const task = (await storageCloudTask(engineId, nextTaskId)).data as {
          state?: number;
          error?: string | null;
          progress?: number;
        };
        if (TERMINAL_STATES.includes(Number(task?.state))) {
          if (Number(task?.state) === 2) {
            message.success(t("common.success"));
          } else {
            message.error(task?.error || t("engine.cloudOperationFailed"));
          }
          await browse(refreshPath ?? path);
          break;
        }
        await new Promise((resolve) => setTimeout(resolve, 500));
      }
    } catch {
      /* the shared request layer reports the failure */
    } finally {
      if (currentEpoch === epoch.current) {
        setTaskId(null);
        setBusy(false);
      }
    }
  };

  const submitRename = async () => {
    if (!renameEntry) return;
    const error = cloudNameError(renameValue);
    setRenameError(error);
    if (error) {
      document.getElementById("cloud-rename-input")?.focus();
      return;
    }
    const target = renameEntry;
    setRenameEntry(null);
    if (renameValue === target.name) return;
    await run("fileRename", { path: joinCloudPath(path, target.name), name: renameValue });
  };

  const browseMove = async (destination: string) => {
    try {
      const res = await storageCloudList(engineId, destination);
      setMovePath(destination);
      setMoveEntries(((res.data as CloudEntry[]) ?? []).filter((item) => item.is_dir));
    } catch {
      /* reported globally */
    }
  };

  const submitMove = async () => {
    if (!moveEntry || !moveTarget) return;
    const entry = moveEntry;
    setMoveEntry(null);
    await run("fileMove", { path: joinCloudPath(path, entry.name), destination: joinCloudPath(moveTarget, entry.name) });
  };

  const cancelTask = async () => {
    if (!taskId) return;
    try {
      await storageCloudCancel(engineId, taskId);
    } catch {
      /* reported globally */
    } finally {
      epoch.current += 1;
      setTaskId(null);
      setBusy(false);
      await browse(path);
    }
  };

  const columns: Column<CloudEntry>[] = [
    {
      key: "name",
      title: t("engine.mountName"),
      render: (entry) => (
        <span>
          {entry.is_dir ? "📁 " : "📄 "}
          {entry.is_dir ? (
            <Button variant="text" onClick={() => browse(joinCloudPath(path, entry.name))}>
              {entry.name}
            </Button>
          ) : (
            entry.name
          )}
        </span>
      ),
    },
    { key: "size", title: t("engine.cloudSize"), render: (entry) => (entry.is_dir || entry.size == null ? "--" : parseSize(entry.size)) },
    {
      key: "operate",
      title: t("common.operate"),
      render: (entry) => (
        <div className="row">
          <Button
            size="small"
            disabled={busy}
            onClick={() => {
              setRenameError(null);
              setRenameValue(entry.name);
              setRenameEntry(entry);
            }}
          >
            {t("engine.cloudRename")}
          </Button>
          <Button
            size="small"
            disabled={busy}
            onClick={() => {
              setMoveTarget(roots[0] ?? "/");
              setMoveEntry(entry);
              void browseMove(roots[0] ?? "/");
            }}
          >
            {t("engine.cloudMove")}
          </Button>
        </div>
      ),
    },
  ];

  const parentPath = path === "/" ? "/" : path.replace(/[^/]+\/?$/, "") || "/";

  return (
    <>
      <Dialog
        open={open}
        title={`${t("engine.cloudFiles")}${mount ? `: ${mount.name}` : ""}`}
        onClose={onClose}
        size="lg"
        footer={
          <div className="row row--between" style={{ width: "100%" }}>
            <span className="muted small">
              {busy ? t("programUpdate.downloading") : t("engine.cloudParent")}: {path}
            </span>
            <span className="row">
              {busy ? (
                <Button variant="danger" onClick={cancelTask}>
                  {t("common.cancel")}
                </Button>
              ) : null}
              <Button onClick={onClose}>{t("common.close")}</Button>
            </span>
          </div>
        }
      >
        <div className="row" style={{ marginBottom: 10 }}>
          <Button size="small" disabled={path === "/"} onClick={() => browse(parentPath)}>
            {t("engine.parentDirectory")}
          </Button>
          {roots.map((root) => (
            <Button key={root} size="small" onClick={() => browse(root)}>
              {root}
            </Button>
          ))}
          <Button size="small" onClick={() => browse(path)}>
            {t("engine.cloudRefresh")}
          </Button>
        </div>

        {loading ? <p className="muted">{t("engine.loading")}</p> : null}
        {!loading && entries.length === 0 ? <Empty>{t("engine.empty")}</Empty> : null}
        {entries.length ? <Table columns={columns} data={entries} rowKey={(entry) => entry.name} /> : null}
      </Dialog>

      <Dialog
        open={renameEntry !== null}
        title={t("engine.cloudRename")}
        onClose={() => setRenameEntry(null)}
        size="sm"
        footer={
          <>
            <Button onClick={() => setRenameEntry(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" onClick={submitRename}>
              {t("common.confirm")}
            </Button>
          </>
        }
      >
        <Form>
          <FormItem label={t("engine.cloudNewName")} htmlFor="cloud-rename-input" error={renameError} required>
            <Input
              id="cloud-rename-input"
              value={renameValue}
              invalid={Boolean(renameError)}
              onChange={(event) => setRenameValue(event.target.value)}
            />
          </FormItem>
        </Form>
      </Dialog>

      <Dialog
        open={moveEntry !== null}
        title={t("engine.cloudMove")}
        onClose={() => setMoveEntry(null)}
        size="md"
        footer={
          <>
            <Button onClick={() => setMoveEntry(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" disabled={!moveTarget} onClick={submitMove}>
              {t("common.confirm")}
            </Button>
          </>
        }
      >
        <p className="mono small">
          {t("engine.cloudDestination")}: {moveTarget || "--"}
        </p>
        <div className="row" style={{ marginBottom: 8 }}>
          <Button size="small" onClick={() => browseMove(movePath === "/" ? "/" : movePath.replace(/[^/]+\/?$/, "") || "/")}>
            {t("engine.parentDirectory")}
          </Button>
          {roots.map((root) => (
            <Button key={root} size="small" onClick={() => browseMove(root)}>
              {root}
            </Button>
          ))}
          <Button size="small" variant="primary" onClick={() => setMoveTarget(movePath)}>
            {t("engine.cloudSelectHere")}
          </Button>
        </div>
        <div className="row" style={{ flexWrap: "wrap" }}>
          {moveEntries
            .filter((entry) => !(moveEntry?.is_dir && joinCloudPath(movePath, entry.name) === joinCloudPath(path, moveEntry.name)))
            .map((entry) => (
              <Button key={entry.name} size="small" onClick={() => browseMove(joinCloudPath(movePath, entry.name))}>
                📁 {entry.name}
              </Button>
            ))}
          {moveEntries.length === 0 ? <Empty>{t("engine.noSubdirectories")}</Empty> : null}
        </div>
      </Dialog>
    </>
  );
}
