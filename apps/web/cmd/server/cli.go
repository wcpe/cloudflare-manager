package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
	"github.com/wcpe/cloudflare-manager/internal/cfapi"
	"github.com/wcpe/cloudflare-manager/internal/config"
	"github.com/wcpe/cloudflare-manager/internal/mcp"
)

// CLI 子命令。
//
// 设计取舍：`tunnels` / `abuse` **复用 MCP 工具的实现**，而不是另写一套直连
// cfapi 的代码。理由是同一份数据出现两个入口时，脱敏方式、错误措辞与过滤
// 语义必须一致；分别实现两份是最容易漂移的做法。
// 调用链：CLI → mcp.Server.CallToolText → 与 MCP 客户端完全相同的工具实现。
//
// 例外：`accounts` 直接读 accounts.Store，不走 cf_accounts。
// 这不是疏漏，而是刻意保留的差异——
//   - cf_accounts 的输出面向模型：带"账户数据库"表头、逐行缩进、分组说明，
//     字段取舍也偏向解释性（如"类型=账户级（cfat）"、"account_id=（运行时探测）"）；
//   - CLI 的输出面向终端与管道：单行一条记录、列对齐、便于 grep/awk。
// 两者的**数据内容**仍然一致（同样脱敏、同样不输出完整 token、同样不碰
// 登录凭据），只是**呈现形态**按使用场景分别优化。
//
// 因此改动时请注意：修 cf_accounts 的字段语义，accounts 子命令要跟着看；
// 但调整其中一处的排版不必同步另一处。
//
// 所以不要把上面这条"复用工具实现"的规则机械套到 accounts 上，
// 也不要以为改了 runAccounts 就等于改了 cf_accounts。

// openCLIStore 按配置打开数据库，失败时把可操作的指引打到 stderr。
func openCLIStore(stderr io.Writer) (*accounts.Store, config.Config, bool) {
	cfg := config.Load()
	store, err := accounts.Open(cfg.DBPath)
	if err != nil {
		fmt.Fprintf(stderr, "打开账户数据库失败：%v\n（数据库路径：%s，可用 CF_DB_PATH / CF_DATA_DIR 覆盖）\n",
			err, cfg.DBPath)
		return nil, cfg, false
	}
	return store, cfg, true
}

// runAccounts 列出账户。
//
// 直接读 accounts 包而不是走 MCP 工具：cf_accounts 的输出是给模型看的
// 长文本（含"账户数据库"表头、逐行缩进），CLI 需要的是紧凑的表格。
func runAccounts(stdout, stderr io.Writer) int {
	store, cfg, ok := openCLIStore(stderr)
	if !ok {
		return 1
	}
	defer func() { _ = store.Close() }()

	list, err := store.Load()
	if err != nil {
		fmt.Fprintf(stderr, "读取账户列表失败：%v\n", err)
		return 1
	}
	if len(list) == 0 {
		fmt.Fprintf(stdout, "账户数据库中没有任何账户。\n数据库：%s\n", cfg.DBPath)
		return 0
	}

	// 三列对齐：名称、account_id、token、备注。
	// 用 TabWriter 而不是手算宽度——账户名长短差异大，手算很容易错位。
	tw := newTabWriter(stdout)
	fmt.Fprintln(tw, "名称\tACCOUNT_ID\tTOKEN\t备注")
	for _, a := range list {
		id := a.AccountID
		if id == "" {
			id = "（运行时探测）"
		}
		note := a.Remark
		if note == "" {
			note = a.Note
		}
		if note == "" {
			note = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Name, id, accounts.MaskToken(a.Token), note)
	}
	flushTabWriter(tw)
	return 0
}

// runTunnels 列出 Tunnel。account 参数可选：只有一个账户时可省略。
func runTunnels(args []string, stdout, stderr io.Writer) int {
	return runMCPBackedCLI("cf_tunnels", "tunnels", args, stdout, stderr)
}

// runAbuse 列出滥用举报摘要。account 参数可选。
func runAbuse(args []string, stdout, stderr io.Writer) int {
	return runMCPBackedCLI("cf_abuse_reports", "abuse", args, stdout, stderr)
}

// runMCPBackedCLI 是「借 MCP 工具实现 + 打到 stdout」的共用外壳。
//
// 参数形态：`[account] [--save]`。
//   - account 是可选位置参数，至多一个；多于一个直接报用法错误，
//     而不是默默忽略——静默忽略会让人以为过滤生效了。
//   - --save 是可选标志：实时查询后把该账户的最新快照写入数据库，
//     让 cf_mgr_* / cf_find_account 这些读快照的工具在不跑 serve 巡检时也有数据。
func runMCPBackedCLI(tool, name string, args []string, stdout, stderr io.Writer) int {
	positional, save, opts, parseErr := parseCLIFlags(args)
	usage := fmt.Sprintf("用法：cloudflare-manager %s [account] [--save] %s\n", name, serviceOptsUsage)
	if parseErr != nil {
		fmt.Fprintf(stderr, "%v\n%s", parseErr, usage)
		return 2
	}
	if len(positional) > 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	store, cfg, ok := openCLIStore(stderr)
	if !ok {
		return 1
	}
	defer func() { _ = store.Close() }()

	// 应用 --port/--bind：让查询命令能对准非默认端口上的常驻服务。
	// 不应用的话，用户在 `cfm start --port 9000` 之后执行 `cfm tunnels`
	// 会一直探测默认端口，误以为服务没在跑。
	cfg = applyServiceOptions(cfg, opts)

	params := map[string]any{}
	if len(positional) == 1 {
		params["account"] = positional[0]
	}

	// 复用本机常驻服务（若可用）。
	//
	// 只在纯查询时尝试：--save 要写快照库，而写库逻辑在 serve 里没有对应
	// 的 MCP 工具（cf_mgr_* 全是读快照的），为它单开一条写通路得不偿失。
	// 何况 --save 本身就是「打 API + 落库」的重活，绕经服务只会多一次序列化。
	if !save {
		if text, isErr, used := tryLocalReuse(cfg, tool, params, stderr); used {
			if isErr {
				fmt.Fprintln(stderr, text)
				return 1
			}
			fmt.Fprintln(stdout, strings.TrimRight(text, "\n"))
			return 0
		}
	}

	cfClient := cfapi.New()
	// CLI 目前只用于只读查询，但仍按配置传入只读标记：
	// 将来若把这些子命令扩展到写操作，守卫已经就位，不必再改构造点。
	server := mcp.NewWithOptions(store, cfClient, version, mcp.Options{ReadOnly: cfg.ReadOnly})
	ctx := context.Background()
	text, isErr := server.CallToolText(ctx, tool, params)

	// 工具级错误写 stderr 并返回 1：它不是「查询成功但结果为空」，
	// 脚本需要能区分这两种情况。
	if isErr {
		fmt.Fprintln(stderr, text)
		return 1
	}

	fmt.Fprintln(stdout, strings.TrimRight(text, "\n"))

	// --save：查询成功后把该账户的快照落库。
	//
	// 写库失败不改变退出码——主行为（实时查询）已经成功，
	// 快照写失败是附加动作的问题，不该让脚本误判「查询失败了」。
	// 因此这里只往 stderr 打警告。
	if save {
		acc, err := resolveCLIAccount(store, positional)
		if err != nil {
			fmt.Fprintf(stderr, "写入快照失败：%v\n", err)
		} else if at, err := saveAccountSnapshot(ctx, store, cfClient, acc); err != nil {
			fmt.Fprintf(stderr, "写入快照失败（%s）：%v\n", acc.Name, err)
		} else {
			fmt.Fprintf(stderr, "已写入快照：%s（%s）\n", acc.Name, at)
		}
	}

	return 0
}

// tryLocalReuse 尝试经本机常驻服务执行工具调用。
//
// 返回值 used 表示「是否成功地把活交给了本机服务」。为 false 时调用方
// 必须回退到进程内直连——这是本函数的契约：**任何异常都不算致命**。
//
// 三种情况视为「不可用」，一律安静回退：
//   - 用户显式关闭了复用（CF_NO_AUTOSPAWN）；
//   - 本机令牌拿不到（数据目录不可写等）；
//   - 探测失败或调用失败。
//
// 但「调用成功而工具报错」（isErr）属于**业务结果**，必须原样返回给调用方，
// 不能因为「服务端说账户不存在」就回退直连再试一次——那只会把同一条错误
// 变成两次网络往返，还让用户看到两条重复的错误。
//
// **本函数绝不启动新进程**。曾经这里会在探测失败时自动拉起一个 serve，
// 但那引入了无法接受的副作用：拉起用的是 os.Executable()，在测试宿主里
// 它就是测试二进制本身，而 Go 测试进程会忽略未知位置参数并继续跑全部用例，
// 于是每个副本又去拉起下一个副本——递归自我复制，每次还附带一个控制台窗口。
// 复用「已经在跑的服务」没有这个风险，收益也依然成立（省掉重复加载与查询）。
func tryLocalReuse(cfg config.Config, tool string, params map[string]any, stderr io.Writer) (text string, isErr bool, used bool) {
	if cfg.NoAutoSpawn {
		// 用户明确要求不要复用，直接跳过。这是配置使然，不必提示。
		return "", false, false
	}

	token := cfg.LocalToken
	if token == "" {
		// 未通过环境变量提供时，从数据目录读取（与 serve 生成的位置一致）。
		var err error
		token, err = config.LoadOrCreateLocalToken(cfg.DataDir)
		if err != nil || token == "" {
			return "", false, false
		}
	}

	ctx := context.Background()

	// 没有服务在跑就安静回退直连。不拉起、不提示：
	// 「服务没开」是完全正常的状态，每次命令都打一条提示只会变成噪音。
	if !probeLocal(ctx, cfg.LocalAddr) {
		return "", false, false
	}

	out, isErr, err := callLocalTool(ctx, cfg.LocalAddr, token, tool, params)
	if err != nil {
		fmt.Fprintf(stderr, "提示：本机服务不可用（%v），本次直接查询。\n", err)
		return "", false, false
	}
	return out, isErr, true
}

// parseCLIFlags 把参数分离成位置参数、--save 标志与监听覆盖项。
//
// 为什么要接受 --port/--bind：查询命令要复用本机常驻服务，
// 而服务可能被用户起在非默认端口上（`cfm start --port 9000`）。
// 若这里不接受这两个选项，用户就没办法让 `cfm tunnels` 对准那个实例，
// 只能一直被当作「服务没在跑」而走直连。
//
// 未知的 -- 前缀参数一律按用法错误拒绝，避免「以为加了 --save 实际拼错了」
// 这种静默失效。
func parseCLIFlags(args []string) (positional []string, save bool, opts serviceOptions, err error) {
	// 一次遍历同时完成三件事：挑出服务选项、识别 --save、收集位置参数。
	// 服务选项的取值合法性统一交给 parseServiceOptions 校验，
	// 避免这里再写一遍端口范围判断。
	serviceArgs := make([]string, 0, 4)

	for i := 0; i < len(args); i++ {
		a := args[i]
		name, _, hasInline := strings.Cut(a, "=")

		switch name {
		case "--port", "-p", "--bind", "-b":
			serviceArgs = append(serviceArgs, a)
			// 非 --key=value 形式时，下一个 token 是它的取值
			if !hasInline && i+1 < len(args) {
				i++
				serviceArgs = append(serviceArgs, args[i])
			}
		case "--save":
			save = true
		default:
			if strings.HasPrefix(a, "--") {
				return nil, false, serviceOptions{}, fmt.Errorf("未知选项：%s", a)
			}
			positional = append(positional, a)
		}
	}

	if opts, err = parseServiceOptions(serviceArgs); err != nil {
		return nil, false, serviceOptions{}, err
	}
	return positional, save, opts, nil
}

// resolveCLIAccount 按位置参数解析账户，供 --save 定位要写哪个账户。
//
// 与 MCP 的 requireAccount 同一套规则：空选择器在单账户时取唯一账户，
// 多账户时必须显式指定。这里不复用 requireAccount 是因为它长在
// mcp.Server 上、且错误措辞面向模型；CLI 只需要一个 accounts.Account。
func resolveCLIAccount(store *accounts.Store, positional []string) (accounts.Account, error) {
	list, err := store.Load()
	if err != nil {
		return accounts.Account{}, err
	}
	if len(list) == 0 {
		return accounts.Account{}, fmt.Errorf("未配置任何账户")
	}

	selector := ""
	if len(positional) == 1 {
		selector = strings.TrimSpace(positional[0])
	}

	if selector == "" {
		if len(list) == 1 {
			return list[0], nil
		}
		return accounts.Account{}, fmt.Errorf("配置了多个账户，请用 account 参数指定要写入哪一个")
	}

	key := strings.ToLower(selector)
	for _, a := range list {
		if strings.ToLower(a.Name) == key {
			return a, nil
		}
	}
	for _, a := range list {
		if a.AccountID != "" && strings.ToLower(a.AccountID) == key {
			return a, nil
		}
	}
	return accounts.Account{}, fmt.Errorf("不存在账户「%s」", selector)
}
