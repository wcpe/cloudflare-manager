package httpapi

import (
	"fmt"
	"strings"
	"time"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 新举报的邮件通知。
//
// 设计目标是「少而准」——邮件一旦多起来就会被无视，
// 反而比没有通知更糟。因此有三道收敛：
//
//  1. 只发高危类型（钓鱼、紧急、威胁、儿童安全）；
//     商标与版权举报同样重要，但数量大且处理周期长，留在界面里看即可。
//
//  2. 同一轮发现的多条合并成一封。
//     九次「叮」不如一次「有 4 条新钓鱼举报」。
//
//  3. 首次建基线不发信，且每日有上限。
//     首次接入会把几个月的历史举报全当成「新发现」，
//     若不静默，用户会立刻收到一封列了几十条的邮件，从此不相信这个通道。

const (
	// mailDailyLimit 是每 24 小时最多发送的封数。
	//
	// 超限后只写日志不发信。设这个上限是为了防止
	// 误配置（例如把收件人写成邮件列表）或异常循环导致刷屏。
	mailDailyLimit = 20
)

// 需要邮件通知的举报类型。
//
// 与 abuseLevel 的 critical 判定保持一致：
// 这两处若不一致，会出现「标红但不发信」或「发信但不标红」的矛盾。
var mailWorthyTypes = map[string]struct{}{
	"PHISH":  {},
	"EMER":   {},
	"THREAT": {},
	"NCSEI":  {},
}

// mailState 记录发信侧的运行状态。
//
// 只放内存：日限是「防止刷屏」的短期保护，
// 重启后清零是可接受的——真正需要跨重启的数据（举报快照）已落库。
type mailState struct {
	// sentToday 是当前窗口内已发送的封数
	sentToday int
	// windowStart 是当前计数窗口的起点
	windowStart time.Time
}

// shouldMailReport 判断某条举报是否值得发邮件。
func shouldMailReport(b abuseBrief) bool {
	_, ok := mailWorthyTypes[strings.ToUpper(strings.TrimSpace(b.Type))]
	return ok
}

// collectMailWorthy 从本轮结果里挑出值得通知的新举报。
//
// 「新」由调用方传入的基线（数据库快照）判定，
// 与告警的判定共用同一份数据，避免出现
// 「界面说是新的、邮件却没发」这类不一致。
func collectMailWorthy(probes []accountProbe, prevAbuse map[string][]accounts.AbuseSnapshot) []mailWorthy {
	var out []mailWorthy
	for _, p := range probes {
		// 查询失败时数据不可信，不能据此判断「有没有新举报」
		if !p.Reachable || p.ReportsErr != "" {
			continue
		}

		prev := map[string]struct{}{}
		for _, s := range prevAbuse[p.Name] {
			prev[s.ReportID] = struct{}{}
		}
		// 库里没有该账户的记录 → 处于首次基线阶段，全部视为存量
		_, known := prevAbuse[p.Name]
		if !known {
			continue
		}

		for _, b := range p.Reports {
			if _, existed := prev[b.ID]; existed {
				continue
			}
			if !shouldMailReport(b) {
				continue
			}
			out = append(out, mailWorthy{
				Account: p.Name,
				Brief:   b,
			})
		}
	}
	return out
}

// mailWorthy 是一条待通知的举报。
type mailWorthy struct {
	Account string
	Brief   abuseBrief
}

// notifyByMail 发送新举报通知。返回是否真的发出了邮件。
//
// 三条「不影响主流程」的约定：
//   - 配置未启用/不完整 → 静默跳过（用户没打算用）；
//   - 达到日限 → 记日志后跳过；
//   - 发信失败 → 记日志，不返回错误给巡检。
//
// 巡检的职责是发现变化，发信失败不该让整轮巡检被判为失败，
// 否则一次 SMTP 故障会让所有账户的检查结果都丢失。
func (s *Server) notifyByMail(items []mailWorthy) bool {
	if len(items) == 0 {
		return false
	}

	cfg, err := s.Store.LoadMailSettings()
	if err != nil {
		s.logWarn("读取邮件配置失败，跳过通知", "错误", err)
		return false
	}
	if !cfg.Enabled {
		return false
	}
	if err := cfg.Validate(); err != nil {
		s.logWarn("邮件配置不完整，跳过通知", "错误", err)
		return false
	}

	// 日限计数在锁内完成，避免手工巡检与后台巡检并发时多算或漏算
	s.mailMu.Lock()
	defer s.mailMu.Unlock()

	// 日限窗口：满 24 小时重置计数
	now := time.Now()
	if s.mail.windowStart.IsZero() || now.Sub(s.mail.windowStart) >= 24*time.Hour {
		s.mail.windowStart = now
		s.mail.sentToday = 0
	}
	if s.mail.sentToday >= mailDailyLimit {
		s.logWarn("已达每日邮件上限，本轮不发送",
			"已发", s.mail.sentToday, "上限", mailDailyLimit)
		return false
	}

	subject, body := composeAbuseMail(items)
	if err := SendMail(cfg, subject, body); err != nil {
		s.logError("发送邮件通知失败", "错误", err)
		return false
	}
	s.mail.sentToday++
	s.logInfo("已发送举报通知邮件", "条数", len(items), "收件人", strings.Join(cfg.Recipients(), ","))
	return true
}

// composeAbuseMail 组装主题与正文。
//
// 主题里直接给出数量与最关键的类型：手机锁屏上只能看到一行，
// 那一行必须能判断「现在要不要处理」。
func composeAbuseMail(items []mailWorthy) (subject, body string) {
	// 统计各类型数量
	counts := map[string]int{}
	for _, it := range items {
		counts[strings.ToUpper(it.Brief.Type)]++
	}

	// 主题形如：【Cloudflare 举报】发现 3 条新举报（钓鱼 2、商标 1）
	typePart := make([]string, 0, len(counts))
	// 固定顺序输出，避免同一批内容每次排序不同
	for _, t := range []string{"PHISH", "EMER", "THREAT", "NCSEI"} {
		if n := counts[t]; n > 0 {
			typePart = append(typePart, fmt.Sprintf("%s %d", abuseTypeLabel(t), n))
		}
	}
	subject = fmt.Sprintf("【Cloudflare 举报】发现 %d 条新举报（%s）",
		len(items), strings.Join(typePart, "、"))

	var b strings.Builder
	b.WriteString("检测到新的滥用举报，请及时确认。\n\n")
	for _, it := range items {
		b.WriteString(fmt.Sprintf("账户：%s\n", it.Account))
		b.WriteString(fmt.Sprintf("域名：%s\n", it.Brief.Domain))
		b.WriteString(fmt.Sprintf("类型：%s\n", abuseTypeLabel(it.Brief.Type)))
		b.WriteString(fmt.Sprintf("状态：%s\n", feedStatusLabel(it.Brief.Status)))
		if it.Brief.Created != "" {
			b.WriteString(fmt.Sprintf("举报时间：%s\n",
				formatMailTime(it.Brief.Created)))
		}
		b.WriteString(fmt.Sprintf("举报单号：%s\n", it.Brief.ID))
		b.WriteString("\n")
	}
	b.WriteString("---\n")
	b.WriteString("此邮件由 Cloudflare 多账户管理服务自动发送。\n")
	b.WriteString("在首页「举报通告」中可以查看完整信息。\n")
	return subject, b.String()
}

// formatMailTime 把 RFC3339 转成本地可读时间，解析失败时原样返回。
func formatMailTime(v string) string {
	if t, ok := parseFlexibleTime(v); ok {
		return t.Local().Format("2006-01-02 15:04")
	}
	return v
}

// logWarn / logError / logInfo 是对 s.Log 的空值保护包装。
//
// 测试里常见零值 Server（Log 为 nil），
// 通知逻辑若直接调 s.Log.Warn 会 panic，让本来正常的用例假失败。
func (s *Server) logWarn(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Warn(msg, args...)
	}
}

func (s *Server) logError(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Error(msg, args...)
	}
}

func (s *Server) logInfo(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Info(msg, args...)
	}
}
