import { useRef, type KeyboardEvent } from "react";

export interface SegmentedItem {
  id: string;
  label: string;
  count?: number;
}

export interface SegmentedControlProps {
  items: SegmentedItem[];
  value: string;
  onChange: (id: string) => void;
  ariaLabel?: string;
  className?: string;
}

export function SegmentedControl({
  items,
  value,
  onChange,
  ariaLabel,
  className = "",
}: SegmentedControlProps) {
  const refs = useRef<Array<HTMLButtonElement | null>>([]);

  function move(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    let next = index;
    if (event.key === "ArrowRight") next = (index + 1) % items.length;
    else if (event.key === "ArrowLeft") next = (index - 1 + items.length) % items.length;
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = items.length - 1;
    else return;
    event.preventDefault();
    onChange(items[next].id);
    refs.current[next]?.focus();
  }

  return (
    <div className={["ui-segmented", className].filter(Boolean).join(" ")} role="group" aria-label={ariaLabel}>
      {items.map((item, index) => {
        const selected = item.id === value;
        return (
          <button
            key={item.id}
            ref={element => { refs.current[index] = element; }}
            type="button"
            className={"ui-segmented-item" + (selected ? " is-selected" : "")}
            aria-pressed={selected}
            tabIndex={selected ? 0 : -1}
            onClick={() => onChange(item.id)}
            onKeyDown={event => move(event, index)}
          >
            <span>{item.label}</span>
            {item.count !== undefined && <span className="ui-segmented-count">{item.count}</span>}
          </button>
        );
      })}
    </div>
  );
}
