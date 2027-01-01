import { Check, Monitor, Moon, Sun } from "lucide-react";
import { ACCENTS, useAccent, useThemeMode, type ThemeMode } from "../../theme";

const MODES: Array<{ id: ThemeMode; label: string; icon: typeof Monitor }> = [
  { id: "system", label: "跟随系统", icon: Monitor },
  { id: "light", label: "浅色", icon: Sun },
  { id: "dark", label: "深色", icon: Moon },
];

/* 外观:浅色/深色/跟随系统,加主题色。只影响 studio 的视觉外壳,
   不写回任何 engine 状态——这是纯客户端偏好。 */
export function Appearance() {
  const [mode, setMode] = useThemeMode();
  const [accent, setAccent] = useAccent();

  return (
    <section className="settings-section" aria-label="外观">
      <div className="settings-section-head">
        <div>
          <h3>外观</h3>
          <p className="settings-note">Studio 的颜色外观,只影响这个界面,不影响设备和报告。</p>
        </div>
      </div>

      <div className="settings-group">
        <span className="settings-group-label">颜色模式</span>
        <div className="appearance-modes" role="radiogroup" aria-label="颜色模式">
          {MODES.map(item => {
            const selected = mode === item.id;
            return (
              <label
                key={item.id}
                className={"appearance-mode" + (selected ? " is-selected" : "")}
              >
                <input
                  type="radio"
                  name="appearance-mode"
                  value={item.id}
                  checked={selected}
                  onChange={() => setMode(item.id)}
                />
                <span className={"appearance-mode-swatch appearance-mode-swatch--" + item.id} aria-hidden="true">
                  <item.icon size={15} strokeWidth={1.75} />
                </span>
                <span className="appearance-mode-label">{item.label}</span>
                {selected && <Check size={14} strokeWidth={2.25} className="appearance-mode-check" aria-hidden="true" />}
              </label>
            );
          })}
        </div>
      </div>

      <div className="settings-group">
        <span className="settings-group-label">主题色</span>
        <div className="appearance-accents" role="radiogroup" aria-label="主题色">
          {ACCENTS.map(item => {
            const selected = accent === item.id;
            return (
              <label
                key={item.id || "default"}
                className={"appearance-accent" + (selected ? " is-selected" : "")}
                title={item.label}
              >
                <input
                  type="radio"
                  name="appearance-accent"
                  value={item.id}
                  checked={selected}
                  onChange={() => setAccent(item.id)}
                />
                <span
                  className="appearance-accent-dot"
                  style={{ background: item.color }}
                  aria-hidden="true"
                >
                  {selected && <Check size={12} strokeWidth={2.5} className="appearance-accent-check" />}
                </span>
                <span className="appearance-accent-label">{item.label}</span>
              </label>
            );
          })}
        </div>
      </div>
    </section>
  );
}
