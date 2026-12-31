# DVM — Developer Version Manager

[![CI](https://github.com/zhoupeng1921/dvm/actions/workflows/ci.yml/badge.svg)](https://github.com/zhoupeng1921/dvm/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.23%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows%2010%2F11-0078D4?logo=windows&logoColor=white)](#platform-status)

**English** | [简体中文](README.md)

Primary repo: [Gitee](https://gitee.com/zhoushouyi/dvm) · GitHub mirror: [zhoupeng1921/dvm](https://github.com/zhoupeng1921/dvm) (auto-synced every 30 minutes)

DVM is a Windows-first developer runtime manager written in Go. It installs, switches, and removes multiple versions of **11 tools** in isolated folders under `~/.dvm/runtimes`, routes commands through lightweight shims, supports Chinese mirrors, and ships with a local web console (`dvm ui`) plus named **projects** that can switch a whole toolchain at once or automatically per folder via `.dvm.toml`.

> **Note on UI language**: The web console and CLI messages are currently **Chinese-only**. The screenshots and demo below show the Chinese UI — see [UI label reference](#ui-label-reference) for the meaning of each control. English UI localization is on the roadmap; the CLI commands themselves are ASCII and documented below.

---

## Supported tools

DVM works out of the box with **11 tools**. The tool name in the first column is what you pass to commands such as `dvm install jdk@21` or `dvm current maven`.

| Tool | What it manages | Version source (default) | Built-in download sources (official + China mirrors) |
| --- | --- | --- | --- |
| `jdk` | Java Development Kit (`java`, `javac`, `jar`, ...) | Adoptium Temurin live API; optional Oracle JDK CDN | Official Adoptium; Tsinghua TUNA, Oracle CDN |
| `maven` | Apache Maven (`mvn`, `mvnDebug`); uses the active `jdk` at runtime | Discovered dynamically from Apache dlcdn / mirror directories | Official dlcdn; Aliyun, Tsinghua TUNA, Huawei Cloud (keeps historical versions) |
| `node` | Node.js (`node`, `npm`, `npx`) | nodejs.org live index | Official nodejs.org; Tsinghua TUNA, Aliyun |
| `go` | Go toolchain (`go`, `gofmt`) | go.dev/dl live index | Official go.dev; Aliyun, USTC |
| `python` | CPython (`python`, `pip`, ...) | python.org/ftp/python live index | Official python.org; Tsinghua TUNA |
| `rust` | Rust toolchain (`rustc`, `cargo`, ...) | static.rust-lang.org/dist live index | Official static.rust-lang.org; USTC |
| `php` | PHP (`php`, ...) | windows.php.net live index | Official source (custom mirrors supported) |
| `pip` | Python package manager `pip` | PyPI JSON API live index | Official PyPI; Aliyun, Tsinghua TUNA |
| `uv` | uv (Python package / environment manager) | GitHub Releases live index | Official GitHub; `gh-proxy` by default (switchable to `official`) |
| `yarn` | Yarn package manager (JS script; needs `node`) | npm registry live index | Official npm registry; npmmirror |
| `pnpm` | pnpm package manager (JS script; needs `node`) | npm registry live index | Official npm registry; npmmirror |

Notes:

- **Tool names**: Java is managed as `jdk` (not `java`); Maven is `maven`. `npm` / `npx` come bundled with each `node` version and are not managed separately. `mvn` runs against the currently active `jdk`.
- **About "download source"**: this is where the *tool package itself* is downloaded from, not your dependency repositories (Maven `settings.xml` mirrors, npm/pip dependency registries, etc. are outside DVM's scope).
- **Per-tool notes**: `php` official prebuilt binaries are Windows-only; `pip` installs the wheel which has no standalone `pip.exe` (use `python -m pip`); `maven` historical versions from mirrors without `.sha512` files are installed with a warning that checksum verification was skipped.
- **Other tools**: not built in (for example .NET, Ruby, Deno). You can register custom YAML providers with `dvm provider add`, but they are outside the out-of-the-box set.

---

## Quick start (Windows x64, 3 steps)

1. **Download** [dist/dvm-v0.2.0-windows-amd64.zip](dist/dvm-v0.2.0-windows-amd64.zip) (on [Gitee](https://gitee.com/zhoushouyi/dvm), open the file and click "下载"; about 7.4 MB).
2. **Extract and double-click `install.bat`** — writes PATH (user scope, no admin required), copies `registry/`, runs `dvm init`, and verifies the bundled `dvm.exe` SHA256 before installing.
3. **Open a new terminal and run `dvm ui`** — in the browser, install / switch / remove tools, change download sources, update, prune, clean, and run diagnostics with your mouse.

```bash
dvm version              # confirm version + commit + build time
dvm self-update          # update DVM itself later (SHA256 verified, atomic replace, rollback)
```

### Demo

![DVM demo: launch console, add a project, switch, bind to folder, install](docs/demo.gif)

---

## Web console (`dvm ui`)

```bash
dvm ui                        # start local console (random port, opens browser)
dvm ui --no-open              # print the URL only
dvm ui --addr 127.0.0.1:7878  # fixed address
```

The server listens on loopback only. The startup URL contains a one-time token (opening the page without a token returns 403; API calls return 401). The page and CLI share the same `~/.dvm` data (`config.toml`, `state.json`, `groups.json`, `binmap.json`, `runtimes/`). Press `Ctrl+C` to stop.

![DVM web console](ui-console.jpg)

**Projects (top panel)**

- A **project** is a named set of tool versions (for example `web-app = node@22 ... jdk@21 ... maven@3.9.8`), stored in `~/.dvm/groups.json`.
- **Add project**: click **＋ 新增项目**, enter a name, pick one tool + version and click **＋ 添加到项目**, repeat for each tool (each appears as a removable tag), then save. Tools are added one by one instead of showing a giant grid.
- **Switch** (**切换**): applies the whole project globally (equivalent to `dvm project use <name>`).
- **Bind to folder…** (**绑定到目录…**): choose any existing folder; writes `.dvm.toml` with `group = "<name>"` there. Commands run inside that folder (or its subdirectories) automatically use the project's versions via shims, without affecting other folders. **取消绑定** removes the current folder's binding.
- A blue banner shows the `.dvm.toml` found from the current directory and the resolved versions.

**Installed runtimes & installing**

- Left column lists installed tools / versions; **切换** activates a version, the trash button removes it (confirmation first). **真实版本** shows the output of running the actual binary (`java -version`, `mvn -v`, `go version`, `node -v`, `python --version`, `php -v`); **检查版本** re-runs probes and **刷新** rescans `~/.dvm/runtimes`.
- Right column searches versions live (prefix, `>=11`, or substring like `29`), lets you pick the **下载源 / download source**, streams install logs with cancel support, and falls back to the official source once if a mirror fails. Maven versions are discovered dynamically from the selected source (Huawei Cloud has historical versions; official only keeps current ones).

**Maintenance center (bottom, collapsed by default)** — doctor diagnostics, update check/apply/force reinstall, prune old versions (preview first, active versions always kept), and clean cache / shims / binmap (preview then confirm).

![Version search](ui-search.jpg)

![Maintenance center](ui-maintenance.jpg)

### UI label reference

| Chinese label | English meaning |
| --- | --- |
| 项目 | Projects |
| 当前目录 | Current directory (where `dvm ui` was started) |
| ＋ 新增项目 | + Add project |
| 切换 | Switch to this project / version (global) |
| 绑定到目录… / 取消绑定 | Bind to folder… / Unbind |
| 已绑定当前目录 | Bound to current directory |
| 删除项目 | Delete project |
| 已安装的运行时 | Installed runtimes |
| 激活中 / 当前 | Active / Current |
| 真实版本 / 检查版本 | Real version output / Check real versions |
| 过滤工具 / 版本 / 刷新 | Filter tools / versions / Refresh |
| 安装新版本 | Install new version |
| 版本搜索 / 下载源 / 安装 / 取消安装 | Version search / Download source / Install / Cancel install |
| 维护中心 | Maintenance center |
| 环境诊断 / 运行诊断 | Doctor / Run diagnostics |
| 更新 / 检查可升级 / 强制重装 | Update / Check updates / Force reinstall |
| 清理旧版本 / 预览 / 确认清理 | Prune old versions / Preview / Confirm cleanup |
| 清理缓存 / 文件 | Clean cache / files |

---

## Projects and per-folder switching

Most intuitive workflow: **create a project (pick tools + versions) → Switch globally or Bind to a folder**.

```bash
dvm project add web-app node@22 jdk@21   # create a project; versions can be prefixes (highest installed match)
dvm project list                         # list projects ([当前] marks the one matching global active state)
dvm project use web-app                  # apply all tools in the project globally (atomic: resolves all first)
dvm project bind web-app                 # bind current folder -> writes .dvm.toml
dvm project bind web-app --dir D:\code\web   # bind an existing folder
dvm project unbind                       # remove binding (deletes .dvm.toml if it has no [tools])
dvm project remove web-app               # delete project
```

You can also create or inspect `.dvm.toml` directly:

```bash
dvm project init --group web-app         # reference a project in the current folder
dvm project init node@18 jdk@21          # pin explicit worker versions
dvm project init                         # write the current active set
dvm project show                         # show the nearest .dvm.toml, resolution and effective versions
```

```toml
group = "web-app"      # optional: reference a project from ~/.dvm/groups.json

[tools]                # optional: overrides group entries for the same tool
node = "18"
jdk = "21"
```

Priority per tool: project `[tools]` > project's `group` > global `state.json`. On every invocation the shim walks upward from the working directory to the nearest `.dvm.toml`; a project version that is not installed falls back to the global active version with a warning on stderr, and an unparsable file is ignored. `dvm current` / `dvm list` show effective versions and source (`project` / `group:<name>`).

`dvm group create/list/use/remove/save` are aliases sharing `~/.dvm/groups.json`.

---

## CLI cheat sheet

```bash
# Basics
dvm help
dvm version
dvm doctor
dvm init
dvm list                      # installed runtimes (project overrides applied)
dvm current [tool]            # effective version (global or project)
dvm env --shell powershell    # PATH snippet (bash / zsh / powershell)

# Install / update / remove
dvm search [tool] [query]     # e.g. dvm search jdk 21, dvm search node >=20
dvm search -i                 # interactive pick and install
dvm install jdk@21            # prefix resolves to highest match
dvm update [tool[@ver]]       # upgrade (check with --check, repair with --force)
dvm use jdk@21                # activate
dvm uninstall jdk@17
dvm prune [--all|-a] [--keep N] [--force|-f] [tool[@ver]]

# Download sources (all 11 tools; JDK uses "dvm jdk ...")
dvm <tool> mirror list
dvm <tool> download <official|mirror-name|full-URL>
dvm <tool> mirror add <name> <url>
dvm <tool> mirror remove <name>
dvm <tool> api <url>
# Examples:
dvm jdk download tuna
dvm maven download huaweicloud
dvm node download aliyun
dvm uv download official

# Shims and cleanup
dvm shim list
dvm shim remove <tool>
dvm clean cache|shims|binmap|all [--force]

# Self-update
dvm self-update [--check|-c] [--force|-f] [--url <manifest>]

# Providers / legacy registry
dvm provider list [-f]
dvm provider add <path|url>
dvm provider remove <path|url>
dvm registry set|get|list
```

### Checking real versions through shims

```bash
dvm list                 # DVM view
dvm current jdk
dvm shim list            # generated shims
java -version            # real executables routed by ~/.dvm/shims
mvn -v
go version
node -v                  # npm -v
python --version
php -v
pnpm -v
yarn -v
```

If these show old system versions, make sure `~/.dvm/shims` is first in PATH (`dvm env --shell powershell`; on Windows check `where java`). If a version is active but the directory is missing, run `dvm ui` once or `dvm use <tool>@<version>` to rebuild shims.

---

## Self-update and release integrity

- Releases include `dist/SHA256SUMS.txt` (zip checksums) and `dist/latest.json` (version, commit, build time, zip URL, sha256) for `dvm self-update`.
- `dvm self-update` downloads the manifest, verifies SHA256, atomically replaces `dvm.exe` (keeps `dvm.exe.old` for rollback; restores on failure), and relinks shims. Use `--check` to check only and `--force` to reinstall the same build.
- The default manifest is `https://gitee.com/zhoushouyi/dvm/raw/master/dist/latest.json`; override `registry.self_update_url` in `~/.dvm/config.toml` if you mirror releases.

---

## Design and development

- **Principles**: simple code, dependency injection, interface-first core services, tests required for new features.
- **Project layout**: `cmd/dvm` (entrypoint), `internal/app` (shared service layer for CLI and web UI), `internal/ui` (embedded single-page console), `internal/cli`, `internal/group`, `internal/shim`, `registry/` (YAML providers), `dist/` (Windows package).
- **Build**:

```bash
go build -o dvm ./cmd/dvm
```

- **Verify** (PowerShell):

```powershell
.\verify.ps1                # go vet + hardcoded-URL audit + go test ./...
.\build.ps1 -Smoke -E2E     # build and run offline smoke / fake-registry E2E
```

- **Commit convention**: `type: description` (`feat`, `fix`, `refactor`, `test`, `docs`, `chore`).

---

## Repository sync (Gitee → GitHub)

Gitee is the source of truth and GitHub is the mirror. `.github/workflows/sync-from-gitee.yml` runs every 30 minutes, fetches Gitee `master` and all tags, and fast-forward pushes to the GitHub default branch. You can also trigger it manually from the GitHub Actions tab (**Run workflow**). If the GitHub branch has commits that are not on Gitee, the job stops with an error instead of force-overwriting.

## Platform status

- **Windows 10/11**: fully supported and verified (installer, shims, PATH management, hardlinked shims).
- **Linux / macOS**: design targets; the shim layer is currently verified mainly on Windows, so cross-platform claims need CI validation before official support. Older releases are not recommended on Linux/macOS yet.

---

## Roadmap / known limitations

- The web console and CLI output are Chinese-only at the moment; an English UI option and other localizations are planned.
- Maven historical versions from mirrors without `.sha512` files skip checksum verification with a warning.
- `php` prebuilt binaries are Windows-only; `pip` is a wheel without a standalone executable.

---

## License

Apache-2.0 — see [LICENSE](LICENSE).

More documentation: [CHANGELOG.md](CHANGELOG.md) · [COMMANDS.md](artifacts/COMMANDS.md) · [简体中文 README](README.md)
