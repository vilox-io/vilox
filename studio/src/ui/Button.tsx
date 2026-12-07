import { useId, type ButtonHTMLAttributes, type ReactNode } from "react";

export type ButtonVariant = "primary" | "secondary" | "ghost" | "danger";
export type ButtonSize = "md" | "sm";

export interface ButtonProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "disabled"> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  disabledReason?: string;
  disabled?: boolean;
  icon?: ReactNode;
}

export function Button({
  variant = "secondary",
  size = "md",
  disabledReason,
  disabled,
  icon,
  className = "",
  children,
  "aria-describedby": describedBy,
  title,
  ...rest
}: ButtonProps) {
  const reasonId = useId();
  const IDs = [describedBy, disabledReason ? reasonId : ""].filter(Boolean).join(" ") || undefined;
  return (
    <span className={"ui-button-wrap ui-button-wrap--" + size}>
      {disabledReason && <span id={reasonId} className="ui-button-reason">{disabledReason}</span>}
      <button
        {...rest}
        className={[
          "ui-button",
          "ui-button--" + variant,
          "ui-button--" + size,
          className,
        ].filter(Boolean).join(" ")}
        disabled={disabled || Boolean(disabledReason)}
        aria-describedby={IDs}
        title={title ?? disabledReason}
      >
        {icon && <span className="ui-button-icon" aria-hidden="true">{icon}</span>}
        {children}
      </button>
    </span>
  );
}
