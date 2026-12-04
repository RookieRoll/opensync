import { useEffect, useRef, useSyncExternalStore, type ReactNode } from "react";
import { createPortal } from "react-dom";

import { Button, cx } from "./base";
import { Icon } from "./icons";
import { t } from "@/i18n";

/* ---------------- toasts ---------------- */

export type ToastVariant = "success" | "error" | "warning" | "info";
interface ToastItem {
  id: number;
  variant: ToastVariant;
  message: string;
  title?: string;
}

let toasts: ToastItem[] = [];
let nextToastId = 1;
const toastListeners = new Set<() => void>();

function emitToasts() {
  toastListeners.forEach((listener) => listener());
}

function pushToast(variant: ToastVariant, message: string, title?: string) {
  const item = { id: nextToastId++, variant, message, title };
  toasts = [...toasts, item];
  emitToasts();
  window.setTimeout(() => {
    toasts = toasts.filter((entry) => entry.id !== item.id);
    emitToasts();
  }, variant === "error" ? 5000 : 3000);
  return item.id;
}

export const message = {
  success: (text?: string) => pushToast("success", text || t("common.success")),
  error: (text: string) => pushToast("error", text),
  warning: (text: string) => pushToast("warning", text),
  info: (text: string) => pushToast("info", text),
};

export const notification = {
  error: (text: string, title?: string) => pushToast("error", text, title),
  success: (text: string, title?: string) => pushToast("success", text, title),
  warning: (text: string, title?: string) => pushToast("warning", text, title),
  info: (text: string, title?: string) => pushToast("info", text, title),
};

function subscribeToasts(listener: () => void) {
  toastListeners.add(listener);
  return () => toastListeners.delete(listener);
}

export function ToastHost() {
  const items = useSyncExternalStore(subscribeToasts, () => toasts, () => toasts);
  return (
    <div className="ui-toasts" aria-live="polite" aria-atomic="false">
      {items.map((item) => (
        <div key={item.id} className={cx("ui-toast", `ui-toast--${item.variant}`)} role={item.variant === "error" ? "alert" : "status"}>
          {item.title ? <strong className="ui-toast__title">{item.title}</strong> : null}
          <span>{item.message}</span>
        </div>
      ))}
    </div>
  );
}

/* ---------------- confirm ---------------- */

function containTab(event: KeyboardEvent, panel: HTMLElement | null) {
  if (event.key !== "Tab" || !panel) return;
  const controls = [...panel.querySelectorAll<HTMLElement>("button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], summary, [tabindex='0']")].filter(control => control.getClientRects().length > 0);
  const first = controls[0], last = controls[controls.length - 1];
  if (!first) { event.preventDefault(); panel.focus(); return; }
  if (!panel.contains(document.activeElement) || (event.shiftKey ? document.activeElement === first : document.activeElement === last)) {
    event.preventDefault();
    (event.shiftKey ? last : first).focus();
  }
}

interface ConfirmRequest {
  title?: string;
  message: ReactNode;
  confirmText?: string;
  cancelText?: string;
  danger?: boolean;
}

interface ConfirmState extends ConfirmRequest {
  resolve: (value: boolean) => void;
}

let confirmState: ConfirmState | null = null;
const confirmListeners = new Set<() => void>();

export function confirm(options: ConfirmRequest): Promise<boolean> {
  return new Promise((resolve) => {
    confirmState = { ...options, resolve };
    confirmListeners.forEach((listener) => listener());
  });
}

function settleConfirm(value: boolean) {
  const state = confirmState;
  confirmState = null;
  confirmListeners.forEach((listener) => listener());
  state?.resolve(value);
}

function subscribeConfirm(listener: () => void) {
  confirmListeners.add(listener);
  return () => confirmListeners.delete(listener);
}

export function ConfirmHost() {
  const state = useSyncExternalStore(subscribeConfirm, () => confirmState, () => confirmState);
  const confirmRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!state) return undefined;
    const previouslyFocused = document.activeElement as HTMLElement | null;
    const timer = window.setTimeout(() => confirmRef.current?.focus(), 0);
    const onKeyDown = (event: KeyboardEvent) => {
      containTab(event, panelRef.current);
      if (event.key === "Escape") settleConfirm(false);
    };
    document.addEventListener("keydown", onKeyDown);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("keydown", onKeyDown);
      previouslyFocused?.focus();
    };
  }, [state]);

  if (!state) return null;
  return createPortal(
    <div className="ui-overlay" role="presentation" onMouseDown={(event) => event.target === event.currentTarget && settleConfirm(false)}>
      <div ref={panelRef} tabIndex={-1} className="ui-modal ui-modal--sm" role="alertdialog" aria-modal="true" aria-labelledby="ui-confirm-title">
        <h2 className="ui-modal__title" id="ui-confirm-title">
          {state.title ?? ""}
        </h2>
        <div className="ui-modal__body">{state.message}</div>
        <div className="ui-modal__footer">
          <Button ref={confirmRef} onClick={() => settleConfirm(false)}>{state.cancelText ?? t("common.cancel")}</Button>
          <Button variant={state.danger ? "danger" : "primary"} onClick={() => settleConfirm(true)}>
            {state.confirmText ?? t("common.confirm")}
          </Button>
        </div>
      </div>
    </div>, document.body
  );
}

/* ---------------- dialog / drawer ---------------- */

export interface DialogProps {
  open: boolean;
  title?: ReactNode;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  size?: "sm" | "md" | "lg" | "xl";
  className?: string;
}

export function Dialog({ open, title, onClose, children, footer, size = "md", className }: DialogProps) {
  const panelRef = useRef<HTMLDivElement>(null);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (!open) return undefined;
    const previouslyFocused = document.activeElement as HTMLElement | null;
    const onKeyDown = (event: KeyboardEvent) => {
      const overlays = document.querySelectorAll(".ui-overlay");
      if (panelRef.current?.parentElement !== overlays[overlays.length - 1]) return;
      containTab(event, panelRef.current);
      if (event.key === "Escape") {
        event.stopPropagation();
        onCloseRef.current();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    // Move focus into the dialog so keyboard users are not left behind the overlay.
    window.setTimeout(() => {
      const target = panelRef.current?.querySelector<HTMLElement>(
        "input:not([type=hidden]):not([disabled]), select, textarea, button"
      );
      (target ?? panelRef.current)?.focus();
    }, 0);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      previouslyFocused?.focus?.();
    };
  }, [open]);

  if (!open) return null;
  return createPortal(
    <div className="ui-overlay" role="presentation">
      <div
        ref={panelRef}
        tabIndex={-1}
        className={cx("ui-modal", `ui-modal--${size}`, className)}
        role="dialog"
        aria-modal="true"
        aria-label={typeof title === "string" ? title : undefined}
      >
        {title !== undefined ? (
          <header className="ui-modal__header">
            <h2 className="ui-modal__title">{title}</h2>
            <button type="button" className="ui-modal__close" aria-label={t("common.close")} onClick={onClose}>
              <Icon name="close" />
            </button>
          </header>
        ) : null}
        <div className="ui-modal__body">{children}</div>
        {footer ? <div className="ui-modal__footer">{footer}</div> : null}
      </div>
    </div>, document.body
  );
}

export function Drawer({ open, title, onClose, children, footer }: DialogProps) {
  if (!open) return null;
  return createPortal(
    <div className="ui-overlay ui-overlay--drawer" role="presentation" onMouseDown={(event) => event.target === event.currentTarget && onClose()}>
      <div className="ui-drawer" role="dialog" aria-modal="true" aria-label={typeof title === "string" ? title : undefined}>
        <header className="ui-modal__header">
          <h2 className="ui-modal__title">{title}</h2>
          <button type="button" className="ui-modal__close" aria-label={t("common.close")} onClick={onClose}>
            <Icon name="close" />
          </button>
        </header>
        <div className="ui-modal__body">{children}</div>
        {footer ? <div className="ui-modal__footer">{footer}</div> : null}
      </div>
    </div>, document.body
  );
}
