@echo off
rem Install the media-curator CLI (mc) for Windows.
rem Usage: install.bat          (latest release)
rem        install.bat v1.2.3   (pin a release tag)
setlocal enabledelayedexpansion

set "REPO=markmybytes/media-curator"
set "BIN=mc"
set "VERSION=%~1"
if not "%VERSION%"=="" goto :version_arg
set "API=https://api.github.com/repos/%REPO%/releases/latest"
goto :version_done
:version_arg
set "TAG=%VERSION%"
if /i not "%TAG:~0,1%"=="v" set "TAG=v%TAG%"
set "API=https://api.github.com/repos/%REPO%/releases/tags/%TAG%"
:version_done

if /i "%PROCESSOR_ARCHITECTURE%"=="AMD64" (set "ARCH=amd64") else if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" (set "ARCH=arm64") else (
  echo error: unsupported architecture "%PROCESSOR_ARCHITECTURE%" ^(expected AMD64 or ARM64^) 1>&2
  exit /b 1
)

where curl.exe >nul 2>&1
if errorlevel 1 (
  echo error: curl.exe not found; it ships with Windows 10 1803 or later 1>&2
  exit /b 1
)

set "TARGET=%USERPROFILE%\.local\bin"
if not exist "%TARGET%" mkdir "%TARGET%"
if errorlevel 1 (
  echo error: could not create "%TARGET%" 1>&2
  exit /b 1
)

set "TMPDIR=%TEMP%\mc-install-%RANDOM%%RANDOM%"
mkdir "%TMPDIR%" 2>nul
if errorlevel 1 (
  echo error: could not create temp directory "%TMPDIR%" 1>&2
  exit /b 1
)

set "RELEASE_JSON=%TMPDIR%\release.json"
curl.exe -fsSL "%API%" -o "%RELEASE_JSON%"
if errorlevel 1 (
  set "ERR=could not query %API%"
  goto :fail
)

set "TAG="
for /f "usebackq delims=" %%T in (`powershell -NoProfile -Command "(Get-Content -Raw -LiteralPath $env:RELEASE_JSON | ConvertFrom-Json).tag_name"`) do set "TAG=%%T"
if not defined TAG (
  set "ERR=could not determine release tag from release JSON"
  goto :fail
)

set "ASSET=%BIN%_windows_%ARCH%.exe"
set "DIGEST="
for /f "usebackq delims=" %%D in (`powershell -NoProfile -Command "(Get-Content -Raw -LiteralPath $env:RELEASE_JSON | ConvertFrom-Json).assets | Where-Object { $_.name -eq $env:ASSET } | Select-Object -ExpandProperty digest"`) do set "DIGEST=%%D"
if not defined DIGEST (
  set "ERR=release %TAG% lists no digest for %ASSET%; refusing to install an unverified binary"
  goto :fail
)
set "EXPECTED="
if /i "!DIGEST:~0,7!"=="sha256:" set "EXPECTED=!DIGEST:~7!"
if not defined EXPECTED (
  set "ERR=unexpected digest format for %ASSET%: !DIGEST!"
  goto :fail
)

set "URL=https://github.com/%REPO%/releases/download/%TAG%/%ASSET%"
set "FILE=%TMPDIR%\%ASSET%"
curl.exe -fsSL "%URL%" -o "%FILE%"
if errorlevel 1 (
  set "ERR=download failed: %URL%"
  goto :fail
)

set "ACTUAL="
for /f "skip=1 delims=" %%H in ('certutil -hashfile "%FILE%" SHA256') do (
  set "ACTUAL=%%H"
  goto :got_hash
)
:got_hash
if not defined ACTUAL (
  set "ERR=could not compute SHA-256 for %ASSET%"
  goto :fail
)
set "ACTUAL=!ACTUAL: =!"
if /i not "!EXPECTED!"=="!ACTUAL!" (
  set "ERR=sha256 mismatch for %ASSET%: expected !EXPECTED!, got !ACTUAL!"
  goto :fail
)

copy /y "%FILE%" "%TARGET%\%BIN%.exe" >nul
if errorlevel 1 (
  set "ERR=could not copy %BIN%.exe to %TARGET%"
  goto :fail
)

set "USERPATH="
for /f "usebackq delims=" %%P in (`powershell -NoProfile -Command "[Environment]::GetEnvironmentVariable('Path','User')"`) do set "USERPATH=%%P"
set "TARGET_NORM=!TARGET:\=!"
set "USERPATH_NORM=!USERPATH:\=!"
echo "!USERPATH_NORM!" | findstr /i /c:"!TARGET_NORM!" >nul
if errorlevel 1 (
  echo warning: %TARGET% is not in your user PATH.
  echo Add it manually: System Properties ^> Environment Variables ^> User variables ^> Path ^> New ^> %TARGET%
  echo Then open a new terminal.
) else (
  echo PATH already contains %TARGET%.
)

"%TARGET%\%BIN%.exe" --version
if errorlevel 1 (
  set "ERR=installed %TARGET%\%BIN%.exe but '%BIN% --version' failed"
  goto :fail
)

echo installed %BIN% %TAG% to %TARGET%
if exist "%TMPDIR%" rmdir /s /q "%TMPDIR%"
exit /b 0

:fail
echo error: %ERR% 1>&2
if exist "%TMPDIR%" rmdir /s /q "%TMPDIR%"
exit /b 1
