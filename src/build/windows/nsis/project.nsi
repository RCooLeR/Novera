Unicode true

####
## Please note: Template replacements don't work in this file. They are provided with default defines like
## mentioned underneath.
## If the keyword is not defined, "wails_tools.nsh" will populate them.
## If they are defined here, "wails_tools.nsh" will not touch them. This allows you to use this project.nsi manually
## from outside of Wails for debugging and development of the installer.
## 
## For development first make a wails nsis build to populate the "wails_tools.nsh":
## > wails build --target windows/amd64 --nsis
## Then you can call makensis on this file with specifying the path to your binary:
## For a AMD64 only installer:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\..\..\bin\app.exe
## For a ARM64 only installer:
## > makensis -DARG_WAILS_ARM64_BINARY=..\..\..\..\bin\app.exe
## For a installer with both architectures:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\..\..\bin\app-amd64.exe -DARG_WAILS_ARM64_BINARY=..\..\..\..\bin\app-arm64.exe
####
## The following information is taken from the wails_tools.nsh file, but they can be overwritten here.
####
## !define INFO_PROJECTNAME    "my-project" # Default "Novera"
## !define INFO_COMPANYNAME    "My Company" # Default "rcooler"
## !define INFO_PRODUCTNAME    "My Product Name" # Default "Novera"
## !define INFO_PRODUCTVERSION "1.0.0"     # Default "0.1.0"
## !define INFO_COPYRIGHT      "(c) Now, My Company" # Default "© 2026, My Company"
###
## !define PRODUCT_EXECUTABLE  "Application.exe"      # Default "${INFO_PROJECTNAME}.exe"
## !define UNINST_KEY_NAME     "UninstKeyInRegistry"  # Default "${INFO_COMPANYNAME}${INFO_PRODUCTNAME}"
####
## !define REQUEST_EXECUTION_LEVEL "admin"            # Default "admin"  see also https://nsis.sourceforge.io/Docs/Chapter4.html
####
## Include the wails tools
####
!include "wails_tools.nsh"

!ifndef NOVERA_FILE_VERSION
    !define NOVERA_FILE_VERSION "${INFO_PRODUCTVERSION}.0"
!endif
VIProductVersion "${NOVERA_FILE_VERSION}"
VIFileVersion    "${NOVERA_FILE_VERSION}"

VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

# Enable HiDPI support. https://nsis.sourceforge.io/Reference/ManifestDPIAware
ManifestDPIAware true

!include "MUI.nsh"

!ifndef NOVERA_ICON
    !define NOVERA_ICON "..\..\..\..\bin\desktop\icon.ico"
!endif
!ifndef NOVERA_NOTICES_DIR
    !define NOVERA_NOTICES_DIR "${__FILEDIR__}\..\..\..\frontend\dist"
!endif
!define MUI_ICON "${NOVERA_ICON}"
!define MUI_UNICON "${NOVERA_ICON}"
# !define MUI_WELCOMEFINISHPAGE_BITMAP "resources\leftimage.bmp" #Include this to add a bitmap on the left side of the Welcome Page. Must be a size of 164x314
!define MUI_FINISHPAGE_NOAUTOCLOSE # Wait on the INSTFILES page so the user can take a look into the details of the installation steps
!define MUI_ABORTWARNING # This will warn the user if they exit from the installer.

!insertmacro MUI_PAGE_WELCOME # Welcome to the installer page.
# !insertmacro MUI_PAGE_LICENSE "resources\eula.txt" # Adds a EULA page to the installer
!define MUI_PAGE_CUSTOMFUNCTION_LEAVE ValidateInstallDirectory
!insertmacro MUI_PAGE_DIRECTORY # In which folder install page.
!insertmacro MUI_PAGE_INSTFILES # Installing page.
!insertmacro MUI_PAGE_FINISH # Finished installation page.

!define MUI_UNCONFIRMPAGE_TEXT_TOP "Remove $(^Name) from this computer? Settings, encrypted credentials, audit logs, WebView2 data and workspace files will be kept. To clear saved credentials first, cancel and use the app's settings."
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES # Uninstalling page

!insertmacro MUI_LANGUAGE "English" # Set the Language of the installer

!ifdef NOVERA_SIGN_INSTALLER
    # This runs before the uninstaller is embedded in the signed outer installer.
    !uninstfinalize 'signtool sign /sha1 "$%NOVERA_SIGN_THUMBPRINT%" /fd SHA256 /tr "$%NOVERA_TIMESTAMP_SERVER%" /td SHA256 "%1" && signtool verify /pa /all "%1"' = 0
!endif

Name "${INFO_PRODUCTNAME}"
!ifndef ARG_NOVERA_OUTPUT_DIR
    !define ARG_NOVERA_OUTPUT_DIR "..\..\..\..\bin"
!endif
OutFile "${ARG_NOVERA_OUTPUT_DIR}\${INFO_PROJECTNAME}-${ARCH}-installer.exe"
!if "${WAILS_INSTALL_SCOPE}" == "user"
    !define NOVERA_DEFAULT_INSTALL_DIR "$LOCALAPPDATA\Programs\${INFO_COMPANYNAME}\${INFO_PRODUCTNAME}"
!else
    !define NOVERA_DEFAULT_INSTALL_DIR "$PROGRAMFILES64\${INFO_COMPANYNAME}\${INFO_PRODUCTNAME}"
!endif
InstallDir "${NOVERA_DEFAULT_INSTALL_DIR}"
ShowInstDetails show # This will always show the installation details.

Var PreviousInstallDir
Var StagedExecutable

!macro SetInstallShellContext
    !if "${WAILS_INSTALL_SCOPE}" == "user"
        SetShellVarContext current
    !else
        SetShellVarContext all
    !endif
!macroend

!macro ReadInstallLocation Parent
    ReadRegStr $PreviousInstallDir SHCTX "${UNINST_KEY}" "InstallLocation"
    ${If} $PreviousInstallDir == ""
        # Earlier installers registered only the executable and uninstall command.
        ReadRegStr $0 SHCTX "${UNINST_KEY}" "DisplayIcon"
        ${Parent} "$0" $1
        ReadRegStr $2 SHCTX "${UNINST_KEY}" "UninstallString"
        ${If} $1 != ""
        ${AndIf} $0 == "$1\${PRODUCT_EXECUTABLE}"
        ${AndIf} $2 == '$\"$1\uninstall.exe$\"'
            StrCpy $PreviousInstallDir $1
        ${EndIf}
    ${EndIf}
!macroend

Function .onInit
    !insertmacro wails.checkArchitecture
    !insertmacro SetInstallShellContext
    SetRegView 64
    !insertmacro ReadInstallLocation "${GetParent}"
    ${If} $PreviousInstallDir != ""
    ${AndIf} $INSTDIR == "${NOVERA_DEFAULT_INSTALL_DIR}"
        StrCpy $INSTDIR $PreviousInstallDir
    ${EndIf}
FunctionEnd

Function ValidateInstallDirectory
    ${GetFileName} "$INSTDIR" $0
    ${If} $PreviousInstallDir != $INSTDIR
    ${AndIf} $0 != "${INFO_PRODUCTNAME}"
        MessageBox MB_OK|MB_ICONSTOP "Choose a dedicated ${INFO_PRODUCTNAME} subfolder." /SD IDOK
        SetErrorLevel 66
        Abort
    ${EndIf}
    ${If} $PreviousInstallDir != ""
    ${AndIf} $PreviousInstallDir != $INSTDIR
        MessageBox MB_OK|MB_ICONSTOP "Update ${INFO_PRODUCTNAME} in $PreviousInstallDir or uninstall the previous copy first." /SD IDOK
        SetErrorLevel 66
        Abort
    ${EndIf}
    ${If} $PreviousInstallDir != $INSTDIR
        ${If} ${FileExists} "$INSTDIR\${PRODUCT_EXECUTABLE}"
        ${OrIf} ${FileExists} "$INSTDIR\uninstall.exe"
            MessageBox MB_OK|MB_ICONSTOP "This folder already contains an application or uninstaller. Choose another ${INFO_PRODUCTNAME} subfolder." /SD IDOK
            SetErrorLevel 66
            Abort
        ${EndIf}
    ${EndIf}
    SetErrorLevel 0
FunctionEnd

Function un.onInit
    !insertmacro SetInstallShellContext
    SetRegView 64
    !insertmacro ReadInstallLocation "${un.GetParent}"
    ${If} $PreviousInstallDir == ""
    ${OrIf} $PreviousInstallDir != $INSTDIR
        MessageBox MB_OK|MB_ICONSTOP "Start uninstall from the registered ${INFO_PRODUCTNAME} installation in Windows Settings." /SD IDOK
        SetErrorLevel 66
        Abort
    ${EndIf}
FunctionEnd

Function ReadWebView2Version
    SetRegView 64
    ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}" "pv"
    !if "${WAILS_INSTALL_SCOPE}" == "user"
        ${If} $0 == ""
        ${OrIf} $0 == "0.0.0.0"
            ReadRegStr $0 HKCU "Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}" "pv"
        ${EndIf}
    !endif
FunctionEnd

Section
    !insertmacro SetInstallShellContext
    # Silent installs can bypass the directory page and use /D=.
    Call ValidateInstallDirectory

    # Probe the exact upgrade target without changing its contents. Never
    # terminate a running application or discard an unsaved document.
    ${If} ${FileExists} "$INSTDIR\${PRODUCT_EXECUTABLE}"
        System::Call 'kernel32::CreateFileW(w "$INSTDIR\${PRODUCT_EXECUTABLE}", i 0x40000000, i 0, p 0, i 3, i 0, p 0) p.r0'
        ${If} $0 == -1
            MessageBox MB_OK|MB_ICONSTOP "Close ${INFO_PRODUCTNAME} and check write access to the installation folder before updating." /SD IDOK
            SetErrorLevel 68
            Abort
        ${EndIf}
        System::Call 'kernel32::CloseHandle(p r0)'
    ${EndIf}

    Call ReadWebView2Version
    ${If} $0 == ""
    ${OrIf} $0 == "0.0.0.0"
        DetailPrint "Installing Microsoft Edge WebView2 Runtime"
        InitPluginsDir
        SetOutPath "$PLUGINSDIR"
        File "MicrosoftEdgeWebview2Setup.exe"
        ClearErrors
        ExecWait '"$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe" /silent /install' $1
        IfErrors 0 +2
            StrCpy $1 "could not start setup"
        Call ReadWebView2Version
        ${If} $0 == ""
        ${OrIf} $0 == "0.0.0.0"
            DetailPrint "WebView2 Runtime setup failed ($1)."
            MessageBox MB_OK|MB_ICONSTOP "${INFO_PRODUCTNAME} requires the Microsoft Edge WebView2 Runtime. Install the Evergreen Runtime from https://developer.microsoft.com/microsoft-edge/webview2/ and run setup again." /SD IDOK
            SetErrorLevel 67
            Abort
        ${EndIf}
    ${EndIf}

    Call PublishExecutable
    SetOutPath "$INSTDIR"
    ClearErrors
    File "/oname=THIRD-PARTY-NOTICES.txt" "${NOVERA_NOTICES_DIR}\THIRD-PARTY-NOTICES.txt"
    File "/oname=THIRD-PARTY-INVENTORY.json" "${NOVERA_NOTICES_DIR}\THIRD-PARTY-INVENTORY.json"
    ${If} ${Errors}
        MessageBox MB_OK|MB_ICONSTOP "Setup could not write the dependency notices. Check access and run setup again." /SD IDOK
        SetErrorLevel 68
        Abort
    ${EndIf}
    ClearErrors
    !insertmacro wails.writeUninstaller
    ${If} ${Errors}
        MessageBox MB_OK|MB_ICONSTOP "Setup could not register the uninstaller. Run setup again after checking access to the installation folder." /SD IDOK
        SetErrorLevel 68
        Abort
    ${EndIf}
    WriteRegStr SHCTX "${UNINST_KEY}" "InstallLocation" "$INSTDIR"

    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols
SectionEnd

Function PublishExecutable
    # The staging file is on the same volume. Keep the current executable
    # intact until extraction is complete and Windows accepts the replacement.
    StrCpy $StagedExecutable ""
    ClearErrors
    SetOutPath "$INSTDIR"
    IfErrors executable_failed
    GetTempFileName $StagedExecutable "$INSTDIR"
    IfErrors executable_failed
    SetOverwrite on
    !ifdef SUPPORTS_AMD64
        ${If} ${IsNativeAMD64}
            File "/oname=$StagedExecutable" "${ARG_WAILS_AMD64_BINARY}"
        ${EndIf}
    !endif
    !ifdef SUPPORTS_ARM64
        ${If} ${IsNativeARM64}
            File "/oname=$StagedExecutable" "${ARG_WAILS_ARM64_BINARY}"
        ${EndIf}
    !endif
    IfErrors executable_failed
    # MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH. Disallow copying.
    System::Call 'kernel32::MoveFileExW(w "$StagedExecutable", w "$INSTDIR\${PRODUCT_EXECUTABLE}", i 0x9) i.r0'
    ${If} $0 != 0
        Return
    ${EndIf}

    executable_failed:
    ${If} $StagedExecutable != ""
        Delete "$StagedExecutable"
    ${EndIf}
    MessageBox MB_OK|MB_ICONSTOP "Setup could not replace ${PRODUCT_EXECUTABLE}. Close ${INFO_PRODUCTNAME}, check access and free disk space, then run setup again." /SD IDOK
    SetErrorLevel 68
    Abort
FunctionEnd

Section "uninstall"
    !insertmacro SetInstallShellContext

    SetOutPath "$TEMP"
    ClearErrors
    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
    ${If} ${Errors}
        MessageBox MB_OK|MB_ICONSTOP "Close ${INFO_PRODUCTNAME} and any process using its files, then run uninstall again." /SD IDOK
        SetErrorLevel 68
        Abort
    ${EndIf}

    Delete "$INSTDIR\THIRD-PARTY-NOTICES.txt"
    Delete "$INSTDIR\THIRD-PARTY-INVENTORY.json"
    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"

    !insertmacro wails.unassociateFiles
    !insertmacro wails.unassociateCustomProtocols

    !insertmacro wails.deleteUninstaller
    RMDir "$INSTDIR"
    DetailPrint "${INFO_PRODUCTNAME} profile and workspace data were kept."
SectionEnd
