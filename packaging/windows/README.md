# Windows Installer (`packaging/windows`)

Inno Setup 6 installer for **Obelo Server** (`windows_amd64` via `x64compatible`
and `windows_arm64` via native `arm64`, Windows 10+), supporting both a
desktop-friendly **Basic Install (System Tray App)** and a headless **Advanced
Install (Windows Service)**.

## Installation Modes

| Aspect | Basic Install (Default) | Advanced Install (Windows Service) |
| --- | --- | --- |
| Runtime | `obelo-tray.exe` supervising sibling `obelo.exe` in the user's session | Native Windows Service (`obelo` / `Obelo Server`) running `obelo.exe` in Session 0 |
| Mapped network drives (`Z:\Media`) | Supported natively | Not visible in Session 0 — use UNC paths (`\\server\share\Media`) |
| Data & config root | `%LOCALAPPDATA%\Obelo` (`data`, `logs\obelo.log`, `obelo.env`) | `%ProgramData%\Obelo` (`data`, `logs\obelo.log`, `obelo.env`) |
| Auto-start | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` value `Obelo` (synced 1:1 with tray menu) | SCM automatic startup (`start= auto`) with crash recovery |
| Bundled binaries in `{app}` | `obelo.exe`, `obelo-tray.exe`, `ffmpeg.exe`, `ffprobe.exe` | `obelo.exe`, `ffmpeg.exe`, `ffprobe.exe` |

## Wizard Flow

1. **Welcome & License** (`LICENSE`)
2. **Choose Installation Mode** — mutually exclusive radio choice defaulting to
   **Basic Install**, or automatically pre-selecting the previously installed
   mode from `HKLM\Software\Obelo\InstallMode` during upgrades.
3. **Important: Windows Service & Network Shares** — shown whenever **Advanced
   Install** is selected (skipped in Basic mode). Explains Session 0 UNC path
   requirements (`\\server\share\Media`), `%ProgramData%\Obelo` paths, and
   `services.msc` / `sc start|stop obelo` management.
4. **Destination Folder** (default `C:\Program Files\Obelo`) & **Start Menu**
   (Basic mode only)
5. **Additional Tasks**:
   - *Start Obelo automatically at login* (Basic mode, checked by default)
   - *Create a desktop shortcut* (Basic mode, unchecked by default)
   - *Allow Obelo through Windows Defender Firewall (LAN access & mDNS
     discovery)* (both modes, checked by default)

## System Touchpoints & Hygiene

- **Registry**:
  - `HKLM\Software\Obelo` (`InstallMode`, `InstallDir`) — removed on uninstall.
  - `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` value `Obelo` =
    `"{app}\obelo-tray.exe"` (Basic mode with auto-start task) — matches
    `cmd/obelo-tray/registry_windows.go` 1:1; removed when switching to
    Advanced mode or uninstalling.
  - *Over-the-shoulder UAC note*: if a non-admin user elevates with a different
    administrator account, `HKCU` during setup targets the elevating account;
    the logged-in user can toggle **Start at Login** from the Obelo tray menu
    at any time without elevation. On Finish, `obelo-tray.exe` is launched with
    `runasoriginaluser` so it always runs non-elevated in the logged-in user's
    session.
- **Windows Service (Advanced mode)**:
  - Registers `obelo` (`DisplayName="Obelo Server"`), sets description and
    restart-on-failure actions (`5s / 10s / 30s`, reset `86400s`), and starts
    the service.
  - Upgrades update `binPath` and `DisplayName` via `sc.exe config` without
    overwriting a custom service logon account configured for SMB UNC shares.
  - Switching Advanced -> Basic or uninstalling stops (up to 15s wait for
    `SERVICE_STOPPED`) and deletes the `obelo` service.
- **Graceful Stop on Upgrade / Uninstall**:
  - Posts `WM_CLOSE` to `ObeloTrayWindowClass`, waits up to 12s for
    `obelo-tray.exe` to drain `obelo.exe` via `OBELO_SHUTDOWN_EVENT` and exit
    (falling back to `taskkill /F /T /IM obelo-tray.exe` only if stuck).
  - Stops the `obelo` Windows Service (up to 15s wait) before overwriting
    binaries.
- **Windows Defender Firewall**:
  - Adds a program-scoped inbound allow rule named `Obelo Server` for
    `{app}\obelo.exe` (covering HTTP, HTTPS, custom `OBELO_LISTEN_ADDR`, and
    UDP mDNS 5353), deduplicated on upgrade and removed on uninstall.
- **User Data Preservation**:
  - Uninstalling **never** deletes `%LOCALAPPDATA%\Obelo` or
    `%ProgramData%\Obelo` (SQLite database, caches, logs, and `obelo.env` are
    always preserved).

## Building Locally (Windows)

Prerequisites: [Go](https://go.dev/) and
[Inno Setup 6](https://jrsoftware.org/isinfo.php) (`ISCC.exe` on `PATH` or in
`C:\Program Files (x86)\Inno Setup 6\ISCC.exe`).

```powershell
# Using the Windows amd64 release zip produced by scripts/package-release.sh
# (-Arch defaults to amd64):
pwsh -File scripts/package-windows-installer.ps1 `
  -Version 0.2.0 `
  -Arch amd64 `
  -ArchivePath dist\obelo_0.2.0_windows_amd64.zip `
  -OutDir dist

# Using the Windows arm64 release zip produced by scripts/package-release.sh:
pwsh -File scripts/package-windows-installer.ps1 `
  -Version 0.2.0 `
  -Arch arm64 `
  -ArchivePath dist\obelo_0.2.0_windows_arm64.zip `
  -OutDir dist

# Or using an already-extracted directory and a pre-built obelo-tray.exe:
pwsh -File scripts/package-windows-installer.ps1 `
  -Version 0.2.0 `
  -Arch amd64 `
  -ArchivePath dist\obelo_0.2.0_windows_amd64 `
  -TrayBinaryPath dist\obelo-tray.exe `
  -OutDir dist
```

Outputs:
- `dist\obelo_<version>_windows_amd64_setup.exe` (`-Arch amd64`, default; `ArchitecturesAllowed=x64compatible`)
- `dist\obelo_<version>_windows_arm64_setup.exe` (`-Arch arm64`; `ArchitecturesAllowed=arm64`)

## Silent / Unattended Install

```powershell
# Basic (System Tray) silent install (replace amd64 with arm64 on Windows ARM64):
.\obelo_0.2.0_windows_amd64_setup.exe /VERYSILENT /NORESTART /INSTALLMODE=basic

# Advanced (Windows Service) silent install (replace amd64 with arm64 on Windows ARM64):
.\obelo_0.2.0_windows_amd64_setup.exe /VERYSILENT /NORESTART /INSTALLMODE=service
```
