import type { SelectHTMLAttributes } from "react";
import { ChevronDown } from "lucide-react";

export interface SelectProps extends SelectHTMLAttributes<HTMLSelectElement> {
  invalid?: boolean;
}

export function Select({ invalid, className = "", children, ...rest }: SelectProps) {
  return (
    <span className="ui-select-wrap">
      <select
        {...rest}
        className={["ui-select", invalid ? "is-invalid" : "", className].filter(Boolean).join(" ")}
        aria-invalid={invalid || rest["aria-invalid"]}
      >
        {children}
      </select>
      <ChevronDown className="ui-select-chevron" size={16} strokeWidth={1.75} aria-hidden="true" />
    </span>
  );
}
