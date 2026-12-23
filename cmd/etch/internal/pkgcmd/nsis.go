package pkgcmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/cmd/etch/internal/iconcmd"
)

// InstallerMark separates the app slug from version and arch in Windows setup filenames.
const InstallerMark = "-setup-"

// InstallerPrefix returns "<slug>-setup-".
func InstallerPrefix(slug string) string { return slug + InstallerMark }

// InstallerFileName returns "<slug>-setup-<version>-<arch>.exe".
func InstallerFileName(slug, version, goarch string) string {
	ver := SanitizeReleaseFilename(strings.TrimPrefix(strings.TrimSpace(version), "v"))
	return InstallerPrefix(slug) + ver + "-" + goarch + ".exe"
}

// FindMakensis locates an installed makensis compiler, or returns "" if absent.
func FindMakensis() string {
	if p, err := exec.LookPath("makensis"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
			if base := os.Getenv(env); base != "" {
				p := filepath.Join(base, "NSIS", "makensis.exe")
				if st, err := os.Stat(p); err == nil && !st.IsDir() {
					return p
				}
			}
		}
	}
	return ""
}

// WriteNSISInstaller builds a Windows NSIS setup installer in stageDir from
// installed files. If makensis is not installed, it returns "", nil so callers
// can gracefully warn and skip.
func WriteNSISInstaller(cfg *appconfig.Config, stageDir, workDir, exeName, goarch string, installed []string, iconPath string) (string, error) {
	tool := FindMakensis()
	if tool == "" {
		return "", nil
	}
	outPath := filepath.Join(stageDir, InstallerFileName(cfg.Slug, cfg.Version, goarch))
	var files strings.Builder
	for _, name := range installed {
		p := filepath.Join(stageDir, name)
		st, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		if st.IsDir() {
			fmt.Fprintf(&files, "  File /r %s\n", nsisString(p))
		} else {
			fmt.Fprintf(&files, "  File %s\n", nsisString(p))
		}
	}

	var iconDef string
	if strings.TrimSpace(iconPath) != "" {
		resIcon, err := iconcmd.Resolve(iconcmd.ResolveOptions{
			TargetOS: "windows",
			Icon:     iconPath,
		})
		if err != nil {
			return "", err
		}
		if len(resIcon.ICO) > 0 {
			icoPath := filepath.Join(workDir, "installer.ico")
			if err := os.WriteFile(icoPath, resIcon.ICO, 0o644); err != nil {
				return "", err
			}
			iconDef = "!define MUI_ICON " + nsisString(icoPath) + "\n!define MUI_UNICON " + nsisString(icoPath) + "\n"
		}
	}

	script, err := RenderNSISScript(cfg, outPath, exeName, files.String(), iconDef)
	if err != nil {
		return "", err
	}
	nsiPath := filepath.Join(workDir, "installer.nsi")
	if err := os.WriteFile(nsiPath, append([]byte{0xEF, 0xBB, 0xBF}, script...), 0o644); err != nil {
		return "", err
	}
	cmd := exec.Command(tool, "-V2", nsiPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("makensis: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return outPath, nil
}

// RenderNSISScript renders the NSIS installer script for cfg.
func RenderNSISScript(cfg *appconfig.Config, outPath, exeName, fileCommands, iconDef string) (string, error) {
	uninstallKey := `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + cfg.ID
	displayName := cfg.WindowsDisplayName()
	installDir := cfg.InstallDirName()
	shortcut := nsisEscape(displayName) + ".lnk"
	register, unregister := nsisAssociations(cfg, exeName)
	pages, include, installHook, uninstallHook, err := nsisHooks(cfg)
	if err != nil {
		return "", err
	}

	return `Unicode true
ManifestDPIAware true
SetCompressor /SOLID lzma
` + nsisName(displayName) + `
OutFile ` + nsisString(outPath) + `
InstallDir "$LOCALAPPDATA\Programs\` + nsisEscape(installDir) + `"
InstallDirRegKey HKCU ` + nsisString(uninstallKey) + ` "InstallLocation"
RequestExecutionLevel user
BrandingText " "
` + iconDef + `!define MUI_FINISHPAGE_RUN "$INSTDIR\` + nsisEscape(exeName) + `"
!define MUI_FINISHPAGE_SHOWREADME
!define MUI_FINISHPAGE_SHOWREADME_TEXT "Create Desktop Shortcut"
!define MUI_FINISHPAGE_SHOWREADME_FUNCTION CreateDesktopShortcut
!include "MUI2.nsh"
!include "FileFunc.nsh"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
` + pages + `!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
` + include + `
` + nsisOwnFolder(installDir, uninstallKey) + nsisCloseApp(displayName) + `
Section
  Call OwnFolder
  Push "$INSTDIR"
  Call CloseApp
  SetOutPath "$INSTDIR"
` + fileCommands + `  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortCut "$SMPROGRAMS\` + shortcut + `" "$INSTDIR\` + nsisEscape(exeName) + `"
` + nsisUninstallEntry(cfg, uninstallKey, exeName) + register + installHook + `SectionEnd

Function CreateDesktopShortcut
  SetOutPath "$INSTDIR"
  CreateShortCut "$DESKTOP\` + shortcut + `" "$INSTDIR\` + nsisEscape(exeName) + `"
FunctionEnd

Function un.DeleteShortcut
  Exch $0
  Push $1
  StrCpy $1 50
  retry:
    ClearErrors
    Delete $0
    IfErrors 0 done
    IntOp $1 $1 - 1
    IntCmp $1 0 done
    Sleep 100
    Goto retry
  done:
  Pop $1
  Pop $0
FunctionEnd

Section "Uninstall"
  Push "$INSTDIR"
  Call un.CloseApp
  Push "$SMPROGRAMS\` + shortcut + `"
  Call un.DeleteShortcut
  Push "$DESKTOP\` + shortcut + `"
  Call un.DeleteShortcut
  DeleteRegKey HKCU ` + nsisString(uninstallKey) + `
` + nsisLoginEntry(cfg.ID) + unregister + uninstallHook + `  RMDir /r "$INSTDIR"
SectionEnd
`, nil
}

func nsisHooks(cfg *appconfig.Config) (pages, include, install, uninstall string, err error) {
	if cfg.Windows.InstallerInclude == "" {
		return "", "", "", "", nil
	}
	p := cfg.Path(cfg.Windows.InstallerInclude)
	if info, serr := os.Stat(p); serr != nil || info.IsDir() {
		return "", "", "", "", fmt.Errorf("windows.installerInclude: %s is not a file", p)
	}
	pages = `UninstPage custom un.etchPage un.etchPageLeave
!define MUI_PAGE_CUSTOMFUNCTION_SHOW un.etchConfirmShow
!define MUI_PAGE_CUSTOMFUNCTION_LEAVE un.etchConfirmLeave
`
	include = `!include ` + nsisString(p) + `
!ifmacrodef customInit
Function .onInit
  !insertmacro customInit
FunctionEnd
!endif
Function un.etchPage
  !ifmacrodef customUnPage
    !insertmacro customUnPage
  !else
    Abort
  !endif
FunctionEnd
`
	for _, fn := range [][2]string{
		{"un.etchPageLeave", "customUnPageLeave"},
		{"un.etchConfirmShow", "customUnConfirmShow"},
		{"un.etchConfirmLeave", "customUnConfirmLeave"},
	} {
		include += "Function " + fn[0] + "\n  !ifmacrodef " + fn[1] + "\n    !insertmacro " + fn[1] + "\n  !endif\nFunctionEnd\n"
	}
	install = "  !ifmacrodef customInstall\n    !insertmacro customInstall\n  !endif\n"
	uninstall = "  !ifmacrodef customUnInstall\n    !insertmacro customUnInstall\n  !endif\n"
	return pages, include, install, uninstall, nil
}

func nsisLoginEntry(id string) string {
	var b strings.Builder
	for _, key := range []string{
		`Software\Microsoft\Windows\CurrentVersion\Run`,
		`Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`,
	} {
		fmt.Fprintf(&b, "  DeleteRegValue HKCU %s %s\n", nsisString(key), nsisString(id))
	}
	return b.String()
}

func nsisName(name string) string {
	if !strings.Contains(name, "&") {
		return "Name " + nsisString(name)
	}
	return "Name " + nsisString(name) + " " + nsisString(strings.ReplaceAll(name, "&", "&&"))
}

func nsisOwnFolder(installDir, uninstallKey string) string {
	name := nsisEscape(installDir)
	return `Function OwnFolder
  Push $0
  ReadRegStr $0 HKCU ` + nsisString(uninstallKey) + ` "InstallLocation"
  StrCmp $0 $INSTDIR done
  ${GetFileName} $INSTDIR $0
  StrCmp $0 "` + name + `" done
  ${DirState} $INSTDIR $0
  StrCmp $0 1 0 done
  StrCpy $INSTDIR "$INSTDIR\` + name + `"
  done:
  Pop $0
FunctionEnd

`
}

func nsisUninstallEntry(cfg *appconfig.Config, uninstallKey, exe string) string {
	var b strings.Builder
	str := func(name, value string) {
		fmt.Fprintf(&b, "  WriteRegStr HKCU %s %s %s\n", nsisString(uninstallKey), nsisString(name), value)
	}
	str("DisplayName", nsisString(cfg.WindowsDisplayName()))
	str("DisplayVersion", nsisString(cfg.Version))
	str("DisplayIcon", `"$INSTDIR\`+nsisEscape(exe)+`"`)
	if p := cfg.PublisherName(); p != "" {
		str("Publisher", nsisString(p))
	}
	str("InstallLocation", `"$INSTDIR"`)
	str("UninstallString", `'"$INSTDIR\Uninstall.exe"'`)
	str("QuietUninstallString", `'"$INSTDIR\Uninstall.exe" /S'`)
	fmt.Fprintf(&b, "  WriteRegDWORD HKCU %s \"NoModify\" 1\n", nsisString(uninstallKey))
	fmt.Fprintf(&b, "  WriteRegDWORD HKCU %s \"NoRepair\" 1\n", nsisString(uninstallKey))
	return b.String()
}

const closeAppPS1 = `$ErrorActionPreference = 'SilentlyContinue'
$dir = $env:ETCH_APP_DIR.TrimEnd('\') + '\'
$installer = (Get-CimInstance Win32_Process -Filter "ProcessId=$PID").ParentProcessId
function Get-AppProcess {
	@(Get-CimInstance Win32_Process | Where-Object {
		$_.ExecutablePath -and $_.ProcessId -ne $PID -and $_.ProcessId -ne $installer -and $_.ExecutablePath.StartsWith($dir, [StringComparison]::OrdinalIgnoreCase)
	} | ForEach-Object { Get-Process -Id $_.ProcessId })
}
$running = Get-AppProcess
if ($running.Count -eq 0) { exit 0 }
if ($env:ETCH_APP_CHECK -eq '1') { exit 2 }
foreach ($p in $running) { [void]$p.CloseMainWindow() }
$deadline = (Get-Date).AddSeconds(10)
foreach ($p in $running) {
	$left = [int]($deadline - (Get-Date)).TotalMilliseconds
	if ($left -lt 0) { $left = 0 }
	[void]$p.WaitForExit($left)
}
$running = @(Get-AppProcess)
if ($running.Count -eq 0) { exit 0 }
$running | Stop-Process -Force
$deadline = (Get-Date).AddSeconds(10)
foreach ($p in $running) {
	$left = [int]($deadline - (Get-Date)).TotalMilliseconds
	if ($left -lt 0) { $left = 0 }
	[void]$p.WaitForExit($left)
}
if (@(Get-AppProcess).Count -gt 0) { exit 1 }
exit 0
`

func nsisCloseApp(displayName string) string {
	var write strings.Builder
	for _, line := range strings.SplitAfter(closeAppPS1, "\n") {
		if line != "" {
			write.WriteString("  FileWrite $2 " + nsisString(strings.TrimSuffix(line, "\n")+"\r\n") + "\n")
		}
	}
	command := `'"$1" -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "& ([scriptblock]::Create([IO.File]::ReadAllText($$env:ETCH_APP_SCRIPT)))"'`
	running := nsisString(displayName + " is running. Close it to continue?")
	stuck := nsisString(displayName + " is still running. Quit it, then try again.")
	var out strings.Builder
	for _, prefix := range []string{"", "un."} {
		out.WriteString(`Function ` + prefix + `CloseApp
  Exch $0
  Push $1
  Push $2
  StrCpy $1 "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
  IfFileExists $1 +2
  StrCpy $1 "$SYSDIR\WindowsPowerShell\v1.0\powershell.exe"
  IfFileExists $1 0 done
  InitPluginsDir
  FileOpen $2 "$PLUGINSDIR\close-app.ps1" w
` + write.String() + `  FileClose $2
  System::Call 'Kernel32::SetEnvironmentVariable(t "ETCH_APP_SCRIPT", t "$PLUGINSDIR\close-app.ps1")'
  System::Call 'Kernel32::SetEnvironmentVariable(t "ETCH_APP_DIR", t r0)'
  IfSilent close
  System::Call 'Kernel32::SetEnvironmentVariable(t "ETCH_APP_CHECK", t "1")'
  nsExec::Exec ` + command + `
  Pop $2
  System::Call 'Kernel32::SetEnvironmentVariable(t "ETCH_APP_CHECK", t "")'
  StrCmp $2 "2" 0 done
  MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION ` + running + ` IDOK close
  Abort
  close:
  nsExec::Exec ` + command + `
  Pop $2
  StrCmp $2 "1" 0 done
  MessageBox MB_OK|MB_ICONSTOP ` + stuck + ` /SD IDOK
  SetErrorLevel 2
  Quit
  done:
  Pop $2
  Pop $1
  Pop $0
FunctionEnd

`)
	}
	return out.String()
}

func nsisAssociations(cfg *appconfig.Config, exe string) (register, unregister string) {
	var r, u strings.Builder
	open := `"$\"$INSTDIR\` + nsisEscape(exe) + `$\" $\"%1$\""`
	prefix := strings.Map(func(r rune) rune {
		if r < 0x80 && (r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			return r
		}
		return -1
	}, cfg.ID)
	for _, fa := range cfg.FileAssociations {
		for _, ext := range fa.Ext {
			progID := prefix + "." + strings.ToLower(ext)
			class := `Software\Classes\` + progID
			fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" %s\n", nsisString(class), nsisString(fa.Name))
			fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" \"$INSTDIR\\%s,0\"\n", nsisString(class+`\DefaultIcon`), nsisEscape(exe))
			fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" %s\n", nsisString(class+`\shell\open\command`), open)
			fmt.Fprintf(&r, "  WriteRegStr HKCU %s %s \"\"\n", nsisString(`Software\Classes\.`+ext+`\OpenWithProgids`), nsisString(progID))
			fmt.Fprintf(&u, "  DeleteRegKey HKCU %s\n", nsisString(class))
			fmt.Fprintf(&u, "  DeleteRegValue HKCU %s %s\n", nsisString(`Software\Classes\.`+ext+`\OpenWithProgids`), nsisString(progID))
		}
	}
	for _, scheme := range cfg.URLSchemes {
		scheme = strings.TrimSpace(strings.TrimSuffix(scheme, "://"))
		if scheme == "" {
			continue
		}
		key := `Software\Classes\` + scheme
		fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" %s\n", nsisString(key), nsisString("URL:"+cfg.WindowsDisplayName()))
		fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"URL Protocol\" \"\"\n", nsisString(key))
		fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" %s\n", nsisString(key+`\shell\open\command`), open)
		fmt.Fprintf(&u, "  DeleteRegKey HKCU %s\n", nsisString(key))
	}
	if r.Len() > 0 {
		notify := "  System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, p 0, p 0)'\n"
		r.WriteString(notify)
		u.WriteString(notify)
	}
	return r.String(), u.String()
}

func nsisEscape(s string) string {
	return strings.NewReplacer(`$`, `$$`, `"`, `$\"`, "\n", `$\n`, "\r", `$\r`, "\t", `$\t`).Replace(s)
}

func nsisString(s string) string { return `"` + nsisEscape(s) + `"` }
