import { createContext, useCallback, useContext, useState, type ComponentType, type ReactNode } from "react";
import { Alert as WcAlert, CircularProgress, Snackbar } from "@zeturn/watercolor-react";
import Icon from "@zeturn/watercolor-react/Icon";

type Severity = "success" | "warning" | "error" | "info";

/** Watercolor 2.0 types `severity` and `message`, but reads only `type` and the children. */
export function Alert({ severity = "info", title, children }: { severity?: Severity; title?: string; children?: ReactNode }) {
  const Base = WcAlert as unknown as ComponentType<Record<string, unknown>>;
  return (
    <Base type={severity} title={title}>
      {children}
    </Base>
  );
}

/** A turning circle. With `block` it takes the middle of the free space. */
export function Loading({ size = 28, block = false, label }: { size?: number; block?: boolean; label?: string }) {
  const text = label ?? "Loading…";
  const circle = <CircularProgress {...({ size, thickness: 3, "aria-label": text } as any)} />;
  if (!block) return circle;
  return (
    <div className="ws-loading">
      {circle}
      {label && <span>{label}</span>}
    </div>
  );
}

interface EmptyStateProps {
  icon?: ComponentType<any>;
  title: string;
  description?: ReactNode;
  action?: ReactNode;
}

export function EmptyState({ icon, title, description, action }: EmptyStateProps) {
  return (
    <div className="ws-empty">
      {icon && <Icon component={icon} size={28} strokeWidth={1.5} decorative />}
      <p className="ws-empty-title">{title}</p>
      {description && <p className="ws-empty-text">{description}</p>}
      {action}
    </div>
  );
}

type Toast = (message: string, severity?: Severity) => void;
const ToastContext = createContext<Toast>(() => {});

/** Short messages in the corner, in place of alert(). */
export const useToast = () => useContext(ToastContext);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toast, setToast] = useState<{ key: number; message: string; severity: Severity } | null>(null);
  const show = useCallback<Toast>((message, severity = "info") => {
    setToast((old) => ({ key: (old?.key ?? 0) + 1, message, severity }));
  }, []);
  return (
    <ToastContext.Provider value={show}>
      {children}
      {toast && (
        <Snackbar
          key={toast.key}
          {...({
            open: true,
            message: toast.message,
            severity: toast.severity,
            anchorOrigin: { vertical: "bottom", horizontal: "center" },
            onClose: () => setToast(null),
          } as any)}
        />
      )}
    </ToastContext.Provider>
  );
}
