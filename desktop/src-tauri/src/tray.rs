use tauri::{
    menu::{Menu, MenuItem},
    tray::TrayIconBuilder,
    Manager,
};

pub fn install(app: &tauri::App) -> tauri::Result<()> {
    let open = MenuItem::with_id(app, "open-studio", "打开 Vilox Studio", true, None::<&str>)?;
    let quit = MenuItem::with_id(
        app,
        "quit-studio",
        "退出 Studio（引擎继续运行）",
        true,
        None::<&str>,
    )?;
    let menu = Menu::with_items(app, &[&open, &quit])?;
    let mut builder = TrayIconBuilder::with_id("vilox-status")
        .title("V")
        .tooltip("Vilox Studio")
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
    Ok(())
}
