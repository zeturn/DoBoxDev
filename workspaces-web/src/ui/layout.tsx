import type { ReactNode } from "react";
import { Menu as WcMenu, Page as WcPage } from "@zeturn/watercolor-react";
import MoreHorizontal from "@zeturn/watercolor-icons-lucide-react/MoreHorizontal";
import { IconButton } from "./Button";

interface PageProps {
  title: ReactNode;
  description?: ReactNode;
  /** Buttons at the right of the title. */
  actions?: ReactNode;
  size?: "sm" | "md" | "lg" | "xl" | "full";
  children?: ReactNode;
}

/** Every ordinary page: title, short text, actions, content. */
export function Page({ title, description, actions, size = "lg", children }: PageProps) {
  return (
    <WcPage size={size} gutter="md" className="ws-page">
      <header className="ws-page-head">
        <div className="ws-page-heading">
          <h1>{title}</h1>
          {description && <p>{description}</p>}
        </div>
        {actions && <div className="ws-page-actions">{actions}</div>}
      </header>
      {children}
    </WcPage>
  );
}

export type MenuItem = {
  key: string;
  label?: ReactNode;
  icon?: ReactNode;
  danger?: boolean;
  disabled?: boolean;
  divider?: boolean;
  onSelect?: () => void;
};

interface MenuProps {
  items: MenuItem[];
  /** What opens the menu. Three dots when left out. */
  trigger?: ReactNode;
  label: string;
  placement?: "bottom-start" | "bottom-end" | "top-start" | "top-end";
  className?: string;
}

export function Menu({ items, trigger, label, placement = "bottom-end", className }: MenuProps) {
  return (
    <WcMenu
      {...({
        items: items.map((item) => ({
          ...item,
          label: item.danger ? <span className="ws-danger-text">{item.label}</span> : item.label,
        })),
        placement,
        className,
        onSelect: (item: MenuItem) => items.find((i) => i.key === item.key)?.onSelect?.(),
        triggerContent: trigger ?? <IconButton icon={MoreHorizontal} label={label} aria-haspopup="menu" />,
      } as any)}
    />
  );
}
