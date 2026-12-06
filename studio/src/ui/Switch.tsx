import { useId } from "react";

export interface SwitchProps {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: string;
  ariaLabel?: string;
  disabled?: boolean;
  disabledReason?: string;
}

export function Switch({ checked, onChange, label, ariaLabel, disabled, disabledReason }: SwitchProps) {
  const id = useId();
  return (
    <span className="ui-switch-wrap">
      {label && <label className="ui-switch-label" htmlFor={id}>{label}</label>}
      {disabledReason && <span className="ui-switch-reason" id={id + "-reason"}>{disabledReason}</span>}
      <button
        id={id}
        type="button"
        role="switch"
        className={"ui-switch" + (checked ? " is-on" : "")}
        aria-checked={checked}
        aria-label={ariaLabel ?? label}
        aria-describedby={disabledReason ? id + "-reason" : undefined}
        disabled={disabled || Boolean(disabledReason)}
        onClick={() => onChange(!checked)}
      >
        <span aria-hidden="true" />
      </button>
    </span>
  );
}
