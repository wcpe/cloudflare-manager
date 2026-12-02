package cfapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 代理继承性的回归测试。
//
// 「本工具支持 HTTP 代理」不是本包实现的特性，而是因为它把
// http.Client.Transport 留空、继承了 http.DefaultTransport，
// 后者由标准库自动读取 HTTPS_PROXY。这类「继承来的能力」最容易
// 被一次「顺手加个自定义 Transport」的改动静默破坏，且失败症状只是
// 「连不上 Cloudflare」，很难联想到代理。因此用测试把它钉住。
//
// 测试分两层，各有分工：
//   - 结构断言（进程内）：直接检查 New() 没有替换 Transport。
//   - 行为验证（子进程）：真的设上 HTTPS_PROXY，看请求是否经过代理。
//
// 行为验证必须放在子进程里，这不是为了隔离副作用，而是绕开一个硬限制：
// http.ProxyFromEnvironment 用包级 sync.Once（envProxyOnce）缓存首次解析
// 结果。同一测试进程里若有任何先跑到的代码碰过默认 Transport，后续
// t.Setenv 就再也不会生效——测试于是随执行顺序时通时不通。
// 新进程的 once 是冷的，HTTPS_PROXY 才会被真正读取。

// proxyEnvKeys 是可能干扰本测试的代理环境变量。
// 必须全部显式清空后再单独设 HTTPS_PROXY，否则宿主机的真实代理配置
// 会让断言变得不可控。
var proxyEnvKeys = []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"}

// clearProxyEnv 清空全部代理相关环境变量。
func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, k := range proxyEnvKeys {
		t.Setenv(k, "")
	}
}

// proxyChildEnv 是「本进程是代理测试的子进程」的标记变量。
const proxyChildEnv = "CFAPI_PROXY_TEST_CHILD"

// TestNewInheritsDefaultTransportProxy 断言 New() 没有替换掉默认 Transport。
//
// 这是最直接的结构性保证，且与执行顺序无关：只要 Transport 为 nil，
// 标准库就会用 http.DefaultTransport，代理支持随之继承。
func TestNewInheritsDefaultTransportProxy(t *testing.T) {
	c := New()
	if c.HTTP == nil {
		t.Fatal("New() 应返回带 HTTP 客户端的实例")
	}
	if c.HTTP.Transport != nil {
		// 不是单纯的风格问题：一旦这里非 nil，除非新 Transport 显式设置 Proxy，
		// 否则 HTTPS_PROXY 会被静默忽略。改这里前请确认代理行为仍有测试覆盖。
		t.Fatalf("New() 不应设置自定义 Transport（当前为 %T）；"+
			"留空才能继承 http.DefaultTransport 的代理支持", c.HTTP.Transport)
	}
}

// TestProxyFromEnvironmentInChild 在子进程中验证 HTTPS_PROXY 真的生效。
//
// 关键设计：**不要求请求最终成功**。目标是 https://example.invalid，
// 即使代理开了 CONNECT 隧道，隧道里也没有真实服务器可握手，请求必然失败。
// 因此断言的是「代理有没有收到那条 CONNECT」——这才是「代理生效」的直接证据，
// 而「请求成功」会把测试绑死在「必须有一个能真正转发 TLS 的代理」上。
//
// 正向与反向都在子进程里跑：正向应看到代理被命中，反向应看不到。
func TestProxyFromEnvironmentInChild(t *testing.T) {
	// 代理桩通过文件回传「是否收到 CONNECT」，因为桩跑在父进程、
	// 而被验证的代码跑在子进程，二者只能靠文件或网络通信。
	marker := filepath.Join(t.TempDir(), "proxy-hit")

	// 父进程的代理桩：负责记录命中并正确响应 CONNECT。
	//
	// 必须实现 CONNECT：目标是 https://，标准库会先发
	// `CONNECT example.invalid:443`，拿到 200 后才在隧道里做 TLS 握手。
	// 这里回 200 后立刻断开——足以证明代理被使用，不必真的转发。
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 任何方法命中都算「代理被使用」，原子地记一笔。
		_ = os.WriteFile(marker, []byte(r.Method+" "+r.Host), 0o600)

		if r.Method != http.MethodConnect {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"result":[],"result_info":{"total_count":0}}`))
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Errorf("代理桩不支持 Hijack，无法完成 CONNECT")
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Errorf("代理桩握手失败：%v", err)
			return
		}
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		_ = conn.Close()
	}))
	defer proxy.Close()

	t.Run("配置代理时请求应经过代理", func(t *testing.T) {
		runProxyChild(t, proxy.URL)

		raw, err := os.ReadFile(marker)
		if err != nil {
			t.Fatalf("代理未被命中（%v）：说明 HTTPS_PROXY 没有生效", err)
		}
		if !strings.Contains(string(raw), "CONNECT") {
			t.Errorf("代理收到的不是 CONNECT 请求：%s", raw)
		}
		if !strings.Contains(string(raw), "example.invalid:443") {
			t.Errorf("CONNECT 目标不符：%s", raw)
		}
	})

	t.Run("未配置代理时请求不应经过代理", func(t *testing.T) {
		// 先清掉上一轮留下的命中记录，确保这次读到的是本轮结果。
		_ = os.Remove(marker)

		out := runProxyChild(t, "")

		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("未配置代理时代理却被命中，说明对照组失效")
		}
		// 没有代理时请求必然失败，且错误应是 DNS 解析失败。
		if !strings.Contains(out, "请求失败") {
			t.Errorf("子进程错误信息应说明请求失败：\n%s", out)
		}
	})
}

// runProxyChild 以子进程模式重跑测试二进制，返回子进程的合并输出。
//
// 用「重跑自己 + 环境变量标记」而不是另建一个 helper 程序：
// 这样测试无需额外构建产物，也不必在仓库里放辅助文件。
func runProxyChild(t *testing.T, httpsProxy string) string {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestProxyChildProcess$", "-test.v")
	// 不要继承父进程可能存在的代理设置，避免干扰。
	env := make([]string, 0, len(os.Environ())+len(proxyEnvKeys)+2)
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		skip := false
		for _, k := range proxyEnvKeys {
			if strings.EqualFold(key, k) {
				skip = true
				break
			}
		}
		if !skip {
			env = append(env, kv)
		}
	}
	env = append(env, proxyChildEnv+"=1")
	if httpsProxy != "" {
		env = append(env, "HTTPS_PROXY="+httpsProxy)
	}
	cmd.Env = env

	out, _ := cmd.CombinedOutput()
	return string(out)
}

// TestProxyChildProcess 是上述子进程的入口。
//
// 父进程中它什么也不做（直接跳过），只在带标记环境变量时真正执行。
func TestProxyChildProcess(t *testing.T) {
	if os.Getenv(proxyChildEnv) != "1" {
		t.Skip("仅作为子进程运行")
	}

	c := New()
	// 指向必然不可解析的域名：只有经由代理，请求才可能成功。
	c.BaseURL = "https://example.invalid/client/v4"
	// 收紧超时，避免 DNS 解析慢时拖住子进程。
	c.HTTP.Timeout = 5 * time.Second

	_, _, err := c.Do(context.Background(), testAccount, Request{Method: http.MethodGet, Path: "/zones"})
	if err != nil {
		// 用 t.Log 而不是 t.Fatal：父进程断言的是输出内容，
		// 子进程的「失败」在反向用例里恰恰是期望结果。
		t.Logf("请求失败：%v", err)
		return
	}
	t.Log("OK")
}
