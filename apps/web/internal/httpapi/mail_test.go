package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// doJSON 构造一个带 JSON 体的请求并调用 handler，返回响应记录器。
//
// 本文件里多个用例都需要「发一个请求看响应」，
// 抽成一个 helper 比每个用例重复构造 httptest 更清楚。
func doJSON(t *testing.T, h func(w http.ResponseWriter, r *http.Request),
	method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("序列化请求体失败: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

// 邮件通知的测试。
//
// 三条收敛规则是这功能的核心：不发太多、不漏关键的、不出乱子。
// 它们一旦失效，用户会立刻被邮件淹没或干脆错过通知，
// 而这两种情况都不会在编译期暴露。

// TestMailSettingsRoundTrip 验证配置能存能读。
func TestMailSettingsRoundTrip(t *testing.T) {
	store := newTestStore(t)

	cfg := accounts.MailSettings{
		Enabled:  true,
		Host:     "smtp.qq.com",
		Port:     465,
		Username: "me@qq.com",
		Password: "authcode",
		ToAddrs:  "a@x.com, b@y.com",
		TLSMode:  accounts.MailTLSModeSSL,
	}
	if err := store.SaveMailSettings(cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	got, err := store.LoadMailSettings()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if got.Host != cfg.Host || got.Port != cfg.Port || got.Username != cfg.Username {
		t.Fatalf("字段不一致: %+v", got)
	}
	if got.Password != cfg.Password {
		t.Errorf("密码应完整保存（含大小写与特殊字符），得到 %q", got.Password)
	}
	if !got.Enabled {
		t.Error("enabled 应为 true")
	}

	// 收件人拆分：去空白、忽略空项
	rcpts := got.Recipients()
	if len(rcpts) != 2 || rcpts[0] != "a@x.com" || rcpts[1] != "b@y.com" {
		t.Errorf("收件人解析错误: %v", rcpts)
	}
}

// TestMailSettingsNeverConfigured 验证从未配置时返回零值而非错误。
//
// 界面要把「没配过」显示成空白表单，而不是一个报错。
func TestMailSettingsNeverConfigured(t *testing.T) {
	store := newTestStore(t)

	cfg, err := store.LoadMailSettings()
	if err != nil {
		t.Fatalf("未配置不应返回错误: %v", err)
	}
	if cfg.Enabled {
		t.Error("未配置时不应是启用状态")
	}
	// 默认值要能直接用于常见场景
	if cfg.Port != 465 || cfg.TLSMode != accounts.MailTLSModeSSL {
		t.Errorf("默认端口与 TLS 模式不对: port=%d mode=%s", cfg.Port, cfg.TLSMode)
	}
}

// TestMailSettingsValidate 验证配置校验覆盖关键缺失。
func TestMailSettingsValidate(t *testing.T) {
	base := accounts.MailSettings{
		Enabled:  true,
		Host:     "smtp.qq.com",
		Port:     465,
		Username: "me@qq.com",
		Password: "pw",
		ToAddrs:  "a@x.com",
		TLSMode:  accounts.MailTLSModeSSL,
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("完整配置应通过校验: %v", err)
	}

	cases := []struct {
		name  string
		patch func(*accounts.MailSettings)
		want  string
	}{
		{"缺服务器", func(m *accounts.MailSettings) { m.Host = "" }, "SMTP 服务器"},
		{"端口越界", func(m *accounts.MailSettings) { m.Port = 0 }, "端口"},
		{"缺用户名", func(m *accounts.MailSettings) { m.Username = "" }, "用户名"},
		{"缺密码", func(m *accounts.MailSettings) { m.Password = "" }, "密码"},
		{"缺收件人", func(m *accounts.MailSettings) { m.ToAddrs = "" }, "收件人"},
		{"TLS 非法", func(m *accounts.MailSettings) { m.TLSMode = "weird" }, "TLS"},
	}
	for _, c := range cases {
		m := base
		c.patch(&m)
		err := m.Validate()
		if err == nil {
			t.Errorf("%s：应当校验失败", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：错误消息应提到 %q，得到 %q", c.name, c.want, err.Error())
		}
	}

	// none 模式允许匿名登录（内网中继常见），
	// 但发件人地址仍然必须有：SMTP 协议的 MAIL FROM 不接受空值。
	anon := base
	anon.TLSMode = accounts.MailTLSModeNone
	anon.Username = ""
	anon.Password = ""
	anon.FromAddr = "noreply@internal.lan"
	if err := anon.Validate(); err != nil {
		t.Errorf("none 模式应允许无凭据（只要有发件人）: %v", err)
	}

	// 反过来：none 模式且既无用户名也无 FromAddr，应当失败
	noSender := anon
	noSender.FromAddr = ""
	if err := noSender.Validate(); err == nil {
		t.Error("既无用户名也无发件人时应当校验失败")
	}
}

// TestShouldMailOnlyHighRisk 验证只对高危类型发信。
//
// 这是「不发太多」的第一道闸：商标与版权举报数量大、周期长，
// 全发会让邮件通道迅速失去可信度。
func TestShouldMailOnlyHighRisk(t *testing.T) {
	worthy := []string{"PHISH", "EMER", "THREAT", "NCSEI", "phish"}
	for _, tp := range worthy {
		if !shouldMailReport(abuseBrief{Type: tp}) {
			t.Errorf("%s 应当发信", tp)
		}
	}
	// 明确不发信的类型
	for _, tp := range []string{"TM", "DMCA", "GEN", "REG_WHO", "NETWORK", ""} {
		if shouldMailReport(abuseBrief{Type: tp}) {
			t.Errorf("%s 不应发信", tp)
		}
	}
}

// TestCollectMailWorthySkipsFirstBaseline 验证首次基线不发信。
//
// 首次接入时库里没有该账户记录，此时全部举报都是「存量」。
// 若这里判断错误，用户一配好邮箱就会被几十条历史举报刷屏。
func TestCollectMailWorthySkipsFirstBaseline(t *testing.T) {
	probes := []accountProbe{{
		Name:      "acc1",
		Reachable: true,
		Reports: []abuseBrief{
			{ID: "r1", Type: "PHISH", Domain: "a.com"},
			{ID: "r2", Type: "PHISH", Domain: "b.com"},
		},
	}}

	// 空基线 = 首次
	items := collectMailWorthy(probes, map[string][]accounts.AbuseSnapshot{})
	if len(items) != 0 {
		t.Fatalf("首次基线不应产出通知，得到 %d 条：%+v", len(items), items)
	}
}

// TestCollectMailWorthyDetectsNew 验证有基线后能挑出新出现的高危举报。
func TestCollectMailWorthyDetectsNew(t *testing.T) {
	probes := []accountProbe{{
		Name:      "acc1",
		Reachable: true,
		Reports: []abuseBrief{
			{ID: "old", Type: "PHISH", Domain: "old.com"},
			{ID: "new", Type: "PHISH", Domain: "new.com"},
			{ID: "tnew", Type: "TM", Domain: "tm.com"},
		},
	}}
	prev := map[string][]accounts.AbuseSnapshot{
		"acc1": {{ReportID: "old", Type: "PHISH"}},
	}

	items := collectMailWorthy(probes, prev)
	if len(items) != 1 {
		t.Fatalf("应只挑出 1 条（PHISH 新增），得到 %d 条：%+v", len(items), items)
	}
	if items[0].Brief.ID != "new" {
		t.Errorf("挑出的应是 new，得到 %q", items[0].Brief.ID)
	}
}

// TestCollectMailWorthySkipsUnreachable 验证失联账户不产出通知。
//
// 失联时 Reports 是空的（probeAccount 提前返回），
// 但这不代表「没有举报」，更不能据此推断「有新增」。
func TestCollectMailWorthySkipsUnreachable(t *testing.T) {
	probes := []accountProbe{{
		Name:       "acc1",
		Reachable:  false,
		ReachErr:   "token 无效",
		Reports:    nil,
		ReportsErr: "",
	}}
	prev := map[string][]accounts.AbuseSnapshot{"acc1": {}}

	if items := collectMailWorthy(probes, prev); len(items) != 0 {
		t.Fatalf("失联账户不应产出通知，得到 %d 条", len(items))
	}

	// 举报查询失败同理
	probes[0].Reachable = true
	probes[0].ReportsErr = "接口超时"
	if items := collectMailWorthy(probes, prev); len(items) != 0 {
		t.Fatalf("查询失败时不应产出通知，得到 %d 条", len(items))
	}
}

// TestComposeAbuseMailSubject 验证主题包含数量与类型。
//
// 手机锁屏只能看到一行，那一行必须能判断「要不要现在处理」。
func TestComposeAbuseMailSubject(t *testing.T) {
	items := []mailWorthy{
		{Account: "acc1", Brief: abuseBrief{ID: "1", Type: "PHISH", Domain: "a.com"}},
		{Account: "acc2", Brief: abuseBrief{ID: "2", Type: "PHISH", Domain: "b.com"}},
		{Account: "acc3", Brief: abuseBrief{ID: "3", Type: "THREAT", Domain: "c.com"}},
	}

	subject, body := composeAbuseMail(items)

	if !strings.Contains(subject, "3 条") {
		t.Errorf("主题应包含总条数，得到 %q", subject)
	}
	if !strings.Contains(subject, "钓鱼 2") {
		t.Errorf("主题应包含各类型数量，得到 %q", subject)
	}
	// 正文要能定位到具体账户与域名
	for _, want := range []string{"acc1", "a.com", "举报单号：1"} {
		if !strings.Contains(body, want) {
			t.Errorf("正文缺少 %q", want)
		}
	}
}

// TestNotifyByMailDisabledIsSilent 验证未启用时静默跳过。
//
// 用户没打算用邮件通知时，不该在日志里刷「发送失败」之类的噪音。
func TestNotifyByMailDisabledIsSilent(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	items := []mailWorthy{
		{Account: "acc1", Brief: abuseBrief{ID: "1", Type: "PHISH"}},
	}
	if sent := s.notifyByMail(items); sent {
		t.Error("未启用时不应发送")
	}
}

// TestNotifyByMailInvalidConfigIsSilent 验证配置不完整时静默跳过。
func TestNotifyByMailInvalidConfigIsSilent(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	// 启用了但缺服务器
	if err := s.Store.SaveMailSettings(accounts.MailSettings{
		Enabled: true,
		Port:    465,
		ToAddrs: "a@x.com",
		TLSMode: accounts.MailTLSModeSSL,
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	items := []mailWorthy{
		{Account: "acc1", Brief: abuseBrief{ID: "1", Type: "PHISH"}},
	}
	if sent := s.notifyByMail(items); sent {
		t.Error("配置不完整时不应发送")
	}
}

// TestNotifyByMailDailyLimit 验证达到日限后不再发送。
//
// 这是「不发太多」的第二道闸，防止误配置或异常循环刷屏。
func TestNotifyByMailDailyLimit(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	// 直接把计数推到上限，避免真的去连 SMTP
	s.mail.sentToday = mailDailyLimit
	s.mail.windowStart = time.Now()

	items := []mailWorthy{
		{Account: "acc1", Brief: abuseBrief{ID: "1", Type: "PHISH"}},
	}
	if sent := s.notifyByMail(items); sent {
		t.Error("达到日限后不应发送")
	}
}

// TestMailHandlersDoNotLeakPassword 验证读取接口不回传密码明文。
//
// 密码回传会进入浏览器缓存与开发者工具，而用户只需要知道「配过了」。
func TestMailHandlersDoNotLeakPassword(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	if err := s.Store.SaveMailSettings(accounts.MailSettings{
		Enabled:  true,
		Host:     "smtp.qq.com",
		Port:     465,
		Username: "me@qq.com",
		Password: "super-secret-authcode",
		ToAddrs:  "a@x.com",
		TLSMode:  accounts.MailTLSModeSSL,
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	rec := doJSON(t, s.handleGetMailSettings, "GET", "/api/mail-settings", nil)
	body := rec.Body.String()

	if strings.Contains(body, "super-secret-authcode") {
		t.Fatal("响应体泄露了密码明文")
	}
	if !strings.Contains(body, `"hasPassword":true`) {
		t.Errorf("应通过 hasPassword 标记告知已配置密码，响应：%s", body)
	}
}

// TestSaveMailSettingsKeepsPasswordWhenOmitted 验证不传密码时保持原值。
//
// 前端拿到的是 hasPassword 标记而非明文，保存时无法回传原密码。
// 若这里把「没传」当成「清空」，用户改一次收件人就会丢掉密码。
func TestSaveMailSettingsKeepsPasswordWhenOmitted(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	if err := s.Store.SaveMailSettings(accounts.MailSettings{
		Enabled:  true,
		Host:     "smtp.qq.com",
		Port:     465,
		Username: "me@qq.com",
		Password: "original-pw",
		ToAddrs:  "a@x.com",
		TLSMode:  accounts.MailTLSModeSSL,
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}

	// 只改收件人，不传 password
	doJSON(t, s.handleSaveMailSettings, "PUT", "/api/mail-settings", map[string]any{
		"toAddrs": "b@y.com",
	})

	got, err := s.Store.LoadMailSettings()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if got.Password != "original-pw" {
		t.Errorf("密码被误清空，得到 %q", got.Password)
	}
	if got.ToAddrs != "b@y.com" {
		t.Errorf("收件人未更新，得到 %q", got.ToAddrs)
	}
}

// TestSaveMailSettingsAllowsIncompleteDraft 验证可以保存不完整的草稿。
//
// 强制一次填对所有字段体验很差：用户往往先存一半，
// 再回头补授权码。
func TestSaveMailSettingsAllowsIncompleteDraft(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	rec := doJSON(t, s.handleSaveMailSettings, "PUT", "/api/mail-settings", map[string]any{
		"enabled": false,
		"host":    "smtp.qq.com",
	})
	if rec.Code != 200 {
		t.Fatalf("未启用的草稿应可保存，得到 %d：%s", rec.Code, rec.Body.String())
	}
}

// TestSaveMailSettingsRejectsIncompleteWhenEnabled 验证启用时拒绝不完整配置。
//
// 允许启用一份缺收件人的配置，等于制造一个「看起来在工作但永远发不出」的状态。
func TestSaveMailSettingsRejectsIncompleteWhenEnabled(t *testing.T) {
	stub := &stubCF{responses: map[string]string{}, accountID: "accid1"}
	s, _ := newAlertTestServer(t, stub)

	rec := doJSON(t, s.handleSaveMailSettings, "PUT", "/api/mail-settings", map[string]any{
		"enabled": true,
		"host":    "smtp.qq.com",
		"port":    465,
		"tlsMode": "ssl",
		// 缺用户名/密码/收件人
	})
	if rec.Code != 400 {
		t.Fatalf("启用不完整配置应返回 400，得到 %d：%s", rec.Code, rec.Body.String())
	}
}

// TestMailSettingsPersistsAcrossReopen 验证配置能跨重启保留。
func TestMailSettingsPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mail.db")

	store, err := accounts.Open(path)
	if err != nil {
		t.Fatalf("打开失败: %v", err)
	}
	if err := store.SaveMailSettings(accounts.MailSettings{
		Enabled:  true,
		Host:     "smtp.example.com",
		Port:     587,
		Username: "u",
		Password: "p",
		ToAddrs:  "a@x.com",
		TLSMode:  accounts.MailTLSModeStartTLS,
	}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	_ = store.Close()

	store2, err := accounts.Open(path)
	if err != nil {
		t.Fatalf("重新打开失败: %v", err)
	}
	defer func() { _ = store2.Close() }()

	got, err := store2.LoadMailSettings()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if got.Host != "smtp.example.com" || got.Port != 587 || got.TLSMode != accounts.MailTLSModeStartTLS {
		t.Fatalf("重启后配置丢失: %+v", got)
	}
	if !got.Enabled {
		t.Error("重启后 enabled 丢失")
	}
}
