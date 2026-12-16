import { Input } from "../../ui";

interface Props {
  value: string;
  confirmed: boolean;
  onChange: (value: string, confirmed: boolean) => void;
}

export function TaskExpectation({ value, confirmed, onChange }: Props) {
  return (
    <div className="case-task-expectation">
      <label className="case-field">
        <span>预期结果</span>
        <Input
          size="sm"
          placeholder="描述操作后应看到的结果"
          value={value}
          onChange={event => onChange(event.target.value, false)}
        />
      </label>
      <label>
        <input
          type="checkbox"
          disabled={!value.trim()}
          checked={confirmed}
          onChange={event => onChange(value, event.target.checked)}
        />
        已核对预期结果
      </label>
    </div>
  );
}
