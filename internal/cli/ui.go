package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	goruntime "runtime"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"gitee.com/zhoushouyi/dvm/internal/app"
	"gitee.com/zhoushouyi/dvm/internal/ui"
)

// uiCmd 实现 `dvm ui`：启动本地 Web 界面，用浏览器完成查看/切换/安装。
//
// 该命令只是把 app.Service 的能力通过 localhost HTTP 暴露出来：
// 默认只绑定 127.0.0.1 的随机端口，并生成一次性随机 token 附在启动链接上，
// 页面与 API 都校验 token，避免本机其他网页或局域网主机调用接口。
var uiCmd = &cobra.Command{
	Use:   "ui",
	Short: "启动本地 Web 界面",
	Long: `启动一个只监听本机回环地址的 Web 界面，用浏览器完成：
  - 查看已安装的工具与版本、当前激活版本
  - 一键切换激活版本（支持短前缀）
  - 搜索 registry 中的可用版本并安装（带实时进度）

打开后请使用命令行输出的完整链接（含 token），直接访问根路径会被拒绝。

例如：
  dvm ui                  # 随机端口 + 自动打开浏览器
  dvm ui --no-open        # 不自动打开浏览器，仅打印链接
  dvm ui --addr 127.0.0.1:7878`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		addr, _ := cmd.Flags().GetString("addr")
		noOpen, _ := cmd.Flags().GetBool("no-open")

		token, err := ui.NewToken()
		if err != nil {
			return err
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("监听 %s 失败: %w", addr, err)
		}
		defer ln.Close()

		svc := app.NewDefault()
		out := cmd.OutOrStdout()
		// 启动时自愈：清除 state.json 里指向不存在目录的"幽灵激活"条目
		if fixes, ferr := svc.ReconcileState(); ferr != nil {
			fmt.Fprintf(out, "提示: 检查 state.json 一致性时出错: %v\n", ferr)
		} else {
			for _, fx := range fixes {
				fmt.Fprintf(out, "已自愈: %s\n", fx.Detail)
			}
		}

		srv := ui.NewServer(svc, token)
		httpSrv := &http.Server{Handler: srv.Handler()}

		url := "http://" + ln.Addr().String() + "/?token=" + token
		fmt.Fprintf(out, "DVM UI 已启动: %s\n", url)
		fmt.Fprintln(out, "按 Ctrl+C 退出。")

		if !noOpen {
			_ = openBrowser(url)
		}

		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		go func() {
			<-ctx.Done()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = httpSrv.Shutdown(shutdownCtx)
		}()

		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("UI 服务异常退出: %w", err)
		}
		return nil
	},
}

func init() {
	uiCmd.Flags().String("addr", "127.0.0.1:0", "监听地址（默认 127.0.0.1 + 随机端口）")
	uiCmd.Flags().Bool("no-open", false, "启动后不自动打开浏览器")
	rootCmd.AddCommand(uiCmd)
}

// openBrowser 尝试用系统默认浏览器打开 url。失败不影响服务运行。
func openBrowser(url string) error {
	switch goruntime.GOOS {
	case "windows":
		return exec.Command("cmd", "/c", "start", "", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}
