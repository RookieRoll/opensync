import { createContext, useContext, useId, useState, type CSSProperties, type ReactNode } from "react";
import { Icon, type IconName } from "./icons";
import { t } from "@/i18n";

export type Size = "small" | "default" | "large";

export function cx(...values: Array<string | false | null | undefined>) {
  return values.filter(Boolean).join(" ");
}

/* ---------------- button ---------------- */

export interface ButtonProps extends React.ComponentProps<"button"> {
  variant?: "default" | "primary" | "danger" | "text" | "success" | "warning";
  icon?: IconName;
  size?: Size;
  loading?: boolean;
  block?: boolean;
}

export function Button({ variant = "default", size = "default", icon, loading, block, className, children, disabled, ...rest }: ButtonProps) {
  return (
    <button
      {...rest}
      type={rest.type ?? "button"}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
      className={cx("ui-button", `ui-button--${variant}`, `ui-button--${size}`, block && "ui-button--block", className)}
    >
      {loading ? <span className="ui-spinner" aria-hidden="true" /> : icon ? <Icon name={icon} /> : null}
      {children}
    </button>
  );
}

/* ---------------- text inputs ---------------- */

export interface InputProps extends Omit<React.InputHTMLAttributes<HTMLInputElement>, "size"> {
  size?: Size;
  invalid?: boolean;
  suffix?: ReactNode;
  onClear?: () => void;
}

export function Input({ size = "default", invalid, suffix, className, ...rest }: InputProps) {
  const [revealed, setRevealed] = useState(false);
  if (rest.type === "password") {
    return <span className={cx("ui-password-input", className)}>
      <input {...rest} type={revealed ? "text" : "password"} aria-invalid={invalid || undefined} className={cx("ui-input", `ui-input--${size}`, invalid && "is-invalid")} />
      {rest.value ? <button type="button" disabled={rest.disabled} className="ui-password-reveal" aria-label={t(revealed ? "a11y.hidePassword" : "a11y.showPassword")} aria-pressed={revealed} onClick={() => setRevealed(!revealed)}><Icon name="view" /></button> : null}
    </span>;
  }
  if (suffix) {
    return (
      <span className={cx("ui-input-wrap", `ui-input-wrap--${size}`, invalid && "is-invalid", className)}>
        <input {...rest} aria-invalid={invalid || undefined} className="ui-input" />
        <span className="ui-input-suffix">{suffix}</span>
      </span>
    );
  }
  return (
    <input
      {...rest}
      aria-invalid={invalid || undefined}
      className={cx("ui-input", `ui-input--${size}`, invalid && "is-invalid", className)}
    />
  );
}

export function Textarea({ invalid, className, ...rest }: React.TextareaHTMLAttributes<HTMLTextAreaElement> & { invalid?: boolean }) {
  return <textarea {...rest} aria-invalid={invalid || undefined} className={cx("ui-input", "ui-textarea", invalid && "is-invalid", className)} />;
}

/* ---------------- select ---------------- */

export interface SelectOption {
  label: string;
  value: string | number;
  disabled?: boolean;
}

export interface SelectProps extends Omit<React.SelectHTMLAttributes<HTMLSelectElement>, "size" | "value"> {
  size?: Size;
  invalid?: boolean;
  options: SelectOption[];
  value: string | number | null | undefined;
  placeholder?: string;
}

export function Select({ size = "default", invalid, options, value, placeholder, className, ...rest }: SelectProps) {
  return (
    <select
      {...rest}
      value={value ?? ""}
      aria-invalid={invalid || undefined}
      className={cx("ui-input", "ui-select", `ui-input--${size}`, invalid && "is-invalid", className)}
    >
      {placeholder !== undefined ? (
        <option value="" disabled={rest.required}>
          {placeholder}
        </option>
      ) : null}
      {options.map((option) => (
        <option key={String(option.value)} value={option.value} disabled={option.disabled}>
          {option.label}
        </option>
      ))}
    </select>
  );
}

/* ---------------- checkbox / switch / radio ---------------- */

export function Checkbox({
  checked,
  onChange,
  label,
  disabled,
  id,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label: ReactNode;
  disabled?: boolean;
  id?: string;
}) {
  return (
    <label className={cx("ui-checkbox", disabled && "is-disabled")} htmlFor={id}>
      <input
        id={id}
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(event) => onChange(event.target.checked)}
      />
      <span>{label}</span>
    </label>
  );
}

export function Switch({
  checked,
  onChange,
  label,
  disabled,
  id,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label: string;
  disabled?: boolean;
  id?: string;
}) {
  return (
    <button
      id={id}
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      className={cx("ui-switch", checked && "is-on")}
      onClick={() => onChange(!checked)}
    >
      <span className="ui-switch__knob" />
    </button>
  );
}

export function RadioGroup<T extends string | number>({
  value,
  options,
  onChange,
  label,
}: {
  value: T;
  options: Array<{ label: string; value: T; disabled?: boolean }>;
  onChange: (value: T) => void;
  label: string;
}) {
  return (
    <div className="ui-radio-group" role="radiogroup" aria-label={label}>
      {options.map((option) => (
        <button
          key={String(option.value)}
          type="button"
          role="radio"
          aria-checked={option.value === value}
          disabled={option.disabled}
          className={cx("ui-radio", option.value === value && "is-active")}
          onClick={() => onChange(option.value)}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

/* ---------------- form ---------------- */

const FormContext = createContext<{ size?: Size }>({});

export function Form({ children, className, size }: { children: ReactNode; className?: string; size?: Size }) {
  return (
    <FormContext.Provider value={{ size }}>
      <div className={cx("ui-form", className)}>{children}</div>
    </FormContext.Provider>
  );
}

export function FormItem({
  label,
  htmlFor,
  error,
  hint,
  required,
  children,
  inline,
  className,
}: {
  label?: ReactNode;
  htmlFor?: string;
  error?: string | null;
  hint?: ReactNode;
  required?: boolean;
  children: ReactNode;
  inline?: boolean;
  className?: string;
}) {
  const generated = useId();
  const id = htmlFor ?? `field-${generated}`;
  return (
    <div className={cx("ui-form-item", inline && "ui-form-item--inline", error && "is-error", className)}>
      {label !== undefined ? (
        <label className="ui-form-label" htmlFor={id}>
          {required ? <span className="ui-form-required" aria-hidden="true">*</span> : null}
          {label}
        </label>
      ) : null}
      <div className="ui-form-control">
        {children}
        {error ? (
          <p className="ui-form-error" role="alert" id={`${id}-error`}>
            {error}
          </p>
        ) : hint ? (
          <p className="ui-form-hint">{hint}</p>
        ) : null}
      </div>
    </div>
  );
}

/** Focuses the first control of the first invalid field, per the settings contract. */
export function focusFirstInvalid(fieldIds: Record<string, string | undefined>, errors: Record<string, string | undefined>) {
  for (const [field, id] of Object.entries(fieldIds)) {
    if (!errors[field]) continue;
    const element = id ? document.getElementById(id) : null;
    if (element) {
      element.focus();
      if (element instanceof HTMLElement) {
        element.scrollIntoView({ block: "nearest", behavior: "smooth" });
      }
      return;
    }
  }
}

/* ---------------- display helpers ---------------- */

export function Tag({ children, variant = "default", className }: { children: ReactNode; variant?: "default" | "success" | "danger" | "warning" | "info"; className?: string }) {
  return <span className={cx("ui-tag", `ui-tag--${variant}`, className)}>{children}</span>;
}

export function Alert({ children, variant = "info", title }: { children?: ReactNode; variant?: "info" | "warning" | "error" | "success"; title?: ReactNode }) {
  return (
    <div className={cx("ui-alert", `ui-alert--${variant}`)} role={variant === "error" ? "alert" : "status"}>
      {title ? <strong className="ui-alert__title">{title}</strong> : null}
      {children ? <div className="ui-alert__body">{children}</div> : null}
    </div>
  );
}

export function Progress({ percent, label, ariaLabel }: { percent: number; label?: ReactNode; ariaLabel?: string }) {
  const safe = Math.max(0, Math.min(100, Number.isFinite(percent) ? percent : 0));
  return (
    <div className="ui-progress" role="progressbar" aria-label={ariaLabel} aria-valuenow={Math.round(safe)} aria-valuemin={0} aria-valuemax={100}>
      <div className="ui-progress__bar" style={{ width: `${safe}%` } as CSSProperties} />
      {label ? <span className="ui-progress__label" style={{ width: `${safe}%` }}>{label}</span> : null}
    </div>
  );
}

export function Empty({ children }: { children?: ReactNode }) {
  return <div className="ui-empty">{children ?? "—"}</div>;
}

export function Tooltip({ label, children }: { label: string; children: ReactNode }) {
  return (
    <span className="ui-tooltip" title={label}>
      {children}
    </span>
  );
}

export function useFormSize() {
  return useContext(FormContext).size;
}
