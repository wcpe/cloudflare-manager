package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// 子命令分发的测试。
//
// 关注点是「路由正确」而不是「每个命令的具体输出」：
// 后者的逻辑在 internal/mcp 与 internal/accounts 里已有完整覆盖，
// 这里再测一遍只会得到重复的脆弱断言。
//
// 因此测试用 CF_DB_PATH 指向临时库，只验证：
//   - 哪个命令走到哪条分支（用退出码与可辨识输出判定）；
//   - 未知命令退出码非 0、help 退出码为 0；
//   - 用法错误不会误启 HTTP 服务。

// testEnv 准备一个临时数据目录与空数据库，返回 cleanup。
//
// 用环境变量注入而非改全局变量：这正是实际运行时的注入方式，
// 测试顺带验证了配置读取链路。
func testEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cloudflare.db")

	t.Setenv("CF_DB_PATH", dbPath)
	t.Setenv("CF_DATA_DIR", dir)
	t.Setenv("CF_USERS_FILE", filepath.Join(dir, "users.json"))
	// 关掉旧账户文件自动迁移：否则测试会去读真实用户目录
	t.Setenv("CF_ACCOUNTS_FILE", filepath.Join(dir, "accounts.json"))

	return dbPath
}

// runCLI 执行一次分发，返回退出码与 stdout / stderr 内容。
//
// 用内存缓冲而不是临时文件：run 接受 io.Reader / io.Writer，
// 断言不再需要落盘再读回，测试也更快更干净。
func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return runCLIWithStdin(t, "", args...)
}

// runCLIWithStdin 与 runCLI 相同，但可以指定 stdin 内容（供 mcp 模式使用）。
func runCLIWithStdin(t *testing.T, input string, args ...string) (code int, stdout, stderr string) {
	t.Helper()

	var outBuf, errBuf bytes.Buffer
	code = run(args, strings.NewReader(input), &outBuf, &errBuf)
	return code, outBuf.String(), errBuf.String()
}

// ─── 版本与帮助 ─────────────────────────────────────────

func TestRunVersion(t *testing.T) {
	testEnv(t)
	for _, arg := range []string{"version", "--version", "-v"} {
		code, stdout, _ := runCLI(t, arg)
		if code != 0 {
			t.Errorf("%s 的退出码应为 0，实际 %d", arg, code)
		}
		if strings.TrimSpace(stdout) != version {
			t.Errorf("%s 应打印版本 %q，实际 %q", arg, version, strings.TrimSpace(stdout))
		}
	}
}

func TestRunHelp(t *testing.T) {
	testEnv(t)
	for _, arg := range []string{"help", "--help", "-h"} {
		code, stdout, _ := runCLI(t, arg)
		if code != 0 {
			t.Errorf("%s 的退出码应为 0，实际 %d", arg, code)
		}
		// 帮助必须列出全部子命令，否则用户无从发现它们
		for _, want := range []string{"serve", "start", "stop", "status", "mcp", "accounts", "tunnels", "abuse", "version"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("%s 的输出缺少子命令 %q", arg, want)
			}
		}
	}
}

// 未知命令必须是用法错误：既非 0，也不能落回 serve 去监听端口
func TestRunUnknownCommand(t *testing.T) {
	testEnv(t)
	code, stdout, stderr := runCLI(t, "definitely-not-a-command")
	if code == 0 {
		t.Fatal("未知命令的退出码不应为 0")
	}
	if code != 2 {
		t.Errorf("未知命令应返回用法错误码 2，实际 %d", code)
	}
	if !strings.Contains(stderr, "未知命令") {
		t.Errorf("stderr 应说明未知命令：%s", stderr)
	}
	// 用法说明写 stderr，stdout 保持干净（可管道）
	if !strings.Contains(stderr, "用法") {
		t.Errorf("stderr 应带用法说明：%s", stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("未知命令不应往 stdout 写东西：%q", stdout)
	}
}

// ─── accounts ──────────────────────────────────────────

// 空库应给出说明而不是报错
func TestRunAccountsEmptyDatabase(t *testing.T) {
	testEnv(t)
	code, stdout, stderr := runCLI(t, "accounts")
	if code != 0 {
		t.Fatalf("空库的退出码应为 0，实际 %d（stderr：%s）", code, stderr)
	}
	if !strings.Contains(stdout, "没有任何账户") {
		t.Errorf("应说明库为空：%s", stdout)
	}
}

// 用法错误：tunnels 只接受一个位置参数
func TestRunTunnelsTooManyArgs(t *testing.T) {
	testEnv(t)
	code, stdout, stderr := runCLI(t, "tunnels", "账户A", "账户B")
	if code != 2 {
		t.Errorf("多余参数应返回用法错误码 2，实际 %d", code)
	}
	if !strings.Contains(stderr, "用法") {
		t.Errorf("stderr 应给出用法：%s", stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("用法错误不应往 stdout 写数据：%q", stdout)
	}
}

// abuse 同上：参数个数校验与 tunnels 共用同一外壳
func TestRunAbuseTooManyArgs(t *testing.T) {
	testEnv(t)
	code, _, stderr := runCLI(t, "abuse", "A", "B")
	if code != 2 {
		t.Errorf("多余参数应返回用法错误码 2，实际 %d（stderr：%s）", code, stderr)
	}
}

// 不接受位置参数的子命令必须拒绝多余参数，而不是静默忽略。
//
// 静默忽略最典型的危害：`serve --port 9000` 按默认端口启动，
// 用户以为换端口了，排查半天。
//
// 参数校验分两类：服务类命令接受 --port/--bind，非法值由它们自己的
// 解析器报「未知选项」；其余命令完全不带参数，报「不接受额外参数」。
// 两类都必须以退出码 2 拒绝，且 stdout 保持干净。
func TestRunRejectsExtraArgs(t *testing.T) {
	cases := []struct {
		command string
		wantMsg string
	}{
		// 服务类命令：有自己的选项解析器，报未知选项
		{"serve", "未知选项"},
		{"start", "未知选项"},
		{"stop", "未知选项"},
		{"status", "未知选项"},
		// 完全不接受参数的命令
		{"mcp", "不接受额外参数"},
		{"stdio", "不接受额外参数"},
		{"accounts", "不接受额外参数"},
		{"version", "不接受额外参数"},
		{"help", "不接受额外参数"},
		{"--version", "不接受额外参数"},
		{"-h", "不接受额外参数"},
	}

	for _, c := range cases {
		t.Run(c.command, func(t *testing.T) {
			testEnv(t)
			code, stdout, stderr := runCLI(t, c.command, "unexpected")

			if code != 2 {
				t.Fatalf("%s 带多余参数应返回用法错误码 2，实际 %d", c.command, code)
			}
			if !strings.Contains(stderr, c.wantMsg) {
				t.Errorf("%s 的 stderr 应包含 %q：%s", c.command, c.wantMsg, stderr)
			}
			// 用法说明写 stderr，stdout 保持干净
			if strings.TrimSpace(stdout) != "" {
				t.Errorf("%s 用法错误时不应往 stdout 写东西：%q", c.command, stdout)
			}
		})
	}
}

// 无参数不再等价 serve：但仍不接受位置参数，多余参数必须被拒绝。
//
// 空命令走的是 help 分支，与未知命令一样属于「不需要位置参数」的情形；
// 若不拒绝，`cfm some-account` 会静默打印帮助，让人以为查询执行了。
func TestRunEmptyCommandRejectsExtraArgs(t *testing.T) {
	testEnv(t)
	code, _, stderr := runCLI(t, "unexpected")
	if code != 2 {
		t.Fatalf("多余参数应返回用法错误码 2，实际 %d", code)
	}
	if !strings.Contains(stderr, "不接受额外参数") {
		t.Errorf("应说明不接受额外参数：%s", stderr)
	}
}

// tunnels / abuse 接受一个可选的位置参数
func TestRunPositionalArgsAccepted(t *testing.T) {
	testEnv(t)
	for _, command := range []string{"tunnels", "abuse"} {
		code, _, stderr := runCLI(t, command, "某个账户")
		// 空库里没有账户，工具级错误返回 1——关键是「没有因为参数个数被拒」
		if code == 2 {
			t.Errorf("%s 应接受一个位置参数，实际被当成用法错误：%s", command, stderr)
		}
		if strings.Contains(stderr, "不接受额外参数") {
			t.Errorf("%s 不应报告多余参数：%s", command, stderr)
		}
	}
}

// ─── serve / mcp 的分支选择 ──────────────────────────────

// serve 会阻塞监听端口，不适合在测试里真跑起来。
// 这里只验证「它确实走到了 serve 分支」：用一个必然失败的监听地址，
// 让 serve 立刻返回错误，从而证明路由正确且退出码为 1。
func TestRunServeBranchSelected(t *testing.T) {
	testEnv(t)
	// 0.0.0.0:0 会让系统分配端口，无法保证失败；
	// 用一个非法地址让 ListenAndServe 立即报错。
	t.Setenv("CF_WEB_ADDR", "256.256.256.256:99999")

	code, _, stderr := runCLI(t, "serve")
	if code != 1 {
		t.Fatalf("监听失败的 serve 应返回 1，实际 %d（stderr：%s）", code, stderr)
	}
	if !strings.Contains(stderr, "服务启动失败") {
		t.Errorf("stderr 应包含启动失败日志：%s", stderr)
	}
}

// 无参数时显示帮助并以 0 退出，绝不隐式启动服务。
//
// 这里刻意不设 CF_WEB_ADDR：旧行为（无参即 serve）一旦回潮，
// 会真的尝试监听默认端口并阻塞，测试就会超时——比断言退出码更难掩饰。
func TestRunDefaultShowsHelp(t *testing.T) {
	testEnv(t)

	code, stdout, stderr := runCLI(t)
	if code != 0 {
		t.Fatalf("无参数应返回 0，实际 %d（stderr：%s）", code, stderr)
	}
	// 帮助必须列出全部子命令，否则用户无从发现它们
	for _, want := range []string{"serve", "start", "stop", "status", "mcp", "accounts", "tunnels", "abuse", "version"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("无参数输出缺少子命令 %q：%s", want, stdout)
		}
	}
	// 未进入 serve，因此不应出现任何启动日志
	if strings.Contains(stderr, "服务已启动") || strings.Contains(stderr, "服务启动失败") {
		t.Errorf("无参数不应启动服务：%s", stderr)
	}
}

// 无参输出与 help 输出必须完全一致：两处同源，避免文案漂移。
func TestRunDefaultMatchesHelpOutput(t *testing.T) {
	testEnv(t)

	_, defaultOut, _ := runCLI(t)
	_, helpOut, _ := runCLI(t, "help")
	if defaultOut != helpOut {
		t.Errorf("无参数输出与 help 不一致\n无参：%q\nhelp：%q", defaultOut, helpOut)
	}
}

// mcp 分支：喂一条 ping 后 stdin 关闭，应当干净退出且 stdout 只有协议消息
func TestRunMCPBranchSelected(t *testing.T) {
	testEnv(t)

	code, stdout, stderr := runCLIWithStdin(t,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n", "mcp")
	if code != 0 {
		t.Fatalf("mcp 模式应正常退出，实际 %d（stderr：%s）", code, stderr)
	}

	lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout 应只有 1 行协议响应，实际 %d 行：%q", len(lines), stdout)
	}
	if !strings.Contains(lines[0], `"jsonrpc":"2.0"`) || !strings.Contains(lines[0], `"id":1`) {
		t.Errorf("响应不是 JSON-RPC：%s", lines[0])
	}

	// 日志必须在 stderr，绝不能混进 stdout
	if strings.Contains(stdout, "level=") || strings.Contains(stdout, "MCP stdio 模式已启动") {
		t.Errorf("stdout 被日志污染：%s", stdout)
	}
	if !strings.Contains(stderr, "MCP stdio 模式已启动") {
		t.Errorf("启动日志应写 stderr：%s", stderr)
	}
}

// stdio 别名应与 mcp 行为一致
func TestRunStdioAlias(t *testing.T) {
	testEnv(t)

	code, stdout, stderr := runCLIWithStdin(t,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n", "stdio")
	if code != 0 {
		t.Fatalf("stdio 别名应正常退出，实际 %d（stderr：%s）", code, stderr)
	}
	if !strings.Contains(stdout, `"id":1`) {
		t.Errorf("stdio 别名输出不符：%s", stdout)
	}
}

// ─── 输出辅助 ───────────────────────────────────────────

func TestPrintVersionAndUsage(t *testing.T) {
	var b strings.Builder
	printVersion(&b)
	if !strings.Contains(b.String(), version) {
		t.Errorf("版本输出不符：%s", b.String())
	}

	b.Reset()
	printUsage(&b)
	if !strings.Contains(b.String(), "CF_DB_PATH") {
		t.Errorf("用法应列出关键环境变量：%s", b.String())
	}
}
