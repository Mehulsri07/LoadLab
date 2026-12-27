// LoadLab desktop shell: starts the Docker Compose stack, waits for it to be
// healthy, then shows the dashboard served by Nginx on http://localhost.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::io::{Read, Write};
use std::net::TcpStream;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::thread;
use std::time::{Duration, Instant};

use tauri::webview::NewWindowResponse;
use tauri::{WebviewUrl, WebviewWindow, WebviewWindowBuilder};

const DASHBOARD: &str = "http://localhost/";

fn main() {
    tauri::Builder::default()
        .setup(|app| {
            let window = WebviewWindowBuilder::new(app, "main", WebviewUrl::App("index.html".into()))
                .title("LoadLab")
                .inner_size(1320.0, 880.0)
                .center()
                .background_color(tauri::window::Color(19, 20, 23, 255)) // no white flash before the page paints
                // Grafana and Prometheus links use target="_blank"; open them in their own window
                .on_new_window(|_, _| NewWindowResponse::Allow)
                .build()?;
            thread::spawn(move || {
                if let Err(err) = start_stack(&window) {
                    step(&window, &err, "error");
                }
            });
            Ok(())
        })
        .run(tauri::generate_context!())
        .expect("failed to run LoadLab");
}

fn start_stack(window: &WebviewWindow) -> Result<(), String> {
    let root = project_root().ok_or("Could not find docker-compose.yml. Set LOADLAB_DIR to the LoadLab folder.")?;

    step(window, "Checking Docker", "active");
    if !run(&root, "docker", &["info"]).is_ok() {
        step(window, "Starting Docker Desktop (this can take a minute)", "active");
        run(&root, "docker", &["desktop", "start", "--timeout", "180"])
            .map_err(|e| format!("Docker is not running and could not be started.\n{e}"))?;
    }

    step(window, "docker compose up -d --build", "active");
    run(&root, "docker", &["compose", "up", "-d", "--build"])?;

    for (name, path) in [("backend", "/api/health"), ("Grafana", "/grafana/api/health")] {
        step(window, &format!("Waiting for {name} to report healthy"), "active");
        let deadline = Instant::now() + Duration::from_secs(90);
        while !healthy(path) {
            if Instant::now() > deadline {
                return Err(format!("{name} did not become healthy within 90 seconds. Check `docker compose ps`."));
            }
            thread::sleep(Duration::from_millis(500));
        }
    }

    step(window, "Stack is up", "done");
    let url = DASHBOARD.parse().expect("valid url");
    window.navigate(url).map_err(|e| e.to_string())
}

/// The folder holding docker-compose.yml: $LOADLAB_DIR, else the nearest parent of
/// the executable, else the repo this binary was compiled from.
fn project_root() -> Option<PathBuf> {
    let has_compose = |p: &Path| p.join("docker-compose.yml").is_file();
    if let Some(dir) = std::env::var_os("LOADLAB_DIR").map(PathBuf::from) {
        return has_compose(&dir).then_some(dir);
    }
    let exe = std::env::current_exe().ok()?;
    exe.ancestors()
        .find(|p| has_compose(p))
        .map(Path::to_path_buf)
        .or_else(|| {
            let built_from = Path::new(env!("CARGO_MANIFEST_DIR")).parent()?;
            has_compose(built_from).then(|| built_from.to_path_buf())
        })
}

/// Runs a command in `dir` without flashing a console window; returns stderr on failure.
fn run(dir: &Path, program: &str, args: &[&str]) -> Result<(), String> {
    let mut cmd = Command::new(program);
    // No stdin: from a GUI process compose otherwise waits on it and never returns
    cmd.args(args).current_dir(dir).stdin(Stdio::null());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        cmd.creation_flags(CREATE_NO_WINDOW);
    }
    let out = cmd.output().map_err(|e| format!("Could not run {program}: {e}"))?;
    if out.status.success() {
        Ok(())
    } else {
        Err(String::from_utf8_lossy(&out.stderr).trim().to_string())
    }
}

/// True when GET http://localhost{path} answers 200 through Nginx.
fn healthy(path: &str) -> bool {
    let Ok(mut stream) = TcpStream::connect_timeout(&"127.0.0.1:80".parse().unwrap(), Duration::from_secs(1)) else {
        return false;
    };
    let _ = stream.set_read_timeout(Some(Duration::from_secs(2)));
    let request = format!("GET {path} HTTP/1.0\r\nHost: localhost\r\n\r\n");
    if stream.write_all(request.as_bytes()).is_err() {
        return false;
    }
    let mut buf = [0u8; 16];
    stream.read(&mut buf).map(|n| buf[..n].starts_with(b"HTTP/1.1 200")).unwrap_or(false)
}

fn step(window: &WebviewWindow, text: &str, state: &str) {
    let js = format!("window.step({:?}, {:?})", text, state);
    let _ = window.eval(&js);
}
