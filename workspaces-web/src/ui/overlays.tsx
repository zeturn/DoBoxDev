import { useCallback, useEffect, useRef, type ReactNode } from "react";
import { Modal as WcModal } from "@zeturn/watercolor-react";
import { Button } from "./Button";

/** Watercolor moves the focus to the first control whenever `onClose` is a new function, so it gets one that never changes. */
function useStable(onClose?: () => void) {
  const latest = useRef(onClose);
  latest.current = onClose;
  return useCallback(() => latest.current?.(), []);
}

interface ModalProps {
  open: boolean;
  onClose: () => void;
  title?: string;
  size?: "sm" | "md" | "lg" | "xl";
  footer?: ReactNode;
  children?: ReactNode;
}

export function Modal({ onClose, ...props }: ModalProps) {
  // The library puts the focus on its close button. A form should start in its first field.
  useEffect(() => {
    if (!props.open) return;
    const timer = window.setTimeout(() => {
      const dialogs = document.querySelectorAll('[role="dialog"]');
      dialogs[dialogs.length - 1]?.querySelector<HTMLElement>("input, textarea")?.focus();
    }, 50);
    return () => clearTimeout(timer);
  }, [props.open]);
  return <WcModal {...(props as any)} onClose={useStable(onClose)} />;
}

interface ConfirmDialogProps {
  isOpen: boolean;
  title: string;
  message: string;
  confirmText?: string;
  cancelText?: string;
  onConfirm: () => void;
  onCancel: () => void;
  variant?: "danger" | "default";
}

export function ConfirmDialog({ isOpen, title, message, confirmText, cancelText, onConfirm, onCancel, variant = "default" }: ConfirmDialogProps) {
  return (
    <Modal
      open={isOpen}
      onClose={onCancel}
      title={title}
      size="sm"
      footer={
        <>
          <Button onClick={onCancel}>{cancelText ?? "Cancel"}</Button>
          <Button tone={variant === "danger" ? "danger" : "primary"} onClick={onConfirm}>
            {confirmText ?? "Confirm"}
          </Button>
        </>
      }
    >
      <p className="ws-confirm-text">{message}</p>
    </Modal>
  );
}
