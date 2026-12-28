@echo off
setlocal
where bash >nul 2>nul || (echo Git Bash is required.& exit /b 1)
if not "%~1"=="" goto cli
echo 1^) Setup ^(git pull / git push^)
echo 3^) Stop all builds in GitHub Actions
echo 6^) Releases
echo 0^) Exit
set "choice="
set /p "choice=Selection: "
if "%choice%"=="0" exit /b 0
if "%choice%"=="1" (bash "%~dp0build.sh" setup & exit /b)
if "%choice%"=="6" (bash "%~dp0build.sh" releases & exit /b)
if "%choice%"=="3" (bash "%~dp0build.sh" stop-builds & exit /b)
echo Invalid selection
exit /b 2
:cli
bash "%~dp0build.sh" %*
exit /b %errorlevel%
