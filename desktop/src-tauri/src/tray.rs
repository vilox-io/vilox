use serde::Deserialize;
use tauri::{
    menu::{Menu, MenuItem},
    tray::TrayIconBuilder,
    Manager, Wry,
};

pub struct StatusMenu {
    engine: MenuItem<Wry>,
    devices: MenuItem<Wry>,
    tasks: MenuItem<Wry>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Status {
    online: bool,
    workspace: String,
    devices: usize,
    loaded_active_runs: usize,
}

pub fn install(app: &tauri::App) -> tauri::Result<()> {
    let engine = MenuItem::with_id(
        app,
        "engine-state",
        "执行引擎：尚未确认",
        false,
        None::<&str>,
    )?;
    let devices = MenuItem::with_id(app, "device-count", "设备：尚未读取", false, None::<&str>)?;
    let tasks = MenuItem::with_id(
        app,
        "task-count",
        "工作区运行：尚未读取",
        false,
        None::<&str>,
    )?;
    let open = MenuItem::with_id(app, "open-studio", "打开 Vilox Studio", true, None::<&str>)?;
    let quit = MenuItem::with_id(
        app,
        "quit-studio",
        "退出 Studio（引擎继续运行）",
        true,
        None::<&str>,
    )?;
    let menu = Menu::with_items(app, &[&engine, &devices, &tasks, &open, &quit])?;
    let mut builder = TrayIconBuilder::with_id("vilox-status")
        .title("V")
        .tooltip("Vilox Studio · 状态尚未确认")
        .menu(&menu)
        .on_menu_event(|app, event| match event.id.as_ref() {
            "open-studio" => {
                if let Some(window) = app.get_webview_window("main") {
                    let _ = window.show();
                    let _ = window.set_focus();
                }
            }
            "quit-studio" => app.exit(0),
            _ => {}
        });
    if let Some(icon) = app.default_window_icon() {
        builder = builder.icon(icon.clone());
    }
    builder.build(app)?;
    app.manage(StatusMenu {
        engine,
        devices,
        tasks,
    });
    Ok(())
}

#[tauri::command]
pub fn studio_tray_status(
    app: tauri::AppHandle,
    state: tauri::State<'_, StatusMenu>,
    status: Status,
) -> Result<(), String> {
    let engine = if status.online {
        "执行引擎：在线"
    } else {
        "执行引擎：离线 · 设备状态不可用"
    };
    state
        .engine
        .set_text(engine)
        .map_err(|error| error.to_string())?;
    state
        .devices
        .set_text(if status.online {
            format!("已发现设备：{}", status.devices)
        } else {
            "设备：不可用".into()
        })
        .map_err(|error| error.to_string())?;
    let tasks = if status.online && !status.workspace.is_empty() {
        format!(
            "{} · 已加载运行中：{}",
            status.workspace, status.loaded_active_runs
        )
    } else {
        "工作区运行：不可用".into()
    };
    state
        .tasks
        .set_text(&tasks)
        .map_err(|error| error.to_string())?;
    if let Some(tray) = app.tray_by_id("vilox-status") {
        tray.set_tooltip(Some(format!("Vilox Studio · {engine}\n{tasks}")))
            .map_err(|error| error.to_string())?;
    }
    Ok(())
}
