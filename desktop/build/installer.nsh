; "Open with filex" — the Windows half of the file-type registration.
;
; ⚠⚠ Written by hand instead of using electron-builder's `fileAssociations`,
; and that is the whole point of this file. Its `APP_ASSOCIATE` macro does:
;
;     WriteRegStr SHELL_CONTEXT "Software\Classes\.docx" "" "<our ProgId>"
;
; — it overwrites the DEFAULT ProgId of `.docx`. That is taking the file type,
; at install time, without anybody being asked. On a machine where nothing else
; has claimed `.docx` (a fresh Windows with no Office — exactly the machine this
; feature exists for) that is enough to make filex the handler for every Word
; document on it. electron-builder's own docs also say the macro "works only if
; nsis.perMachine is true", and this installer is deliberately per-user.
;
; What is written here instead is the documented, ADDITIVE registration:
;
;   • a ProgId of our own (`filex.OfficeDocument`) with an open verb,
;   • `Applications\filex.exe` with a friendly name and a SupportedTypes list —
;     this is what puts filex in the "Open with" list at all,
;   • one `OpenWithProgids` value per extension, which ADDS filex to that
;     extension's candidate list and touches nothing already there.
;
; None of it changes what opens a document today. Becoming the DEFAULT is the
; user's act, in Windows' own Default apps page: since Windows 10 the
; `…\FileExts\.docx\UserChoice` key carries a hash over the extension, the
; user's SID and a Microsoft salt, and a value written without a valid hash is
; ignored. Forging it is precisely what that protection exists to stop, so the
; app does not try — Settings opens `ms-settings:defaultapps` and the user is
; one click from finishing.
;
; SHELL_CONTEXT is HKEY_CURRENT_USER for this installer (perMachine: false,
; allowElevation: false in electron-builder.yml), so everything below is written
; and removed under the installing user's own hive.

!define FILEX_PROGID "filex.OfficeDocument"

; The kinds of file the apps on the person's servers open (a .psd where a
; server has an app that opens PSD files) are registered by the RUNNING app,
; not here: they come and go with the servers' apps (src/os-assoc.ts
; windowsAssocReg). Same two halves as the office types below, under a ProgId
; of their own - a .psd is not an "Office document". The uninstaller takes
; back whatever the app left (customUnInstall).
!define FILEX_APP_PROGID "filex.AppDocument"

; "Send to filex" in Explorer's right-click menu.
!define FILEX_SEND_VERB "filex.send"

; One extension, added to filex's candidate list and to filex's own supported
; types. Both halves are needed: OpenWithProgids is what Explorer's "Open with"
; submenu reads, SupportedTypes is what the "Choose another app" dialog reads.
!macro filexClaimExt EXT
  WriteRegStr SHELL_CONTEXT "Software\Classes\${EXT}\OpenWithProgids" "${FILEX_PROGID}" ""
  WriteRegStr SHELL_CONTEXT "Software\Classes\Applications\${APP_EXECUTABLE_FILENAME}\SupportedTypes" "${EXT}" ""
!macroend

!macro filexReleaseExt EXT
  DeleteRegValue SHELL_CONTEXT "Software\Classes\${EXT}\OpenWithProgids" "${FILEX_PROGID}"
!macroend

; ⚠ The two lists below are written out rather than looped through a macro
; name passed as a parameter: NSIS' preprocessor is not a language to be clever
; in, and this file cannot be unit-tested — it is only ever exercised by a real
; installer run. The office types mirror OFFICE_EXTENSIONS in
; desktop/src/openwith.ts; widening one list without the other gives an app that
; offers to open a type it then refuses.

!macro customInstall
  WriteRegStr SHELL_CONTEXT "Software\Classes\${FILEX_PROGID}" "" "Office document"
  WriteRegStr SHELL_CONTEXT "Software\Classes\${FILEX_PROGID}\DefaultIcon" "" "$INSTDIR\${APP_EXECUTABLE_FILENAME},0"
  ; ⚠ The quotes around %1 are not optional. Without them a document in
  ; "C:\Users\Ada Lovelace\Belgeler\rapor.docx" reaches the app as four
  ; arguments, none of which is a file — the failure looks like "the app opened
  ; and did nothing" and only ever happens to people whose paths have spaces.
  WriteRegStr SHELL_CONTEXT "Software\Classes\${FILEX_PROGID}\shell\open\command" "" '"$INSTDIR\${APP_EXECUTABLE_FILENAME}" "%1"'

  WriteRegStr SHELL_CONTEXT "Software\Classes\Applications\${APP_EXECUTABLE_FILENAME}" "FriendlyAppName" "${PRODUCT_NAME}"
  WriteRegStr SHELL_CONTEXT "Software\Classes\Applications\${APP_EXECUTABLE_FILENAME}\shell\open\command" "" '"$INSTDIR\${APP_EXECUTABLE_FILENAME}" "%1"'

  !insertmacro filexClaimExt ".docx"
  !insertmacro filexClaimExt ".doc"
  !insertmacro filexClaimExt ".xlsx"
  !insertmacro filexClaimExt ".xls"
  !insertmacro filexClaimExt ".pptx"
  !insertmacro filexClaimExt ".ppt"
  !insertmacro filexClaimExt ".odt"
  !insertmacro filexClaimExt ".ods"
  !insertmacro filexClaimExt ".odp"
  !insertmacro filexClaimExt ".rtf"
  !insertmacro filexClaimExt ".csv"

  ; "Send to filex" (src/send.ts, src/send-menu.ts): the right-click entry of
  ; files and folders, and "Send to" > filex. Two, because they differ where
  ; it matters: Explorer starts a right-click entry once per selected item
  ; and leaves it out above 15 of them, and hands "Send to" the whole
  ; selection on one command line. AllFilesystemObjects is files AND folders,
  ; so a mixed selection has it too, and it is not on drives.
  WriteRegStr SHELL_CONTEXT "Software\Classes\AllFilesystemObjects\shell\${FILEX_SEND_VERB}" "Icon" '"$INSTDIR\${APP_EXECUTABLE_FILENAME}",0'
  WriteRegStr SHELL_CONTEXT "Software\Classes\AllFilesystemObjects\shell\${FILEX_SEND_VERB}" "MultiSelectModel" "Document"
  ${if} $LANGUAGE == 1055
    WriteRegStr SHELL_CONTEXT "Software\Classes\AllFilesystemObjects\shell\${FILEX_SEND_VERB}" "MUIVerb" "filex'e gönder"
  ${else}
    WriteRegStr SHELL_CONTEXT "Software\Classes\AllFilesystemObjects\shell\${FILEX_SEND_VERB}" "MUIVerb" "Send to filex"
  ${endIf}
  WriteRegStr SHELL_CONTEXT "Software\Classes\AllFilesystemObjects\shell\${FILEX_SEND_VERB}\command" "" '"$INSTDIR\${APP_EXECUTABLE_FILENAME}" --send "%1"'
  CreateShortCut "$SENDTO\filex.lnk" "$INSTDIR\${APP_EXECUTABLE_FILENAME}" "--send" "$INSTDIR\${APP_EXECUTABLE_FILENAME}" 0

  ; Tell Explorer to re-read associations. Without it the new entry does not
  ; appear in "Open with" until the next sign-in, which reads as "the installer
  ; did nothing".
  System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, i 0, i 0)'
!macroend

!macro customUnInstall
  ; Files On-Demand: an app that is not packaged must unregister its sync
  ; roots when it is uninstalled (Microsoft's StorageProviderSyncRootManager
  ; .Unregister page). The engine does it before its own file goes: what was
  ; downloaded stays in the folder as ordinary files, what was only on the
  ; server goes from this computer (the server keeps it). `--by nsis`: only
  ; the folders THIS copy registered; a Store copy's are Windows' to remove
  ; with that package. Not on an update: the new copy keeps serving them.
  ; The app and its engine were closed by the running-app check above.
  ;
  ; First, when this copy shows a folder in File Explorer (the dry run lists
  ; something) and somebody is watching: say what stays and what goes, and
  ; let them stop to keep files first. Cancel stops before anything is
  ; removed. `$LANGUAGE`, not LangString: a LangString must exist in every
  ; language the installer bundles, or -WX fails the build.
  ${ifNot} ${isUpdated}
    Push $R8
    Push $R9
    ${ifNot} ${Silent}
      nsExec::ExecToStack '"$INSTDIR\resources\bin\filex.exe" sync on-demand unregister --all --by nsis --dry-run'
      Pop $R9
      Pop $R8
      ${if} $R9 == 0
      ${andIf} $R8 != ""
        ${if} $LANGUAGE == 1055
          MessageBox MB_OKCANCEL|MB_ICONINFORMATION "filex, filex klasörünüzü Dosya Gezgini'nde gösteriyor; dosyalar açılınca iniyor.$\r$\n$\r$\nfilex kaldırılınca:$\r$\n- açtığınız ya da bu cihazda tuttuğunuz dosyalar klasörde sıradan dosya olarak kalır;$\r$\n- yalnız sunucuda olan dosyalar bu bilgisayardan kalkar (sunucuda durur).$\r$\n$\r$\nBir dosyayı burada tutmak için İptal'e basın, dosyaya sağ tıklayıp $\"Her zaman bu cihazda tut$\" seçin ve sonra yeniden kaldırın." /SD IDOK IDOK filexOdGo
        ${else}
          MessageBox MB_OKCANCEL|MB_ICONINFORMATION "filex shows your filex folder in File Explorer, where files download when they are opened.$\r$\n$\r$\nWhen filex is removed:$\r$\n- files you opened or kept on this device stay in the folder as ordinary files;$\r$\n- files that were only on the server go from this computer (the server keeps them).$\r$\n$\r$\nTo keep a file here, choose Cancel, right-click the file, choose $\"Always keep on this device$\", then uninstall again." /SD IDOK IDOK filexOdGo
        ${endIf}
        Pop $R9
        Pop $R8
        Abort
        filexOdGo:
      ${endIf}
    ${endIf}
    nsExec::Exec '"$INSTDIR\resources\bin\filex.exe" sync on-demand unregister --all --by nsis'
    Pop $R9
    Pop $R9
    Pop $R8
  ${endIf}

  !insertmacro filexReleaseExt ".docx"
  !insertmacro filexReleaseExt ".doc"
  !insertmacro filexReleaseExt ".xlsx"
  !insertmacro filexReleaseExt ".xls"
  !insertmacro filexReleaseExt ".pptx"
  !insertmacro filexReleaseExt ".ppt"
  !insertmacro filexReleaseExt ".odt"
  !insertmacro filexReleaseExt ".ods"
  !insertmacro filexReleaseExt ".odp"
  !insertmacro filexReleaseExt ".rtf"
  !insertmacro filexReleaseExt ".csv"

  ; The kinds the running app registered: every extension in filex's
  ; SupportedTypes loses its filex.AppDocument entry (an office one has none,
  ; so nothing of the above is touched twice). BEFORE the Applications key
  ; goes, since that list is what says which. Not on an update: the new copy
  ; keeps them, and re-asserts its registration at its first start anyway
  ; (the key below goes on an update too).
  ${ifNot} ${isUpdated}
    Push $R8
    Push $R9
    StrCpy $R8 0
    filexUnclaimApps:
      ClearErrors
      EnumRegValue $R9 SHELL_CONTEXT "Software\Classes\Applications\${APP_EXECUTABLE_FILENAME}\SupportedTypes" $R8
      IfErrors filexUnclaimAppsDone
      StrCmp $R9 "" filexUnclaimAppsDone
      DeleteRegValue SHELL_CONTEXT "Software\Classes\$R9\OpenWithProgids" "${FILEX_APP_PROGID}"
      IntOp $R8 $R8 + 1
      Goto filexUnclaimApps
    filexUnclaimAppsDone:
    Pop $R9
    Pop $R8
    DeleteRegKey SHELL_CONTEXT "Software\Classes\${FILEX_APP_PROGID}"
  ${endIf}

  ; "Send to filex". On an update too: the new copy's installer writes both.
  DeleteRegKey SHELL_CONTEXT "Software\Classes\AllFilesystemObjects\shell\${FILEX_SEND_VERB}"
  Delete "$SENDTO\filex.lnk"

  DeleteRegKey SHELL_CONTEXT "Software\Classes\${FILEX_PROGID}"
  DeleteRegKey SHELL_CONTEXT "Software\Classes\Applications\${APP_EXECUTABLE_FILENAME}"
  System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, i 0, i 0)'
!macroend
