@echo off
chcp 65001 > nul
setlocal enabledelayedexpansion

REM ============================================================
REM   DVM Git 提交脚本
REM   强制遵循 DVM 规范提交格式: type: description
REM   type 必须是: feat | fix | refactor | test | chore | docs | revert
REM ============================================================

echo.
echo ============================================
echo   DVM Git Commit
echo ============================================
echo.

REM 显示当前工作区状态
echo [1/4] 当前变更状态:
git status -s
if errorlevel 1 (
    echo [Error] git status 失败
    exit /b 1
)
echo.

REM 暂存所有变更（未暂存则自动 add）
git diff --cached --quiet 2>nul
if errorlevel 1 (
    echo [2/4] 检测到已暂存变更，跳过 add。
) else (
    echo [2/4] 无已暂存变更，自动执行 git add -A
    git add -A
    if errorlevel 1 (
        echo [Error] git add 失败
        exit /b 1
    )
)
echo.

REM 选择提交类型
:select_type
echo [3/4] 选择提交类型:
echo   1. feat       新增功能
echo   2. fix        修复问题
echo   3. refactor   重构
echo   4. test       测试
echo   5. chore      构建/工具/依赖杂项（例: commit.bat 升级、CI、脚本改动）
echo   6. docs       文档（.md/.trae/documents、README、注释）
echo   7. revert     回滚某次提交
set "choice="
set /p choice="请输入序号 [1-7]: "

set "commit_type="
if "%choice%"=="1" set "commit_type=feat"
if "%choice%"=="2" set "commit_type=fix"
if "%choice%"=="3" set "commit_type=refactor"
if "%choice%"=="4" set "commit_type=test"
if "%choice%"=="5" set "commit_type=chore"
if "%choice%"=="6" set "commit_type=docs"
if "%choice%"=="7" set "commit_type=revert"

if "%commit_type%"=="" (
    echo [Error] 无效选择，请重新输入。
    echo.
    goto select_type
)

REM 输入描述
:input_desc
echo.
set "desc="
set /p desc="请输入提交描述: "

if "%desc%"=="" (
    echo [Error] 描述不能为空。
    goto input_desc
)

REM 组合并预览提交信息
set "commit_msg=%commit_type%: %desc%"

echo.
echo --------------------------------------------
echo 提交信息: %commit_msg%
echo --------------------------------------------
echo.
set "confirm="
set /p confirm="确认提交? [y/n]: "
if /i not "%confirm%"=="y" (
    echo [Abort] 已取消提交。
    exit /b 1
)

REM 执行提交
echo.
echo [4/4] 执行 git commit...
git commit -m "%commit_msg%"
if errorlevel 1 (
    echo.
    echo [Error] 提交失败。
    exit /b 1
)

echo.
echo [Success] 提交完成。
endlocal
exit /b 0
