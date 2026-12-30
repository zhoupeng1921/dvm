// Package updater 实现 DVM 的自更新（dvm self-update）：
// 拉取发布清单 JSON → 下载 zip → SHA256 校验 → 提取 dvm.exe → 原子替换当前二进制。
//
// 清单地址与下载地址均来自配置 / 清单内容，本包不硬编码任何地址（AI_RULES 规则 8）。
package updater

import (
	"archive/zip"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"gitee.com/zhoushouyi/dvm/internal/downloader"
)

// Manifest 是发布清单（dist/latest.json）的数据模型，由 package.ps1 生成。
type Manifest struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"buildTime"`
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
}

// Validate 校验清单必填字段：url 与 64 位十六进制 sha256 必须存在。
func (m *Manifest) Validate() error {
	if strings.TrimSpace(m.URL) == "" {
		return fmt.Errorf("更新清单缺少 url")
	}
	sum := strings.TrimSpace(m.SHA256)
	if len(sum) != 64 {
		return fmt.Errorf("更新清单 sha256 非法（长度 %d，应为 64 位十六进制）", len(sum))
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return fmt.Errorf("更新清单 sha256 非法: %w", err)
	}
	if strings.TrimSpace(m.Version) == "" && strings.TrimSpace(m.Commit) == "" {
		return fmt.Errorf("更新清单缺少 version / commit")
	}
	return nil
}

// maxManifestBytes 限制清单体积，避免异常响应占用内存。
const maxManifestBytes = 64 << 10

// FetchManifest 拉取并解析发布清单。
func FetchManifest(ctx context.Context, client downloader.HTTPClient, url string) (*Manifest, error) {
	resp, err := client.Get(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("拉取更新清单失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("拉取更新清单失败: HTTP %d（%s）", resp.StatusCode, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取更新清单失败: %w", err)
	}
	if len(data) > maxManifestBytes {
		return nil, fmt.Errorf("更新清单过大（超过 %d 字节）", maxManifestBytes)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("解析更新清单失败: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	m.Version = strings.TrimSpace(m.Version)
	m.Commit = strings.TrimSpace(m.Commit)
	m.BuildTime = strings.TrimSpace(m.BuildTime)
	m.URL = strings.TrimSpace(m.URL)
	m.SHA256 = strings.ToLower(strings.TrimSpace(m.SHA256))
	return &m, nil
}

// CompareVersions 按数值比较两个版本号（忽略前缀 v），返回 -1 / 0 / 1。
// 支持 "v0.2.0"、"0.2.0"、"0.2.0-rc1" 形式：核心段按整数比较，剩余段（预发布标识）
// 缺失视为更大（正式版 > 预发布版）。
func CompareVersions(a, b string) int {
	ac, ap := splitVersion(a)
	bc, bp := splitVersion(b)
	n := len(ac)
	if len(bc) > n {
		n = len(bc)
	}
	for i := 0; i < n; i++ {
		var av, bv int
		if i < len(ac) {
			av = atoiSafe(ac[i])
		}
		if i < len(bc) {
			bv = atoiSafe(bc[i])
		}
		if av != bv {
			if av < bv {
				return -1
			}
			return 1
		}
	}
	if ap == bp {
		return 0
	}
	if ap == "" {
		return 1
	}
	if bp == "" {
		return -1
	}
	if ap < bp {
		return -1
	}
	return 1
}

func splitVersion(v string) ([]string, string) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	core := v
	pre := ""
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		core = v[:i]
		pre = v[i+1:]
	}
	return strings.Split(core, "."), pre
}

func atoiSafe(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

// UpdateNeeded 判断清单是否比当前运行版本更新。
// 规则：
//   - force 为 true 时总是更新；
//   - 清单 commit 与当前 commit 相同（同一构建）→ 不更新；
//   - 版本号更高 → 更新；版本号更低 → 不更新；
//   - 版本号相同但清单 commit 非空 → 视为同版本的新构建，更新。
func UpdateNeeded(m *Manifest, currentVersion, currentCommit string, force bool) bool {
	if force {
		return true
	}
	mc := strings.TrimSpace(m.Commit)
	cc := strings.TrimSpace(currentCommit)
	if mc != "" && cc != "" && strings.EqualFold(mc, cc) {
		return false
	}
	cmp := CompareVersions(m.Version, currentVersion)
	if cmp > 0 {
		return true
	}
	if cmp < 0 {
		return false
	}
	return mc != ""
}

// exeBaseName 返回当前平台的 dvm 可执行文件名。
func exeBaseName() string {
	if runtime.GOOS == "windows" {
		return "dvm.exe"
	}
	return "dvm"
}

// ExtractExeFromZip 从更新 zip 中提取 dvm 可执行文件到 dest。
// 兼容 zip 内路径（根目录或子目录中的 dvm.exe 均可）。
func ExtractExeFromZip(zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开更新包失败: %w", err)
	}
	defer zr.Close()
	want := exeBaseName()
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !strings.EqualFold(filepath.Base(f.Name), want) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("读取更新包内 %s 失败: %w", want, err)
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
		if err != nil {
			rc.Close()
			return fmt.Errorf("创建临时可执行文件失败: %w", err)
		}
		_, cerr := io.Copy(out, rc)
		clerr := out.Close()
		rc.Close()
		if cerr != nil || clerr != nil {
			_ = os.Remove(dest)
			if cerr != nil {
				return fmt.Errorf("写出临时可执行文件失败: %w", cerr)
			}
			return fmt.Errorf("关闭临时可执行文件失败: %w", clerr)
		}
		return nil
	}
	return fmt.Errorf("更新包中未找到 %s", want)
}

// renameFile 包装 os.Rename，便于测试注入失败以验证回滚逻辑。
var renameFile = os.Rename

// ReplaceExe 用 newExe 原子替换 target（当前正在运行的 dvm 可执行文件）。
//
// Windows 上运行中的 exe 不能被删除/覆盖，但可以被重命名，因此流程为：
//  1. target → backup（target+".old"；若 .old 仍被上次的旧进程占用则改用带时间戳的备份名）
//  2. newExe → target
//  3. 任一步失败都回滚（backup → target），保证原文件仍可用
//
// 成功后 backup 保留在磁盘上供手工回退，下次 self-update 会自动清理。
func ReplaceExe(newExe, target string) (backup string, err error) {
	if _, serr := os.Stat(target); serr != nil {
		return "", fmt.Errorf("当前可执行文件不存在: %w", serr)
	}
	backup = target + ".old"
	if _, serr := os.Stat(backup); serr == nil {
		if rerr := os.Remove(backup); rerr != nil {
			backup = target + ".old." + time.Now().Format("20060102150405")
		}
	}
	if err := renameFile(target, backup); err != nil {
		return "", fmt.Errorf("备份当前版本失败: %w", err)
	}
	if err := renameFile(newExe, target); err != nil {
		if rbErr := renameFile(backup, target); rbErr != nil {
			return "", fmt.Errorf("替换 dvm.exe 失败且回滚失败（备份保留在 %s）: %w", backup, err)
		}
		return "", fmt.Errorf("替换 dvm.exe 失败（已回滚）: %w", err)
	}
	return backup, nil
}

// Options 是 Run 的输入参数。除 ManifestURL 外均可省略（使用默认实现）。
type Options struct {
	ManifestURL    string
	CurrentVersion string
	CurrentCommit  string
	CheckOnly      bool
	Force          bool
	Client         downloader.HTTPClient
	ExecPath       func() (string, error)
	Relink         func() (int, error)
	Out            io.Writer
	// WorkDir 为更新包临时下载目录（为空时用系统临时目录）。
	WorkDir string
}

// Result 描述一次自更新的结果。
type Result struct {
	Manifest      Manifest
	NeedsUpdate   bool
	Updated       bool
	TargetPath    string
	BackupPath    string
	ShimsRelinked int
}

// Run 执行自更新：拉取清单 → 判断 → 下载校验 → 提取 → 原子替换 → 重链 shim。
func Run(ctx context.Context, opts Options) (*Result, error) {
	if strings.TrimSpace(opts.ManifestURL) == "" {
		return nil, fmt.Errorf("更新清单地址为空，请配置 registry.self_update_url 或使用 --url")
	}
	if opts.Client == nil {
		opts.Client = downloader.NewHTTPClient()
	}
	if opts.ExecPath == nil {
		opts.ExecPath = os.Executable
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	m, err := FetchManifest(ctx, opts.Client, opts.ManifestURL)
	if err != nil {
		return nil, err
	}
	res := &Result{Manifest: *m}

	fmt.Fprintf(out, "Current : %s\n", describeVersion(opts.CurrentVersion, opts.CurrentCommit, ""))
	fmt.Fprintf(out, "Latest  : %s\n", describeVersion(m.Version, m.Commit, m.BuildTime))

	res.NeedsUpdate = UpdateNeeded(m, opts.CurrentVersion, opts.CurrentCommit, opts.Force)
	if !res.NeedsUpdate {
		fmt.Fprintln(out, "Already up to date.")
		return res, nil
	}
	if opts.CheckOnly {
		fmt.Fprintln(out, "Update available (run `dvm self-update` to install).")
		return res, nil
	}

	target, err := opts.ExecPath()
	if err != nil {
		return nil, fmt.Errorf("定位当前 dvm 可执行文件失败: %w", err)
	}
	res.TargetPath = target

	tmpDir, err := os.MkdirTemp(opts.WorkDir, "dvm-selfupdate-")
	if err != nil {
		return nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	zipPath := filepath.Join(tmpDir, "update.zip")
	fmt.Fprintf(out, "Downloading %s ...\n", m.URL)
	dl := downloader.NewDownloader(opts.Client)
	if err := dl.Download(ctx, m.URL, m.SHA256, "sha256", zipPath, nil); err != nil {
		return nil, fmt.Errorf("下载更新包失败: %w", err)
	}
	fmt.Fprintf(out, "SHA256 verified: %s\n", m.SHA256)

	// 新可执行文件先落到 target 同目录，保证替换时是同卷 rename（原子）。
	newExe := filepath.Join(filepath.Dir(target), fmt.Sprintf(".dvm-new-%d%s", time.Now().UnixNano(), filepath.Ext(target)))
	if err := ExtractExeFromZip(zipPath, newExe); err != nil {
		_ = os.Remove(newExe)
		return nil, err
	}
	backup, err := ReplaceExe(newExe, target)
	if err != nil {
		_ = os.Remove(newExe)
		return nil, err
	}
	res.Updated = true
	res.BackupPath = backup
	fmt.Fprintf(out, "Replaced: %s\n", target)
	fmt.Fprintf(out, "Backup  : %s\n", backup)

	if opts.Relink != nil {
		n, rerr := opts.Relink()
		if rerr != nil {
			fmt.Fprintf(out, "Warning: 重链 shim 失败: %v（可执行 dvm use <tool>@<版本> 重建）\n", rerr)
		} else {
			res.ShimsRelinked = n
			fmt.Fprintf(out, "Relinked %d shim(s) to the new binary.\n", n)
		}
	}
	fmt.Fprintln(out, "Done. 请在【新终端】执行 `dvm version` 确认版本与 commit。")
	return res, nil
}

// describeVersion 格式化版本描述行，如 "v0.2.0 (commit abc1234, built ...)"。
func describeVersion(ver, commit, built string) string {
	s := strings.TrimSpace(ver)
	if s == "" {
		s = "(unknown)"
	}
	var extra []string
	if c := strings.TrimSpace(commit); c != "" {
		extra = append(extra, "commit "+c)
	}
	if b := strings.TrimSpace(built); b != "" {
		extra = append(extra, "built "+b)
	}
	if len(extra) > 0 {
		s += " (" + strings.Join(extra, ", ") + ")"
	}
	return s
}
