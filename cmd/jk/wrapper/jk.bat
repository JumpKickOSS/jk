@echo off
rem jk wrapper, written by `jk wrapper`: runs the jk installed for this user, and installs one
rem first when there is none (the installer checks the release's signatures).
setlocal
if not defined JK_HOME if not defined USERPROFILE (echo jk: USERPROFILE is not set: set it, or JK_HOME 1>&2 & exit /b 2)
if defined JK_HOME (set "JK_BIN=%JK_HOME%\bin\jk.exe") else (set "JK_BIN=%USERPROFILE%\.jk\bin\jk.exe")
if not exist "%JK_BIN%" (
  if not defined JK_INSTALL_URL set "JK_INSTALL_URL=https://jumpkick.build/install.ps1"
  echo jk is not installed: installing it from %JK_INSTALL_URL% 1>&2
  powershell -NoProfile -ExecutionPolicy Bypass -Command "irm $env:JK_INSTALL_URL | iex" || exit /b 1
)
"%JK_BIN%" %*
