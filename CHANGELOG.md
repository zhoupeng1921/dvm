# Changelog

All notable changes to DVM are documented in this file.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses semantic versioning.

## [0.2.0] - 2026-12-31

### Added

- **Local web console (`dvm ui`)**: loopback-only server with one-time token link. Manage installed runtimes, switch versions, remove versions, search and install versions with SSE logs and cancel support, choose download sources, and use the maintenance center (doctor / update / prune / clean with preview before delete).
- **Real version probing**: the console runs `java -version`, `mvn -v`, `go version`, `node -v`, `python --version`, `php -v`, etc. and displays the real output for active versions.
- **Projects (multi-tool version groups)**: save a named set of tool versions (for example `web-app = node@22 + jdk@21 + maven@3.9.8`) in `~/.dvm/groups.json`; create projects tool-by-tool in the console or with `dvm project add`; one-click `切换` / `dvm project use` applies the whole set globally.
- **Per-directory auto switching (`.dvm.toml`)**: `dvm project bind <name> [--dir <path>]` writes `group = "<name>"` to a project folder; the shim walks up from the current directory on every invocation and prefers project versions. Priority per tool: project `[tools]` > referenced `group` > global `state.json`; missing versions warn and fall back; malformed files are ignored safely.
- **Project CLI**: `dvm project add / list / use / bind / unbind / remove / save / init / show` and `dvm group` aliases; `dvm current` and `dvm list` show effective project versions and their source.
- **11 built-in tools clearly listed**: `jdk`, `maven`, `node`, `go`, `python`, `rust`, `php`, `pip`, `uv`, `yarn`, `pnpm`. CLI mirror/download command groups now also cover `maven` and `uv`.
- **Maven mirrors and dynamic versions**: official dlcdn plus Aliyun, Tsinghua TUNA and Huawei Cloud mirrors; version list is discovered dynamically from the selected source (Huawei Cloud keeps historical versions; mirrors without `.sha512` fall back to skip-with-warning).
- **Self-update and integrity**: `dvm self-update [--check|--force|--url]` verifies SHA256, atomically replaces `dvm.exe`, rolls back on failure and relinks shims; release artifacts include `SHA256SUMS.txt` and `latest.json`; `install.bat` verifies the bundled `dvm.exe` SHA256 before installing.
- **Download robustness**: retries on transient network errors / 5xx, cancelable installs, automatic fallback to the official source when a mirror fails.
- **Hardlink shims**: shims on the same volume are hardlinks to `dvm.exe` by default, with legacy copies migrated on next `use` / `install`.
- **English README, CHANGELOG, issue templates and GitHub Actions CI** for the project facade.

### Changed

- Web console visual refresh: full-width glass header, colorful project names, vertical project cards, complete directory paths with wrapping, and clearer `Switch` vs `Bind to folder` wording.
- Chinese README lists the complete supported-tool matrix at the very top; screenshots were refreshed from the current console.
- Maven download-source wrapping no longer blocks unrelated live sources during version queries.

### Fixed

- `install.bat` SHA256 guard sentinel could be overwritten during packaging, causing verification to be skipped.
- Empty project-config banner was displayed even when no `.dvm.toml` existed.
- Version queries could time out after selecting a Maven mirror.

### Documentation

- Added a full tool support table, `.dvm.toml` priority rules, maven/uv CLI examples, refreshed console screenshots and an English README.

## [0.1.x] and earlier

- Initial CLI: multi-tool install / use / uninstall / search / update / prune, shim routing, download mirrors, registry providers and web console foundation.

[0.2.0]: https://github.com/zhoupeng1921/dvm/releases/tag/v0.2.0
