import type { ButtonHTMLAttributes, ComponentType, ReactNode } from "react";
import { Button as WcButton, IconButton as WcIconButton } from "@zeturn/watercolor-react";
import Icon from "@zeturn/watercolor-react/Icon";

type Tone = "primary" | "secondary" | "danger" | "ghost";

export interface ButtonProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "color"> {
  /** primary: the one main action. secondary: outlined. ghost: text only. danger: destructive. */
  tone?: Tone;
  size?: "xs" | "sm" | "md" | "lg";
  loading?: boolean;
  fullWidth?: boolean;
  icon?: ComponentType<any>;
  endIcon?: ReactNode;
}

const LOOK = {
  primary: { variant: "primary", buttonStyle: "filled" },
  secondary: { variant: "secondary", buttonStyle: "outlined" },
  danger: { variant: "error", buttonStyle: "filled" },
  ghost: { variant: "secondary", buttonStyle: "default" },
} as const;

/** Watercolor draws every button as plain text unless `buttonStyle` is set, so the tone decides both. */
export function Button({ tone = "secondary", size = "sm", icon, ...props }: ButtonProps) {
  const Base = WcButton as unknown as ComponentType<Record<string, unknown>>;
  return <Base {...LOOK[tone]} size={size} startIcon={icon ? <Icon component={icon} size={16} decorative /> : null} {...props} />;
}

export interface IconButtonProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "color"> {
  icon: ComponentType<any>;
  /** Spoken name and hover text. */
  label: string;
  size?: "sm" | "md" | "lg";
  color?: "default" | "primary" | "error";
  iconSize?: number;
}

export function IconButton({ icon, label, size = "sm", iconSize = 16, ...props }: IconButtonProps) {
  const Base = WcIconButton as unknown as ComponentType<Record<string, unknown>>;
  return (
    <Base size={size} aria-label={label} title={label} {...props}>
      <Icon component={icon} size={iconSize} decorative />
    </Base>
  );
}
