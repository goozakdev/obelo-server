#!/bin/sh
# Validate Windows Inno Setup installer files, starter obelo.env, and packaging
# script without requiring Windows or ISCC.exe (and run PowerShell's AST parser
# automatically when pwsh is available).
set -eu

repo_root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)

python3 - "$repo_root" <<'PY'
import pathlib
import re
import sys

root = pathlib.Path(sys.argv[1])
errors = []

def check(cond, msg):
    if not cond:
        errors.append(msg)

iss_path = root / "packaging/windows/obelo.iss"
env_path = root / "packaging/windows/obelo.env"
ps1_path = root / "scripts/package-windows-installer.ps1"
readme_path = root / "packaging/windows/README.md"

for p in (iss_path, env_path, ps1_path, readme_path):
    check(p.is_file(), f"Missing required file: {p}")

if errors:
    for e in errors:
        print(f"FAIL: {e}", file=sys.stderr)
    sys.exit(1)

iss_bytes = iss_path.read_bytes()
iss_text = iss_bytes.decode("utf-8")

# 1. Pure ASCII in obelo.iss avoids Inno Setup ANSI-without-BOM mojibake.
non_ascii = [(i + 1, line) for i, line in enumerate(iss_text.splitlines()) if any(ord(ch) > 127 for ch in line)]
check(not non_ascii, f"obelo.iss contains non-ASCII characters (risk of ANSI mojibake without UTF-8 BOM): {non_ascii}")

# 2. Required sections and preprocessor defines.
required_defines = [
    "MyAppVersion",
    "MyArch",
    "MyStageDir",
    "MyOutputDir",
    "MyOutputBaseFilename",
    "MyIconPath",
    "MyLicensePath",
]
for d in required_defines:
    check(f"#ifndef {d}" in iss_text, f"obelo.iss missing #ifndef {d}")
check('#define MyArch "amd64"' in iss_text, 'obelo.iss missing default #define MyArch "amd64"')
check(
    '#define MyOutputBaseFilename "obelo_" + MyAppVersion + "_windows_" + MyArch + "_setup"' in iss_text,
    'obelo.iss MyOutputBaseFilename default must interpolate MyArch',
)

required_sections = [
    "[Setup]",
    "[Languages]",
    "[Types]",
    "[Components]",
    "[Tasks]",
    "[Dirs]",
    "[Files]",
    "[InstallDelete]",
    "[Icons]",
    "[Registry]",
    "[Run]",
    "[Code]",
]
for sec in required_sections:
    check(re.search(rf"^{re.escape(sec)}\s*$", iss_text, re.M) is not None, f"obelo.iss missing section {sec}")

# 3. Verify [Setup] metadata and Inno Setup 6 rules.
check(re.search(r"^AppId=\{\{[0-9A-Fa-f-]{36}\}\s*$", iss_text, re.M) is not None,
      "obelo.iss AppId must be a fixed GUID with escaped opening '{{' and single closing '}'")
check('#if MyArch == "arm64"' in iss_text, 'obelo.iss missing #if MyArch == "arm64" branch')
check("ArchitecturesAllowed=arm64" in iss_text, "obelo.iss missing ArchitecturesAllowed=arm64")
check("ArchitecturesInstallIn64BitMode=arm64" in iss_text, "obelo.iss missing ArchitecturesInstallIn64BitMode=arm64")
check('#elif MyArch == "amd64"' in iss_text, 'obelo.iss missing #elif MyArch == "amd64" branch')
check("ArchitecturesAllowed=x64compatible" in iss_text, "obelo.iss missing ArchitecturesAllowed=x64compatible")
check("ArchitecturesInstallIn64BitMode=x64compatible" in iss_text, "obelo.iss missing ArchitecturesInstallIn64BitMode=x64compatible")
check('#error "Unsupported MyArch (expected amd64 or arm64)"' in iss_text,
      "obelo.iss missing #error guard for unsupported MyArch")
check("PrivilegesRequired=admin" in iss_text, "obelo.iss missing PrivilegesRequired=admin")
check("DefaultDirName={autopf}\\Obelo" in iss_text, "obelo.iss missing DefaultDirName={autopf}\\Obelo")
check("UninstallDisplayIcon={app}\\obelo.ico" in iss_text, "obelo.iss missing UninstallDisplayIcon={app}\\obelo.ico")
check("runasoriginaluser" in iss_text, "obelo.iss missing runasoriginaluser flag for Basic mode launch")
check("onlyifdoesntexist uninsneveruninstall" in iss_text, "obelo.iss missing onlyifdoesntexist uninsneveruninstall on obelo.env")

# 4. Cross-check constants directly against Go source files.
service_go = (root / "cmd/obelo/service.go").read_text("utf-8")
tray_go = (root / "cmd/obelo-tray/tray_windows.go").read_text("utf-8")
paths_go = (root / "cmd/obelo-tray/paths.go").read_text("utf-8")

m_svc = re.search(r'windowsServiceName\s*=\s*"([^"]+)"', service_go)
m_cls = re.search(r'trayWindowClassName\s*=\s*"([^"]+)"', tray_go)
m_mtx = re.search(r'traySingletonMutexName\s*=\s*`([^`]+)`', paths_go)
m_reg = re.search(r'runRegistryPath\s*=\s*`([^`]+)`', paths_go)
m_val = re.search(r'runRegistryValueName\s*=\s*"([^"]+)"', paths_go)

check(m_svc and f"SERVICE_NAME = '{m_svc.group(1)}'" in iss_text, "SERVICE_NAME mismatch with cmd/obelo/service.go")
check(m_cls and f"TRAY_WINDOW_CLASS = '{m_cls.group(1)}'" in iss_text, "TRAY_WINDOW_CLASS mismatch with cmd/obelo-tray/tray_windows.go")
check(m_mtx and f"TRAY_MUTEX_NAME = '{m_mtx.group(1)}'" in iss_text, "TRAY_MUTEX_NAME mismatch with cmd/obelo-tray/paths.go")
check(m_reg and f"RUN_REG_KEY = '{m_reg.group(1)}'" in iss_text, "RUN_REG_KEY mismatch with cmd/obelo-tray/paths.go")
check(m_val and f"RUN_REG_VALUE = '{m_val.group(1)}'" in iss_text, "RUN_REG_VALUE mismatch with cmd/obelo-tray/paths.go")

# 5. Validate Pascal [Code] section syntax fundamentals.
code_idx = iss_text.index("[Code]")
code_text = iss_text[code_idx + len("[Code]"):]

# Ensure no INI-style ';' line comments or leading '#' ISPP directives leaked into Pascal [Code].
for lineno, line in enumerate(code_text.splitlines(), start=iss_text[:code_idx].count("\n") + 2):
    stripped = line.lstrip()
    if stripped.startswith(";"):
        errors.append(f"obelo.iss:{lineno}: INI-style ';' comment inside [Code] Pascal section (use '//')")
    if stripped.startswith("#"):
        errors.append(f"obelo.iss:{lineno}: line starting with '#' inside [Code] is parsed by ISPP")

# Strip Pascal comments and single-quoted string literals before checking block balance.
def strip_pascal_strings_and_comments(src: str) -> str:
    out = []
    i = 0
    n = len(src)
    while i < n:
        ch = src[i]
        if ch == "'" :
            i += 1
            while i < n:
                if src[i] == "'":
                    if i + 1 < n and src[i + 1] == "'":
                        i += 2
                        continue
                    i += 1
                    break
                i += 1
            out.append("''")
        elif ch == "/" and i + 1 < n and src[i + 1] == "/":
            while i < n and src[i] != "\n":
                i += 1
        elif ch == "{":
            while i < n and src[i] != "}":
                i += 1
            i += 1
        else:
            out.append(ch)
            i += 1
    return "".join(out)

clean_pascal = strip_pascal_strings_and_comments(code_text)
tokens = re.findall(r"\b[A-Za-z_][A-Za-z0-9_]*\b", clean_pascal)
lower_tokens = [t.lower() for t in tokens]

# Count block openers (begin, try, record, case) vs closers (end).
openers = sum(1 for t in lower_tokens if t in ("begin", "try", "record", "case"))
closers = sum(1 for t in lower_tokens if t == "end")
check(openers == closers, f"obelo.iss [Code] unbalanced Pascal blocks: openers={openers} closers={closers}")

# Check balanced parentheses in [Code].
depth = 0
for ch in clean_pascal:
    if ch == "(":
        depth += 1
    elif ch == ")":
        depth -= 1
        if depth < 0:
            break
check(depth == 0, f"obelo.iss [Code] unbalanced parentheses (final depth={depth})")

# Verify key lifecycle hooks exist in [Code].
for hook in (
    "procedure InitializeWizard;",
    "function ShouldSkipPage(PageID: Integer): Boolean;",
    "function NextButtonClick(CurPageID: Integer): Boolean;",
    "function PrepareToInstall(var NeedsRestart: Boolean): String;",
    "procedure CurStepChanged(CurStep: TSetupStep);",
    "procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);",
):
    check(hook in code_text, f"obelo.iss [Code] missing expected hook: {hook}")

# Verify all bundled payload files are referenced in [Files].
files_section = iss_text[iss_text.index("[Files]"):iss_text.index("[InstallDelete]")]
for fname in (
    "obelo.exe",
    "obelo-tray.exe",
    "ffmpeg.exe",
    "ffprobe.exe",
    "LICENSE",
    "README.md",
    "FFMPEG-LICENSE.txt",
    "FFMPEG-SOURCE.txt",
    "obelo.ico",
    "obelo.env",
):
    check(f"\\{fname}\"" in files_section, f"obelo.iss [Files] missing {fname}")

# 6. Validate packaging/windows/obelo.env (CRLF, 0 active lines, valid OBELO_* keys).
env_raw = env_path.read_bytes()
check(b"\r\n" in env_raw, "packaging/windows/obelo.env must use CRLF line endings")
bare_lf = re.findall(rb"(?<!\r)\n", env_raw)
check(not bare_lf, f"packaging/windows/obelo.env contains {len(bare_lf)} bare LF line(s); must be CRLF")

linux_env = (root / "packaging/linux/obelo.env").read_text("utf-8")
allowed_keys = set(re.findall(r"^#(OBELO_[A-Z0-9_]+)=", linux_env, re.M))
env_lines = env_raw.decode("utf-8").splitlines()
active_lines = [ln for ln in env_lines if ln.strip() and not ln.lstrip().startswith("#")]
check(not active_lines, f"packaging/windows/obelo.env must have 0 active lines, found: {active_lines}")

win_keys = set(re.findall(r"^#(OBELO_[A-Z0-9_]+)=", env_raw.decode("utf-8"), re.M))
unknown_keys = sorted(win_keys - allowed_keys)
check(bool(win_keys), "packaging/windows/obelo.env has no commented OBELO_* keys")
check(not unknown_keys, f"packaging/windows/obelo.env has unknown OBELO_* keys not in packaging/linux/obelo.env: {unknown_keys}")
check(r"\\server\share\Media" in env_raw.decode("utf-8"), "packaging/windows/obelo.env should document UNC share path example")

# 7. Validate scripts/package-windows-installer.ps1.
ps1_text = ps1_path.read_text("utf-8")
for d in required_defines:
    check(f"/D{d}=" in ps1_text, f"package-windows-installer.ps1 missing /D{d}= argument for ISCC.exe")
check('[ValidateSet("amd64", "arm64")]' in ps1_text,
      'package-windows-installer.ps1 missing [ValidateSet("amd64", "arm64")] on -Arch')
check('[string]$Arch = "amd64"' in ps1_text,
      'package-windows-installer.ps1 missing optional [string]$Arch = "amd64" parameter')
check('rsrc_windows_${Arch}.syso' in ps1_text,
      'package-windows-installer.ps1 must target rsrc_windows_${Arch}.syso')
check('--arch $Arch' in ps1_text,
      'package-windows-installer.ps1 must pass --arch $Arch to genrsrc')
check('$env:GOARCH = $Arch' in ps1_text,
      'package-windows-installer.ps1 must set $env:GOARCH = $Arch when building obelo-tray')
check('obelo_${trimmedVersion}_windows_${Arch}_setup' in ps1_text,
      'package-windows-installer.ps1 must name output obelo_${trimmedVersion}_windows_${Arch}_setup')
check('"/DMyArch=$Arch"' in ps1_text,
      'package-windows-installer.ps1 must pass "/DMyArch=$Arch" to ISCC.exe')

# Check PowerShell 5.1 compatibility: no PS7-only null-coalescing '??' or 3-arg Join-Path.
check("??" not in ps1_text, "package-windows-installer.ps1 uses PS7-only '??' operator")
check("-AdditionalChildPath" not in ps1_text, "package-windows-installer.ps1 uses PS7-only Join-Path -AdditionalChildPath")

# Check balanced braces/parens in PS1 (outside comments & strings).
def check_ps1_balance(src: str):
    in_block_comment = False
    brace = 0
    paren = 0
    i = 0
    n = len(src)
    while i < n:
        if in_block_comment:
            if src[i:i+2] == "#>":
                in_block_comment = False
                i += 2
            else:
                i += 1
            continue
        if src[i:i+2] == "<#":
            in_block_comment = True
            i += 2
            continue
        ch = src[i]
        if ch == "#":
            while i < n and src[i] != "\n":
                i += 1
            continue
        if ch == "'":
            i += 1
            while i < n:
                if src[i] == "'":
                    if i + 1 < n and src[i + 1] == "'":
                        i += 2
                        continue
                    i += 1
                    break
                i += 1
            continue
        if ch == '"':
            i += 1
            while i < n:
                if src[i] == "`" and i + 1 < n:
                    i += 2
                    continue
                if src[i] == '"':
                    i += 1
                    break
                i += 1
            continue
        if ch == "{":
            brace += 1
        elif ch == "}":
            brace -= 1
        elif ch == "(":
            paren += 1
        elif ch == ")":
            paren -= 1
        i += 1
    check(not in_block_comment, "package-windows-installer.ps1 has unclosed <# ... #> block comment")
    check(brace == 0, f"package-windows-installer.ps1 unbalanced curly braces (depth={brace})")
    check(paren == 0, f"package-windows-installer.ps1 unbalanced parentheses (depth={paren})")

check_ps1_balance(ps1_text)

# Cross-check genrsrc flags against cmd/obelo-tray/genrsrc/main.go.
genrsrc_go = (root / "cmd/obelo-tray/genrsrc/main.go").read_text("utf-8")
for flag_name in ("version", "arch", "out"):
    check(f'flag.String("{flag_name}"' in genrsrc_go, f"genrsrc missing flag --{flag_name}")
    check(f"--{flag_name}" in ps1_text, f"package-windows-installer.ps1 missing genrsrc flag --{flag_name}")
check('"-H=windowsgui"' in ps1_text, 'package-windows-installer.ps1 missing -ldflags "-H=windowsgui"')

if errors:
    for e in errors:
        print(f"FAIL: {e}", file=sys.stderr)
    sys.exit(1)

print(
    f"OK: validated obelo.iss (ASCII, {openers} balanced Pascal blocks, Go constants matched), "
    f"obelo.env (CRLF, 0 active lines, {len(win_keys)} valid OBELO_* keys), "
    f"and package-windows-installer.ps1 (PS5.1+ compatible, all /D flags matched)."
)
PY

if command -v pwsh >/dev/null 2>&1; then
  pwsh -NoProfile -Command '
    $tokens = $null
    $parseErrors = $null
    $null = [System.Management.Automation.Language.Parser]::ParseFile(
      "'"$repo_root"'/scripts/package-windows-installer.ps1",
      [ref]$tokens,
      [ref]$parseErrors
    )
    if ($parseErrors -and $parseErrors.Count -gt 0) {
      foreach ($e in $parseErrors) {
        Write-Error ("PS parse error at line {0}: {1}" -f $e.Extent.StartLineNumber, $e.Message)
      }
      exit 1
    }
    Write-Host "OK: pwsh AST parser succeeded with 0 syntax errors."
  '
else
  echo "NOTE: pwsh not installed on host; skipped live PowerShell AST parse."
fi

if command -v go >/dev/null 2>&1; then
  tmp_dir=$(mktemp -d "${TMPDIR:-/tmp}/obelo-win-installer-test.XXXXXX")
  trap 'rm -rf "$tmp_dir"' EXIT
  go_tmp_dir="$tmp_dir"
  if command -v cygpath >/dev/null 2>&1; then
    go_tmp_dir=$(cygpath -m "$tmp_dir")
  fi

  (
    cd "$repo_root"
    go run ./cmd/obelo-tray/genrsrc --version 0.2.0 --arch arm64 --out "$go_tmp_dir/rsrc_windows_arm64.syso"
    python3 - "$tmp_dir/rsrc_windows_arm64.syso" <<'PY'
import pathlib, struct, sys
data = pathlib.Path(sys.argv[1]).read_bytes()
if len(data) < 20:
    raise SystemExit(f"FAIL: generated arm64 .syso too small ({len(data)} bytes)")
machine = struct.unpack_from("<H", data, 0)[0]
if machine != 0xAA64:
    raise SystemExit(f"FAIL: expected ARM64 COFF machine 0xAA64, got 0x{machine:04X}")
PY
    CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -ldflags "-H=windowsgui" \
      -o "$go_tmp_dir/obelo-tray-arm64.exe" ./cmd/obelo-tray
    test -s "$tmp_dir/obelo-tray-arm64.exe"
  )
  echo "OK: verified windows/arm64 genrsrc COFF (0xAA64) and obelo-tray cross-compile."
else
  echo "NOTE: go not installed on host; skipped windows/arm64 genrsrc and obelo-tray cross-compile check."
fi
