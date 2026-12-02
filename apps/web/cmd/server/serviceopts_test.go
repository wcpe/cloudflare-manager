package main

import (
	"testing"

	"github.com/wcpe/cloudflare-manager/internal/config"
)

// 服务类命令参数解析的测试。纯函数，不涉及任何进程或端口。

func TestParseServiceOptions(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantPort int
		wantBind string
		wantErr  bool
	}{
		{name: "空参数", args: nil, wantPort: 0, wantBind: ""},
		{name: "只指定端口", args: []string{"--port", "9000"}, wantPort: 9000},
		{name: "只指定绑定", args: []string{"--bind", "lan"}, wantBind: "0.0.0.0"},
		{name: "两者都指定", args: []string{"--port", "9000", "--bind", "localhost"}, wantPort: 9000, wantBind: "127.0.0.1"},
		{name: "等号写法", args: []string{"--port=9000", "--bind=lan"}, wantPort: 9000, wantBind: "0.0.0.0"},
		{name: "短选项", args: []string{"-p", "8080", "-b", "lan"}, wantPort: 8080, wantBind: "0.0.0.0"},
		{name: "具体IP", args: []string{"--bind", "192.168.1.10"}, wantBind: "192.168.1.10"},
		{name: "端口越界", args: []string{"--port", "70000"}, wantErr: true},
		{name: "端口为0", args: []string{"--port", "0"}, wantErr: true},
		{name: "端口非数字", args: []string{"--port", "abc"}, wantErr: true},
		{name: "端口缺值", args: []string{"--port"}, wantErr: true},
		{name: "绑定缺值", args: []string{"--bind"}, wantErr: true},
		{name: "绑定空字符串", args: []string{"--bind="}, wantErr: true},
		{name: "未知选项", args: []string{"--nope"}, wantErr: true},
		{name: "位置参数被拒", args: []string{"unexpected"}, wantErr: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			opts, err := parseServiceOptions(c.args)
			if c.wantErr {
				if err == nil {
					t.Fatalf("应返回错误，实际得到 %+v", opts)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错：%v", err)
			}
			if opts.Port != c.wantPort {
				t.Errorf("Port = %d，期望 %d", opts.Port, c.wantPort)
			}
			if opts.BindHost != c.wantBind {
				t.Errorf("BindHost = %q，期望 %q", opts.BindHost, c.wantBind)
			}
		})
	}
}

// 覆盖项必须同时重算 Addr 与 LocalAddr。
//
// 只改 BindHost 而不重算，会出现「服务监听 0.0.0.0:9000，
// 但 CLI 仍去连 127.0.0.1:8787」这种难以排查的不一致。
func TestApplyServiceOptionsRecalculates(t *testing.T) {
	base := config.Config{
		BindHost: "127.0.0.1",
		Port:     8787,
		Addr:     "127.0.0.1:8787",
	}
	cfg := applyServiceOptions(base, serviceOptions{Port: 9000, BindHost: "0.0.0.0"})

	if cfg.Addr != "0.0.0.0:9000" {
		t.Errorf("Addr 未重算：%q", cfg.Addr)
	}
	// 绑 0.0.0.0 时必须用回环地址去连，不能拿 0.0.0.0 当目标
	if cfg.LocalAddr != "127.0.0.1:9000" {
		t.Errorf("LocalAddr 未正确派生：%q", cfg.LocalAddr)
	}
}

// 未指定任何覆盖项时，配置应原样保留。
func TestApplyServiceOptionsNoop(t *testing.T) {
	base := config.Config{
		BindHost: "127.0.0.1",
		Port:     8787,
		Addr:     "127.0.0.1:8787",
	}
	cfg := applyServiceOptions(base, serviceOptions{})
	if cfg.Port != 8787 || cfg.BindHost != "127.0.0.1" {
		t.Errorf("无覆盖项时不应改变配置：Port=%d BindHost=%q", cfg.Port, cfg.BindHost)
	}
}
