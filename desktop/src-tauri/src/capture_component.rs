// Capture executes in the containing app's signed main executable, before Tauri.
// Load the macOS15 component only in this mode: ordinary Studio retains its
// existing minimum OS and has no dependency on a running capture process.
#[cfg(target_os = "macos")]
pub fn dispatch() -> Option<i32> {
    use std::ffi::{CString, c_char, c_int, c_void};
    use std::os::unix::ffi::OsStrExt;
    unsafe extern "C" {
        fn dlopen(path: *const c_char, mode: c_int) -> *mut c_void;
        fn dlsym(handle: *mut c_void, symbol: *const c_char) -> *mut c_void;
        fn dlclose(handle: *mut c_void) -> c_int;
    }
    let mut args = std::env::args_os();
    let executable = args.next()?;
    if args.next().as_deref() != Some(std::ffi::OsStr::new("--capture-component")) { return None; }
    let path = match std::env::current_exe().ok().and_then(|p| p.parent()?.parent().map(|p| p.join("Frameworks/libViloxCaptureController.dylib"))) {
        Some(path) => path,
        None => { eprintln!("IOS_SIMULATOR_CAPTURE_HOST_PATH_UNAVAILABLE"); return Some(1); }
    };
    let path = CString::new(path.as_os_str().as_bytes()).expect("OS path contains NUL");
    let values: Vec<CString> = std::iter::once(executable).chain(args)
        .map(|s| CString::new(s.as_os_str().as_bytes()).expect("OS argument contains NUL")).collect();
    let pointers: Vec<*const c_char> = values.iter().map(|s| s.as_ptr()).collect();
    unsafe {
        let library = dlopen(path.as_ptr(), 2); // RTLD_NOW; absolute, signed bundle path.
        if library.is_null() { eprintln!("IOS_SIMULATOR_CAPTURE_HOST_COMPONENT_UNAVAILABLE"); return Some(1); }
        let symbol = dlsym(library, c"vilox_capture_main".as_ptr());
        if symbol.is_null() { dlclose(library); eprintln!("IOS_SIMULATOR_CAPTURE_HOST_ABI_INVALID"); return Some(1); }
        let run: unsafe extern "C" fn(c_int, *const *const c_char) -> c_int = std::mem::transmute(symbol);
        let result = run(pointers.len() as c_int, pointers.as_ptr());
        dlclose(library);
        Some(result)
    }
}
#[cfg(not(target_os = "macos"))]
pub fn dispatch() -> Option<i32> { None }
