; Obelo Server - Windows Installer (Inno Setup 6)
;
; Supports two mutually exclusive installation modes:
;   1. Basic Install (Default - System Tray App):
;      Installs obelo.exe, obelo-tray.exe, and bundled FFmpeg tools. Runs Obelo
;      under the logged-in user session via obelo-tray.exe so mapped network
;      drives (e.g. Z:\Media) work seamlessly. Data & config live in:
;        %LOCALAPPDATA%\Obelo
;   2. Advanced Install (Windows Service):
;      Installs obelo.exe and bundled FFmpeg tools and registers the native
;      "obelo" ("Obelo Server") Windows Service so Obelo runs in Session 0 even
;      when nobody is logged in. Data, logs, and obelo.env live in:
;        %ProgramData%\Obelo
;
; Build parameters passed by scripts/package-windows-installer.ps1:
;   /DMyAppVersion=<version>               (no leading "v", e.g. 0.2.0)
;   /DMyArch=amd64|arm64                   (target Windows architecture, default amd64)
;   /DMyStageDir=<path-to-staged-files>    (obelo.exe, obelo-tray.exe, ffmpeg.exe,
;                                           ffprobe.exe, LICENSE, README.md,
;                                           FFMPEG-LICENSE.txt, FFMPEG-SOURCE.txt,
;                                           obelo.ico, obelo.env)
;   /DMyOutputDir=<output-dir>             (e.g. dist)
;   /DMyOutputBaseFilename=<base-name>     (e.g. obelo_0.2.0_windows_amd64_setup)
;   /DMyIconPath=<path-to-obelo.ico>       (packaging\assets\obelo.ico)
;   /DMyLicensePath=<path-to-LICENSE>      (LICENSE)
;
; Silent / unattended install switches:
;   /VERYSILENT /INSTALLMODE=basic
;   /VERYSILENT /INSTALLMODE=service

#ifndef MyAppVersion
  #define MyAppVersion "0.0.0-dev"
#endif
#ifndef MyArch
  #define MyArch "amd64"
#endif
#ifndef MyStageDir
  #define MyStageDir "..\..\dist\windows-stage"
#endif
#ifndef MyOutputDir
  #define MyOutputDir "..\..\dist"
#endif
#ifndef MyOutputBaseFilename
  #define MyOutputBaseFilename "obelo_" + MyAppVersion + "_windows_" + MyArch + "_setup"
#endif
#ifndef MyIconPath
  #define MyIconPath "..\assets\obelo.ico"
#endif
#ifndef MyLicensePath
  #define MyLicensePath "..\..\LICENSE"
#endif

; Strip any semver pre-release (-dev, -rc.1) or build metadata (+...) suffix so
; VersionInfoVersion stays strictly numeric for Windows PE version resources.
#if Pos("-", MyAppVersion) > 0
  #define MyNumericVersion Copy(MyAppVersion, 1, Pos("-", MyAppVersion) - 1)
#else
  #define MyNumericVersion MyAppVersion
#endif
#if Pos("+", MyNumericVersion) > 0
  #define MyNumericVersion Copy(MyNumericVersion, 1, Pos("+", MyNumericVersion) - 1)
#endif

#define MyAppName "Obelo Server"
#define MyAppPublisher "Obelo"
#define MyAppURL "https://github.com/goozakdev/obelo-server"
#define MyAppSupportURL "https://github.com/goozakdev/obelo-server/issues"
#define MyAppUpdatesURL "https://github.com/goozakdev/obelo-server/releases"

[Setup]
; Fixed stable GUID so upgrades and uninstalls always recognize existing installs.
; Opening "{" is doubled ("{{") per Inno Setup constant-escaping rules.
AppId={{7B6E8D42-3A9F-4C5E-9F1A-6D8C2B4E10F3}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppVerName={#MyAppName} {#MyAppVersion}
AppPublisher={#MyAppPublisher}
AppPublisherURL={#MyAppURL}
AppSupportURL={#MyAppSupportURL}
AppUpdatesURL={#MyAppUpdatesURL}
VersionInfoVersion={#MyNumericVersion}
VersionInfoTextVersion={#MyAppVersion}
VersionInfoCompany={#MyAppPublisher}
VersionInfoDescription={#MyAppName} Installer
VersionInfoProductName={#MyAppName}
VersionInfoProductVersion={#MyNumericVersion}
VersionInfoProductTextVersion={#MyAppVersion}
#if MyArch == "arm64"
ArchitecturesAllowed=arm64
ArchitecturesInstallIn64BitMode=arm64
#elif MyArch == "amd64"
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
#else
  #error "Unsupported MyArch (expected amd64 or arm64)"
#endif
MinVersion=10.0
DefaultDirName={autopf}\Obelo
DefaultGroupName={#MyAppName}
DisableProgramGroupPage=auto
AllowNoIcons=yes
LicenseFile={#MyLicensePath}
SetupIconFile={#MyIconPath}
; Use {app}\obelo.ico so Apps & Features displays the Obelo icon in both Basic
; and Advanced modes (obelo-tray.exe is only installed in Basic mode).
UninstallDisplayIcon={app}\obelo.ico
UninstallDisplayName={#MyAppName}
; Admin privileges cover Program Files installation, native Windows Service
; registration, and optional Windows Defender Firewall rules. Basic mode launches
; obelo-tray.exe with runasoriginaluser so it runs non-elevated under the
; logged-in user session with full access to mapped drives and %LOCALAPPDATA%.
PrivilegesRequired=admin
OutputDir={#MyOutputDir}
OutputBaseFilename={#MyOutputBaseFilename}
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
CloseApplications=yes
CloseApplicationsFilter=*.exe
RestartApplications=no

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Types]
Name: "basic"; Description: "Basic Install (System Tray App)"
Name: "service"; Description: "Advanced Install (Windows Service)"

[Components]
Name: "basic"; Description: "Basic Install (System Tray App)"; Types: basic; Flags: exclusive
Name: "service"; Description: "Advanced Install (Windows Service)"; Types: service; Flags: exclusive

[Tasks]
Name: "autostart"; Description: "Start Obelo automatically at login"; GroupDescription: "Startup & Shortcuts:"; Components: basic; Flags: checkedonce
Name: "desktopicon"; Description: "Create a desktop shortcut"; GroupDescription: "Startup & Shortcuts:"; Components: basic; Flags: unchecked
Name: "firewall"; Description: "Allow Obelo through Windows Defender Firewall (LAN access && mDNS discovery)"; GroupDescription: "Network Access:"; Flags: checkedonce

[Dirs]
; Advanced (Windows Service) data and log directories under %ProgramData%\Obelo.
; Never removed on uninstall so database, caches, logs, and obelo.env are preserved.
Name: "{commonappdata}\Obelo"; Components: service; Flags: uninsneveruninstall
Name: "{commonappdata}\Obelo\data"; Components: service; Flags: uninsneveruninstall
Name: "{commonappdata}\Obelo\logs"; Components: service; Flags: uninsneveruninstall

[Files]
; Core payload installed in both Basic and Advanced modes.
Source: "{#MyStageDir}\obelo.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\ffmpeg.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\ffprobe.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\LICENSE"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\README.md"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\FFMPEG-LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\FFMPEG-SOURCE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#MyStageDir}\obelo.ico"; DestDir: "{app}"; Flags: ignoreversion

; Basic Install (System Tray App) binary.
Source: "{#MyStageDir}\obelo-tray.exe"; DestDir: "{app}"; Components: basic; Flags: ignoreversion

; Advanced Install (Windows Service) commented starter configuration.
; Never overwrites an existing obelo.env and never removed on uninstall.
Source: "{#MyStageDir}\obelo.env"; DestDir: "{commonappdata}\Obelo"; Components: service; Flags: onlyifdoesntexist uninsneveruninstall

[InstallDelete]
; When switching an existing installation from Basic -> Advanced, remove the
; tray executable and its shortcuts so both modes never coexist.
Type: files; Name: "{app}\obelo-tray.exe"; Components: service
Type: files; Name: "{group}\{#MyAppName}.lnk"; Components: service
Type: files; Name: "{autodesktop}\{#MyAppName}.lnk"; Components: service

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\obelo-tray.exe"; WorkingDir: "{app}"; IconFilename: "{app}\obelo.ico"; Comment: "Obelo Media Server (System Tray)"; Components: basic
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\obelo-tray.exe"; WorkingDir: "{app}"; IconFilename: "{app}\obelo.ico"; Comment: "Obelo Media Server (System Tray)"; Components: basic; Tasks: desktopicon

[Registry]
; Persist installation mode and install directory so upgrades default to the
; user's existing mode automatically.
Root: HKLM; Subkey: "Software\Obelo"; ValueType: string; ValueName: "InstallMode"; ValueData: "basic"; Components: basic; Flags: uninsdeletekey
Root: HKLM; Subkey: "Software\Obelo"; ValueType: string; ValueName: "InstallMode"; ValueData: "service"; Components: service; Flags: uninsdeletekey
Root: HKLM; Subkey: "Software\Obelo"; ValueType: string; ValueName: "InstallDir"; ValueData: "{app}"; Flags: uninsdeletekey

; Basic mode "Start at Login" matches cmd/obelo-tray/registry_windows.go 1:1
; (HKCU\Software\Microsoft\Windows\CurrentVersion\Run, value "Obelo", quoted
; path to obelo-tray.exe) so the tray app's "Start at Login" menu item reflects
; and toggles this exact entry.
; Note: If an unprivileged user elevates via UAC using a different administrator
; account, HKCU here targets the elevating account; the logged-in user can
; toggle "Start at Login" directly from the Obelo tray menu without elevation.
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Obelo"; ValueData: """{app}\obelo-tray.exe"""; Components: basic; Tasks: autostart; Flags: uninsdeletevalue

[Run]
; Launch obelo-tray.exe as the original non-elevated interactive user on Finish
; (Basic mode only) so %LOCALAPPDATA%\Obelo and mapped network drives resolve
; under the user's session.
Filename: "{app}\obelo-tray.exe"; Description: "{cm:LaunchProgram,{#MyAppName}}"; Components: basic; Flags: nowait postinstall skipifsilent runasoriginaluser

[Code]
const
  SERVICE_NAME = 'obelo';
  SERVICE_DISPLAY_NAME = 'Obelo Server';
  SERVICE_DESCRIPTION = 'Obelo self-hosted media server for movies, TV, and music.';

  TRAY_WINDOW_CLASS = 'ObeloTrayWindowClass';
  TRAY_MUTEX_NAME = 'Local\ObeloTraySingleton';

  OBELO_REG_KEY = 'Software\Obelo';
  OBELO_REG_MODE_VALUE = 'InstallMode';

  RUN_REG_KEY = 'Software\Microsoft\Windows\CurrentVersion\Run';
  RUN_REG_VALUE = 'Obelo';

  FIREWALL_RULE_NAME = 'Obelo Server';

  WM_CLOSE = $0010;
  SYNCHRONIZE = $00100000;
  WAIT_OBJECT_0 = $00000000;

  SC_MANAGER_CONNECT = $0001;
  SERVICE_QUERY_STATUS = $0004;
  SERVICE_STOPPED = $00000001;

  TRAY_STOP_TIMEOUT_MS = 12000;
  SERVICE_STOP_TIMEOUT_MS = 15000;
  SERVICE_DELETE_TIMEOUT_MS = 5000;
  POLL_INTERVAL_MS = 250;

type
  TServiceStatus = record
    dwServiceType: DWORD;
    dwCurrentState: DWORD;
    dwControlsAccepted: DWORD;
    dwWin32ExitCode: DWORD;
    dwServiceSpecificExitCode: DWORD;
    dwCheckPoint: DWORD;
    dwWaitHint: DWORD;
  end;

function GetWindowThreadProcessId(hWnd: HWND; var lpdwProcessId: DWORD): DWORD;
  external 'GetWindowThreadProcessId@user32.dll stdcall';
function OpenProcess(dwDesiredAccess: DWORD; bInheritHandle: DWORD; dwProcessId: DWORD): THandle;
  external 'OpenProcess@kernel32.dll stdcall';
function WaitForSingleObject(hHandle: THandle; dwMilliseconds: DWORD): DWORD;
  external 'WaitForSingleObject@kernel32.dll stdcall';
function CloseHandle(hObject: THandle): DWORD;
  external 'CloseHandle@kernel32.dll stdcall';

function OpenSCManager(lpMachineName, lpDatabaseName: DWORD; dwDesiredAccess: DWORD): THandle;
  external 'OpenSCManagerW@advapi32.dll stdcall';
function OpenService(hSCManager: THandle; lpServiceName: string; dwDesiredAccess: DWORD): THandle;
  external 'OpenServiceW@advapi32.dll stdcall';
function QueryServiceStatus(hService: THandle; var lpServiceStatus: TServiceStatus): DWORD;
  external 'QueryServiceStatus@advapi32.dll stdcall';
function CloseServiceHandle(hSCObject: THandle): DWORD;
  external 'CloseServiceHandle@advapi32.dll stdcall';

var
  ModePage: TInputOptionWizardPage;
  UNCNoticePage: TOutputMsgMemoWizardPage;

function IsServiceMode: Boolean;
begin
  Result := WizardIsComponentSelected('service');
end;

function IsBasicMode: Boolean;
begin
  Result := not IsServiceMode;
end;

procedure ApplyModeSelection(ServiceSelected: Boolean);
begin
  if ServiceSelected then
  begin
    if ModePage <> nil then
      ModePage.SelectedValueIndex := 1;
    WizardSelectComponents('service,!basic');
  end
  else
  begin
    if ModePage <> nil then
      ModePage.SelectedValueIndex := 0;
    WizardSelectComponents('basic,!service');
  end;
end;

function DetectInitialServiceMode: Boolean;
var
  ParamMode: String;
  PrevMode: String;
begin
  ParamMode := Lowercase(Trim(ExpandConstant('{param:INSTALLMODE|}')));
  if ParamMode = 'service' then
  begin
    Result := True;
    Exit;
  end;
  if ParamMode = 'basic' then
  begin
    Result := False;
    Exit;
  end;

  if WizardIsComponentSelected('service') then
  begin
    Result := True;
    Exit;
  end;

  if RegQueryStringValue(HKLM, OBELO_REG_KEY, OBELO_REG_MODE_VALUE, PrevMode) then
  begin
    if Lowercase(Trim(PrevMode)) = 'service' then
    begin
      Result := True;
      Exit;
    end;
  end;

  Result := False;
end;

procedure InitializeWizard;
var
  InitialService: Boolean;
  UNCNoticeText: String;
begin
  InitialService := DetectInitialServiceMode;

  ModePage := CreateInputOptionPage(
    wpLicense,
    'Choose Installation Mode',
    'Select how Obelo Server should run on this Windows PC.',
    'Basic Install (Recommended): Runs Obelo in the background with a system tray icon ' +
    '(Open Obelo, Open Data/Logs Folder, Start at Login, Quit). Works seamlessly with ' +
    'mapped network drives (e.g. Z:\Media). Data is stored in %LOCALAPPDATA%\Obelo.' + #13#10 + #13#10 +
    'Advanced Install (Windows Service): Runs Obelo natively as a Windows Service ' +
    '("obelo" / "Obelo Server") even when nobody is logged in. Data, logs, and ' +
    'obelo.env are stored in %ProgramData%\Obelo.',
    True,
    False
  );

  ModePage.Add('Basic Install (Recommended - System Tray App)');
  ModePage.Add('Advanced Install (Windows Service)');

  UNCNoticeText :=
    'NETWORK SHARES REQUIRE UNC PATHS' + #13#10 +
    '----------------------------------------------------------------------' + #13#10 +
    'Windows Services run in Session 0 under a system account and CANNOT see ' +
    'mapped drive letters (such as Z:\Media).' + #13#10 + #13#10 +
    'When adding network media libraries in Obelo, always use full UNC paths ' +
    '(for example, \\server\share\Media) instead of mapped drive letters, and ' +
    'make sure the service account has read access to the network share.' + #13#10 + #13#10 +
    'If you rely on mapped network drives, click Back and select Basic Install ' +
    '(System Tray App) instead.' + #13#10 + #13#10 +
    'DATA & CONFIGURATION LOCATION' + #13#10 +
    '----------------------------------------------------------------------' + #13#10 +
    'Service data, logs, and optional configuration live under %ProgramData%\Obelo:' + #13#10 +
    '  - Database & caches:  %ProgramData%\Obelo\data' + #13#10 +
    '  - Rotating log file:  %ProgramData%\Obelo\logs\obelo.log' + #13#10 +
    '  - Environment config: %ProgramData%\Obelo\obelo.env' + #13#10 + #13#10 +
    'SERVICE MANAGEMENT' + #13#10 +
    '----------------------------------------------------------------------' + #13#10 +
    'Use Windows Services (services.msc -> "Obelo Server") or an elevated command prompt:' + #13#10 +
    '  sc start obelo' + #13#10 +
    '  sc stop obelo';

  UNCNoticePage := CreateOutputMsgMemoPage(
    ModePage.ID,
    'Important: Windows Service & Network Shares',
    'Please review these important details before installing Obelo as a Windows Service.',
    'Review the network share (UNC path), data location, and service management notes below:',
    UNCNoticeText
  );

  ApplyModeSelection(InitialService);
end;

function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := False;
  if PageID = wpSelectComponents then
    Result := True
  else if (UNCNoticePage <> nil) and (PageID = UNCNoticePage.ID) then
    Result := not IsServiceMode
  else if PageID = wpSelectProgramGroup then
    Result := IsServiceMode;
end;

function NextButtonClick(CurPageID: Integer): Boolean;
begin
  Result := True;
  if (ModePage <> nil) and (CurPageID = ModePage.ID) then
    ApplyModeSelection(ModePage.SelectedValueIndex = 1);
end;

function UpdateReadyMemo(Space, NewLine, MemoUserInfoInfo, MemoDirInfo, MemoTypeInfo,
  MemoComponentsInfo, MemoGroupInfo, MemoTasksInfo: String): String;
var
  S: String;
begin
  S := '';
  if IsServiceMode then
  begin
    S := S + 'Installation Mode:' + NewLine +
      Space + 'Advanced Install (Windows Service: ' + SERVICE_NAME + ' / ' + SERVICE_DISPLAY_NAME + ')' + NewLine +
      Space + 'Data & config directory: %ProgramData%\Obelo' + NewLine + NewLine;
  end
  else
  begin
    S := S + 'Installation Mode:' + NewLine +
      Space + 'Basic Install (System Tray App)' + NewLine +
      Space + 'Data & config directory: %LOCALAPPDATA%\Obelo' + NewLine + NewLine;
  end;

  if MemoDirInfo <> '' then
    S := S + MemoDirInfo + NewLine + NewLine;
  if MemoGroupInfo <> '' then
    S := S + MemoGroupInfo + NewLine + NewLine;
  if MemoTasksInfo <> '' then
    S := S + MemoTasksInfo;

  Result := S;
end;

function RunHiddenCommand(const Executable, Params: String; var ResultCode: Integer): Boolean;
begin
  Log('Running: ' + Executable + ' ' + Params);
  Result := Exec(Executable, Params, '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
  if Result then
    Log('Exit code: ' + IntToStr(ResultCode))
  else
    Log('Failed to launch: ' + Executable);
end;

function ServiceExists(const SvcName: String): Boolean;
var
  hSCM: THandle;
  hSvc: THandle;
begin
  Result := False;
  hSCM := OpenSCManager(0, 0, SC_MANAGER_CONNECT);
  if hSCM = 0 then
    Exit;
  try
    hSvc := OpenService(hSCM, SvcName, SERVICE_QUERY_STATUS);
    if hSvc <> 0 then
    begin
      Result := True;
      CloseServiceHandle(hSvc);
    end;
  finally
    CloseServiceHandle(hSCM);
  end;
end;

function GetServiceState(const SvcName: String): DWORD;
var
  hSCM: THandle;
  hSvc: THandle;
  Status: TServiceStatus;
begin
  Result := 0;
  hSCM := OpenSCManager(0, 0, SC_MANAGER_CONNECT);
  if hSCM = 0 then
    Exit;
  try
    hSvc := OpenService(hSCM, SvcName, SERVICE_QUERY_STATUS);
    if hSvc <> 0 then
    begin
      try
        if QueryServiceStatus(hSvc, Status) <> 0 then
          Result := Status.dwCurrentState;
      finally
        CloseServiceHandle(hSvc);
      end;
    end;
  finally
    CloseServiceHandle(hSCM);
  end;
end;

procedure StopTrayApp;
var
  Hwnd: HWND;
  Pid: DWORD;
  hProc: THandle;
  ElapsedMs: Integer;
  ClosedCleanly: Boolean;
  ResultCode: Integer;
begin
  Hwnd := FindWindowByClassName(TRAY_WINDOW_CLASS);
  if (Hwnd = 0) and (not CheckForMutexes(TRAY_MUTEX_NAME)) then
    Exit;

  Log('Stopping running obelo-tray.exe gracefully...');
  hProc := 0;
  if Hwnd <> 0 then
  begin
    Pid := 0;
    GetWindowThreadProcessId(Hwnd, Pid);
    if Pid <> 0 then
      hProc := OpenProcess(SYNCHRONIZE, 0, Pid);
    PostMessage(Hwnd, WM_CLOSE, 0, 0);
  end;

  ClosedCleanly := False;
  ElapsedMs := 0;
  try
    while ElapsedMs < TRAY_STOP_TIMEOUT_MS do
    begin
      if hProc <> 0 then
      begin
        if WaitForSingleObject(hProc, POLL_INTERVAL_MS) = WAIT_OBJECT_0 then
        begin
          ClosedCleanly := True;
          Break;
        end;
      end
      else
      begin
        Hwnd := FindWindowByClassName(TRAY_WINDOW_CLASS);
        if Hwnd <> 0 then
        begin
          Pid := 0;
          GetWindowThreadProcessId(Hwnd, Pid);
          if Pid <> 0 then
            hProc := OpenProcess(SYNCHRONIZE, 0, Pid);
          PostMessage(Hwnd, WM_CLOSE, 0, 0);
        end
        else if not CheckForMutexes(TRAY_MUTEX_NAME) then
        begin
          ClosedCleanly := True;
          Break;
        end;
        Sleep(POLL_INTERVAL_MS);
      end;
      ElapsedMs := ElapsedMs + POLL_INTERVAL_MS;
    end;
  finally
    if hProc <> 0 then
      CloseHandle(hProc);
  end;

  if ClosedCleanly then
  begin
    Log('obelo-tray.exe exited gracefully.');
    Exit;
  end;

  if (FindWindowByClassName(TRAY_WINDOW_CLASS) <> 0) or CheckForMutexes(TRAY_MUTEX_NAME) then
  begin
    Log('obelo-tray.exe did not exit within grace period; falling back to taskkill.');
    RunHiddenCommand(ExpandConstant('{sys}\taskkill.exe'), '/F /T /IM obelo-tray.exe', ResultCode);
    Sleep(500);
  end;
end;

procedure StopObeloService;
var
  State: DWORD;
  ElapsedMs: Integer;
  ResultCode: Integer;
begin
  if not ServiceExists(SERVICE_NAME) then
    Exit;

  State := GetServiceState(SERVICE_NAME);
  if State = SERVICE_STOPPED then
  begin
    Log('Obelo Windows Service is already stopped.');
    Exit;
  end;

  Log('Stopping Obelo Windows Service...');
  RunHiddenCommand(ExpandConstant('{sys}\sc.exe'), 'stop ' + SERVICE_NAME, ResultCode);

  ElapsedMs := 0;
  while ElapsedMs < SERVICE_STOP_TIMEOUT_MS do
  begin
    if (not ServiceExists(SERVICE_NAME)) or (GetServiceState(SERVICE_NAME) = SERVICE_STOPPED) then
    begin
      Log('Obelo Windows Service stopped.');
      Exit;
    end;
    Sleep(POLL_INTERVAL_MS);
    ElapsedMs := ElapsedMs + POLL_INTERVAL_MS;
  end;

  Log('Timed out waiting for Obelo Windows Service to stop.');
end;

procedure DeleteObeloService;
var
  ElapsedMs: Integer;
  ResultCode: Integer;
begin
  if not ServiceExists(SERVICE_NAME) then
    Exit;

  StopObeloService;
  Log('Deleting Obelo Windows Service...');
  RunHiddenCommand(ExpandConstant('{sys}\sc.exe'), 'delete ' + SERVICE_NAME, ResultCode);

  ElapsedMs := 0;
  while (ElapsedMs < SERVICE_DELETE_TIMEOUT_MS) and ServiceExists(SERVICE_NAME) do
  begin
    Sleep(POLL_INTERVAL_MS);
    ElapsedMs := ElapsedMs + POLL_INTERVAL_MS;
  end;
end;

procedure RemoveFirewallRules;
var
  ResultCode: Integer;
begin
  RunHiddenCommand(
    ExpandConstant('{sys}\netsh.exe'),
    'advfirewall firewall delete rule name="' + FIREWALL_RULE_NAME + '"',
    ResultCode
  );
end;

procedure ConfigureFirewallRules;
var
  ExePath: String;
  ResultCode: Integer;
begin
  // Remove any prior Obelo rule first so upgrades never accumulate duplicates.
  RemoveFirewallRules;

  if WizardIsTaskSelected('firewall') then
  begin
    ExePath := ExpandConstant('{app}\obelo.exe');
    RunHiddenCommand(
      ExpandConstant('{sys}\netsh.exe'),
      'advfirewall firewall add rule name="' + FIREWALL_RULE_NAME +
      '" dir=in action=allow program="' + ExePath +
      '" enable=yes description="Allow inbound LAN access, HTTPS, and mDNS discovery for Obelo Server."',
      ResultCode
    );
  end;
end;

procedure InstallAndStartObeloService;
var
  ScExe: String;
  BinPath: String;
  ResultCode: Integer;
  ActionSucceeded: Boolean;
begin
  ScExe := ExpandConstant('{sys}\sc.exe');
  BinPath := ExpandConstant('{app}\obelo.exe');

  if ServiceExists(SERVICE_NAME) then
  begin
    // Preserve any custom service logon account configured by the administrator
    // (e.g. for password-protected UNC shares) while updating binPath and display name.
    ActionSucceeded := RunHiddenCommand(
      ScExe,
      'config ' + SERVICE_NAME + ' binPath= "\"' + BinPath + '\"" DisplayName= "' + SERVICE_DISPLAY_NAME + '"',
      ResultCode
    ) and (ResultCode = 0);
  end
  else
  begin
    ActionSucceeded := RunHiddenCommand(
      ScExe,
      'create ' + SERVICE_NAME + ' binPath= "\"' + BinPath + '\"" start= auto DisplayName= "' + SERVICE_DISPLAY_NAME + '"',
      ResultCode
    ) and (ResultCode = 0);
  end;

  if not ActionSucceeded then
  begin
    SuppressibleMsgBox(
      'Obelo Server files were installed, but registering the "' + SERVICE_NAME + '" Windows Service failed (exit code ' +
      IntToStr(ResultCode) + '). You can register it manually from an elevated command prompt.',
      mbError, MB_OK, IDOK
    );
    Exit;
  end;

  RunHiddenCommand(
    ScExe,
    'description ' + SERVICE_NAME + ' "' + SERVICE_DESCRIPTION + '"',
    ResultCode
  );

  RunHiddenCommand(
    ScExe,
    'failure ' + SERVICE_NAME + ' reset= 86400 actions= restart/5000/restart/10000/restart/30000',
    ResultCode
  );

  if (not RunHiddenCommand(ScExe, 'start ' + SERVICE_NAME, ResultCode)) or (ResultCode <> 0) then
  begin
    SuppressibleMsgBox(
      'The "' + SERVICE_DISPLAY_NAME + '" Windows Service was registered but could not be started automatically (exit code ' +
      IntToStr(ResultCode) + '). Check %ProgramData%\Obelo\logs\obelo.log or Windows Event Viewer for details.',
      mbError, MB_OK, IDOK
    );
  end;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := '';
  StopTrayApp;
  StopObeloService;
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
  begin
    ConfigureFirewallRules;

    if IsServiceMode then
    begin
      // Ensure Basic mode auto-start does not fight with the Windows Service on reboot.
      RegDeleteValue(HKCU, RUN_REG_KEY, RUN_REG_VALUE);
      InstallAndStartObeloService;
    end
    else
    begin
      // When switching from Advanced -> Basic, stop and delete the old service
      // while preserving %ProgramData%\Obelo user data and obelo.env.
      DeleteObeloService;
    end;
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usUninstall then
  begin
    StopTrayApp;
    DeleteObeloService;
  end
  else if CurUninstallStep = usPostUninstall then
  begin
    // Remove firewall rules and any per-user Run entry added via the tray menu.
    // User data, SQLite DB, logs, and obelo.env in %LOCALAPPDATA%\Obelo and
    // %ProgramData%\Obelo are intentionally preserved.
    RemoveFirewallRules;
    RegDeleteValue(HKCU, RUN_REG_KEY, RUN_REG_VALUE);
  end;
end;
