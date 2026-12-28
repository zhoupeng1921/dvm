# DVM 测试说明

本目录存放构建时会拷到 `artifacts/` 旁的回归脚本（`build.ps1` 会自动复制并执行）。

| 文件 | 作用 | 依赖网络 | 耗时 |
|---|---|---|---|
| `run-smoke-local.ps1` | 离线冒烟：54+ 项 CLI/UI 断言（init/doctor/list/use/shim 硬链接/幽灵版本自愈/uninstall/clean/env/ui 端点） | 否 | ~15s |
| `run-e2e-fake-registry.ps1` | 端到端：本地 HTTP 假 registry + 现场生成假 maven zip，验证 `install maven@3` 前缀解析、精确目录、shim 路由、校验和拒绝、UI remove | 否（仅 localhost） | ~15s |
| `../verify.ps1` | 静态检查：`go vet` + 硬编码下载地址审计 + `go test ./...` | 部分单测会探测网络 | ~60s |

## 一键全跑

```powershell
# 1) 审计 + 单测（不产出二进制）
.\verify.ps1 -GoRoot "C:\Users\zhouxy\.dvm\runtimes\go\1.24.3"

# 2) 构建 + 冒烟 + 端到端（产出 artifacts\dvm.exe）
.\build.ps1 -GoRoot "C:\Users\zhouxy\.dvm\runtimes\go\1.24.3" -Test -Smoke -E2E

# 3) 打包分发 zip（含 install.bat / dvm.exe / registry）
.\package.ps1 -GoRoot "C:\Users\zhouxy\.dvm\runtimes\go\1.24.3"
```

`-GoRoot` 可按机器实际 Go SDK 路径替换（不传时 build.ps1 会自己找 DevSwitch / 系统 Go）。

## 单独运行脚本

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tests\run-smoke-local.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tests\run-e2e-fake-registry.ps1
# 指定二进制：
powershell -NoProfile -ExecutionPolicy Bypass -File tests\run-smoke-local.ps1 -DvmExe D:\path\dvm.exe
```

脚本自动定位 `dvm.exe` 的顺序：`-DvmExe` → 环境变量 `DVM_EXE` → 同目录 → 仓库 `artifacts\dvm.exe`。

## 沙箱与安全

- 两个脚本都在 `dvm.exe` 同级建临时沙箱（`.smoke-home-*` / `.e2e-home-*`），临时把 `USERPROFILE`/`HOME` 指过去，**绝不读写真实的 `~/.dvm`**；结束后恢复环境变量并删除沙箱。
- 冒烟脚本把沙箱放在与 `dvm.exe` 同卷，才能断言 **shim 硬链接**（`fsutil hardlink list` 应同时列出 shim 与 `dvm.exe`）；若 exe 所在目录不可写会自动退回 `%TEMP%` 并跳过该组断言（打印 `[SKIP]`）。
- E2E 脚本用 `HttpListener` 监听 `http://localhost:<随机端口>/` 提供假 YAML 与 zip，端口随机；结束时杀掉子进程。

## 常见坑

- 脚本含中文断言，**必须保存为 UTF-8 with BOM**（PowerShell 5 无 BOM 会按 GBK 解码导致引号吞并、解析失败）。若用编辑器改过，写回时保留 BOM。
- 子进程输出是 UTF-8（无 BOM），`Get-Content` 要显式加 `-Encoding UTF8`，否则中文断言会乱码。
- 冒烟断言包含"joins 中文"文本（如 `已自愈:`、`Now using:`），改输出文案时记得同步改脚本。
- 硬链接要求 shim 目录与 `dvm.exe` 在同一卷；跨卷（例如把 dvm.exe 放 C:、`~/.dvm` 在 D:）会回退成整份复制，属预期行为。
