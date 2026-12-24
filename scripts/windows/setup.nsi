; The Windows installer: a wizard around install.ps1, which does the work.
; setup.ps1 builds it.
;
; Defines: VERSION (v1.2.3), VERSION4 (1.2.3.0), ARCH (amd64 or arm64),
; STAGE (folder with the files to install), OUTPUT.

Unicode true
SetCompressor /SOLID lzma
!include "MUI2.nsh"
!include "Sections.nsh"
!include "x64.nsh"
!include "WinVer.nsh"

Name "tsplex"
OutFile "${OUTPUT}"
RequestExecutionLevel admin
BrandingText "tsplex ${VERSION}"
ShowInstDetails show

VIProductVersion "${VERSION4}"
VIAddVersionKey "ProductName" "tsplex"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "FileDescription" "tsplex installer"
VIAddVersionKey "LegalCopyright" "BSD-3-Clause; see LICENSE.txt"

!define MUI_ABORTWARNING
!define MUI_COMPONENTSPAGE_NODESC
!define MUI_WELCOMEPAGE_TITLE "$(WelcomeTitle)"
!define MUI_WELCOMEPAGE_TEXT "$(WelcomeText)"
!define MUI_FINISHPAGE_NOAUTOCLOSE
!define MUI_FINISHPAGE_TITLE "$(FinishTitle)"
!define MUI_FINISHPAGE_TEXT "$(FinishText)"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "French"

LangString WelcomeTitle ${LANG_ENGLISH} "Install tsplex ${VERSION}"
LangString WelcomeTitle ${LANG_FRENCH} "Installer tsplex ${VERSION}"
LangString WelcomeText ${LANG_ENGLISH} "tsplex connects this computer to several Tailscale or Headscale networks at once.$\r$\n$\r$\nAn existing tsplex is upgraded and keeps its networks. They disconnect for a few seconds."
LangString WelcomeText ${LANG_FRENCH} "tsplex connecte ce PC à plusieurs réseaux Tailscale ou Headscale en même temps.$\r$\n$\r$\nUn tsplex déjà installé est mis à jour et garde ses réseaux. Ils sont coupés quelques secondes."
LangString FinishTitle ${LANG_ENGLISH} "tsplex is installed"
LangString FinishTitle ${LANG_FRENCH} "tsplex est installé"
LangString FinishText ${LANG_ENGLISH} "To join a network, click the tsplex icon near the clock, then Add tailnet."
LangString FinishText ${LANG_FRENCH} "Pour rejoindre un réseau, cliquez sur l'icône tsplex près de l'horloge, puis sur Add tailnet."
LangString TrayName ${LANG_ENGLISH} "Icon near the clock"
LangString TrayName ${LANG_FRENCH} "Icône près de l'horloge"
LangString ImportName ${LANG_ENGLISH} "Take over the networks of tailmix"
LangString ImportName ${LANG_FRENCH} "Reprendre les réseaux de tailmix"
LangString WrongArch ${LANG_ENGLISH} "This installer is for ${ARCH} processors. Download the other one."
LangString WrongArch ${LANG_FRENCH} "Cet installeur est fait pour les processeurs ${ARCH}. Téléchargez l'autre."
LangString WrongWindows ${LANG_ENGLISH} "tsplex needs Windows 10 or later."
LangString WrongWindows ${LANG_FRENCH} "tsplex demande Windows 10 ou une version plus récente."
LangString Failed ${LANG_ENGLISH} "tsplex could not be installed. The reason is in the details."
LangString Failed ${LANG_FRENCH} "tsplex n'a pas pu être installé. La raison est dans les détails."

Section "tsplex"
  SectionIn RO
SectionEnd

Section "$(TrayName)" SecTray
SectionEnd

Section /o "$(ImportName)" SecImport
SectionEnd

Section "-install"
  ; $PLUGINSDIR is a new folder that only administrators can write to.
  SetOutPath "$PLUGINSDIR\files"
  File /r "${STAGE}\*.*"
  StrCpy $0 ""
  ${IfNot} ${SectionIsSelected} ${SecTray}
    StrCpy $0 "$0 -NoTray"
  ${EndIf}
  ${If} ${SectionIsSelected} ${SecImport}
    StrCpy $0 "$0 -ImportTailmix"
  ${EndIf}
  ; PowerShell 7, when it starts this program, leaves a module path that
  ; Windows PowerShell can't use. Without one, it uses its own.
  System::Call 'kernel32::SetEnvironmentVariable(t "PSModulePath", p 0)'
  ; Sysnative is the 64-bit System32, seen from this 32-bit program.
  nsExec::ExecToLog '"$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$PLUGINSDIR\files\install.ps1"$0'
  Pop $1
  SetOutPath "$TEMP"
  ${If} $1 != 0
    SetErrorLevel 1
    MessageBox MB_OK|MB_ICONSTOP "$(Failed)" /SD IDOK
    Abort "$(Failed)"
  ${EndIf}
SectionEnd

Function .onInit
  InitPluginsDir
  ${IfNot} ${AtLeastWin10}
    MessageBox MB_OK|MB_ICONSTOP "$(WrongWindows)" /SD IDOK
    SetErrorLevel 1
    Quit
  ${EndIf}
  StrCpy $0 "other"
  ${If} ${IsNativeAMD64}
    StrCpy $0 "amd64"
  ${ElseIf} ${IsNativeARM64}
    StrCpy $0 "arm64"
  ${EndIf}
  ${If} $0 != "${ARCH}"
    MessageBox MB_OK|MB_ICONSTOP "$(WrongArch)" /SD IDOK
    SetErrorLevel 1
    Quit
  ${EndIf}
  ; Offer the import only where tailmix has networks and tsplex has none.
  SetShellVarContext all
  ${IfNot} ${FileExists} "$APPDATA\tailmix\state.json"
  ${OrIf} ${FileExists} "$APPDATA\tsplex\state.json"
    SectionSetText ${SecImport} ""
  ${EndIf}
FunctionEnd
