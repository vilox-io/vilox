import type { InputHTMLAttributes, ReactNode } from "react";

export type InputSize = "md" | "sm";

export interface InputProps extends Omit<InputHTMLAttributes<HTMLInputElement>, "size"> {
  size?: InputSize;
  icon?: ReactNode;
  invalid?: boolean;
}

export function Input({ size = "md", icon, invalid, className = "", ...rest }: InputProps) {
  const input = (
    <input
      {...rest}
      className={[
        "ui-input",
        "ui-input--" + size,
        invalid ? "is-invalid" : "",
        icon ? "ui-input--with-icon" : "",
        className,
      ].filter(Boolean).join(" ")}
      aria-invalid={invalid || rest["aria-invalid"]}
    />
  );
  if (!icon) return input;
  return (
    <span className="ui-input-wrap">
      <span className="ui-input-icon" aria-hidden="true">{icon}</span>
      {input}
    </span>
  );
}
