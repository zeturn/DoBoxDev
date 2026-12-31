import {
  useEffect,
  useId,
  useRef,
  type ComponentType,
  type CSSProperties,
  type InputHTMLAttributes,
  type ReactNode,
  type Ref,
  type TextareaHTMLAttributes,
} from "react";
import {
  Select as WcSelect,
  TextField as WcTextField,
} from "@zeturn/watercolor-react";

type Native = Omit<InputHTMLAttributes<HTMLInputElement>, "size" | "onChange" | "value"> &
  Pick<TextareaHTMLAttributes<HTMLTextAreaElement>, "rows">;

export interface TextFieldProps extends Native {
  value: string | number;
  /** Gets the text, not the event. */
  onChange: (value: string) => void;
  label?: string;
  helperText?: string;
  error?: string;
  size?: "sm" | "md";
  multiline?: boolean;
  startAdornment?: ReactNode;
  endAdornment?: ReactNode;
  /** For the box around the field. */
  className?: string;
  style?: CSSProperties;
  inputRef?: Ref<any>;
}

/**
 * Watercolor's TextField. It makes up a new id on every render and takes 0 for
 * "empty", so both are settled here. A ref to the field itself goes in `inputRef`.
 */
export function TextField({ id, value, onChange, size = "sm", readOnly, inputRef, ...props }: TextFieldProps) {
  const Base = WcTextField as unknown as ComponentType<Record<string, unknown>>;
  const own = useId();
  const fieldId = id ?? own;
  useEffect(() => {
    const field = document.getElementById(fieldId);
    if (typeof inputRef === "function") inputRef(field);
    else if (inputRef) (inputRef as { current: unknown }).current = field;
  }, [fieldId, inputRef]);
  return (
    <Base
      fullWidth
      variant="outlined"
      {...props}
      id={fieldId}
      size={size}
      readonly={readOnly}
      value={value == null ? "" : String(value)}
      onChange={(event: { target: { value: string } }) => onChange(event.target.value)}
    />
  );
}

export type SelectOption = { value: string; label: string; disabled?: boolean };

interface SelectProps {
  value: string;
  options: SelectOption[];
  onChange: (value: string) => void;
  /** Shown above the field. */
  label?: string;
  /** Spoken name when there is no visible label. */
  ariaLabel?: string;
  placeholder?: string;
  size?: "sm" | "md";
  disabled?: boolean;
  className?: string;
  style?: CSSProperties;
}

export function Select({ label, ariaLabel, onChange, className = "", style, size = "sm", placeholder, ...props }: SelectProps) {
  const Base = WcSelect as unknown as ComponentType<Record<string, unknown>>;
  const wrap = useRef<HTMLDivElement | null>(null);
  const spoken = ariaLabel ?? label ?? "";
  // The library shows its placeholder for an empty value, even when "" is one of the options,
  // and nothing at all for a value that is not in the list.
  const emptyLabel = props.options.find((option) => option.value === "")?.label;
  const shownWhenUnmatched = placeholder ?? (props.value || emptyLabel || "");
  useEffect(() => {
    if (spoken) wrap.current?.querySelector('[role="combobox"]')?.setAttribute("aria-label", spoken);
  }, [spoken]);
  return (
    <div ref={wrap} className={`ws-select ${className}`} style={style}>
      {label && <span className="ws-field-label">{label}</span>}
      <Base
        {...props}
        fullWidth
        variant="outlined"
        size={size}
        placeholder={shownWhenUnmatched}
        maxHeight={280}
        onChange={(event: { target: { value: string } }) => onChange(event.target.value)}
      />
    </div>
  );
}
