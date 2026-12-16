Unicode True
!include "MUI2.nsh"

!define APP_NAME "comπle Editor"
!define APP_EXE "compile.exe"
!ifndef APP_VERSION
  !define APP_VERSION "2.0.0"
!endif
!define PUBLISHER "Kartik Chawla"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\CompileEditor"

Name "${APP_NAME}"
OutFile "..\bin\compile-setup-${APP_VERSION}.exe"
InstallDir "$LOCALAPPDATA\CompileEditor"
InstallDirRegKey HKCU "${UNINSTALL_KEY}" "InstallLocation"
RequestExecutionLevel user
SetCompressor /SOLID lzma

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\${APP_EXE}"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"

Section "Install"
  SetOutPath "$INSTDIR"
  File "..\bin\${APP_EXE}"
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; Shortcuts
  CreateDirectory "$SMPROGRAMS\${APP_NAME}"
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}"
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk" "$INSTDIR\Uninstall.exe"
  CreateShortCut "$DESKTOP\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}"

  ; Add/Remove Programs (HKCU — no admin required)
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "${APP_NAME}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${APP_VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "${PUBLISHER}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\${APP_EXE},0"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1

  ; Custom URI protocol (comiple:// OAuth callback)
  WriteRegStr HKCU "Software\Classes\comiple" "" "URL:${APP_NAME} Protocol"
  WriteRegStr HKCU "Software\Classes\comiple" "URL Protocol" ""
  WriteRegStr HKCU "Software\Classes\comiple\DefaultIcon" "" '"$INSTDIR\${APP_EXE}",0'
  WriteRegStr HKCU "Software\Classes\comiple\shell\open\command" "" '"$INSTDIR\${APP_EXE}" "%1"'

  ; Windows Explorer context menus (Folders, Folder Background, Files)
  WriteRegStr HKCU "Software\Classes\Directory\shell\OpenWithCompile" "" "Open with comπle"
  WriteRegStr HKCU "Software\Classes\Directory\shell\OpenWithCompile" "Icon" "$INSTDIR\${APP_EXE}"
  WriteRegStr HKCU "Software\Classes\Directory\shell\OpenWithCompile\command" "" '"$INSTDIR\${APP_EXE}" "%1"'

  WriteRegStr HKCU "Software\Classes\Directory\Background\shell\OpenWithCompile" "" "Open with comπle"
  WriteRegStr HKCU "Software\Classes\Directory\Background\shell\OpenWithCompile" "Icon" "$INSTDIR\${APP_EXE}"
  WriteRegStr HKCU "Software\Classes\Directory\Background\shell\OpenWithCompile\command" "" '"$INSTDIR\${APP_EXE}" "%V"'

  WriteRegStr HKCU "Software\Classes\*\shell\OpenWithCompile" "" "Open with comπle"
  WriteRegStr HKCU "Software\Classes\*\shell\OpenWithCompile" "Icon" "$INSTDIR\${APP_EXE}"
  WriteRegStr HKCU "Software\Classes\*\shell\OpenWithCompile\command" "" '"$INSTDIR\${APP_EXE}" "%1"'
SectionEnd

Section "Uninstall"
  Delete "$INSTDIR\${APP_EXE}"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"

  Delete "$DESKTOP\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk"
  RMDir "$SMPROGRAMS\${APP_NAME}"

  DeleteRegKey HKCU "${UNINSTALL_KEY}"
  ReadRegStr $0 HKCU "Software\Classes\comiple\shell\open\command" ""
  StrCmp $0 '"$INSTDIR\${APP_EXE}" "%1"' 0 +2
  DeleteRegKey HKCU "Software\Classes\comiple"
  DeleteRegKey HKCU "Software\Classes\Directory\shell\OpenWithCompile"
  DeleteRegKey HKCU "Software\Classes\Directory\Background\shell\OpenWithCompile"
  DeleteRegKey HKCU "Software\Classes\*\shell\OpenWithCompile"
SectionEnd
