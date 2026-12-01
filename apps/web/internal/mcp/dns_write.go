package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// DNS 记录写入（cf_dns_write）。
//
// 这是本项目里唯一的**写工具**：其余工具都只读，最坏情况是多花点配额。
// 它会真实改动线上解析，所以设计上刻意保守：
//
//  1. 所有入参校验在发起任何网络请求之前完成。
//     顺序是：action 合法性 → 记录名约束 → 必填字段 → 只读模式 → 才解析 zone。
//     这样「参数写错」与「被只读模式拒绝」都不会产生任何 API 调用，
//     既省配额，也不会因为远端先返回错误而掩盖真正的入参问题。
//
//  2. 记录名以斜杠开头直接拒绝。
//     用户从 URI 里复制路径（如 "/www.example.com"）是常见输入错误，
//     放到 Cloudflare 侧会被当成不同记录名而创建出诡异条目，不如就地拦下。
//
//  3. body 只包含用户实际提供的字段。
//     塞零值（ttl=0、proxied=false）会覆盖既有配置：
//     update 一个只改 content 的请求，不该顺手把 proxy 关掉。

// DNS 记录类型里允许设置 proxied 的几种。
//
// MX / TXT / SRV 等设置 proxied 没有意义，Cloudflare 侧会报错；
// 这里不做强校验（免得挡住将来新增的类型），只在文档里提示。
const dnsProxiableHint = "仅 A/AAAA/CNAME 有效"

// dnsWriteAction 是 cf_dns_write 的三种操作。
const (
	dnsActionCreate = "create"
	dnsActionUpdate = "update"
	dnsActionDelete = "delete"
)

// dnsWriteFields 是允许写进请求体的字段。
//
// 顺序即出现顺序，便于日志与测试对齐；type/name/content 是 create 必填项。
var dnsWriteFields = []string{"type", "name", "content", "proxied", "ttl", "priority"}

// dnsWriteResult 是写操作成功后的返回。
//
// 保留 Cloudflare 返回的原始 result，不裁剪：调用方需要看到最终生效的
// id / ttl / proxied 等字段，才能确认改动符合预期。
type dnsWriteResult struct {
	// Action 是本次执行的操作，便于调用方与日志核对
	Action string `json:"action"`
	Zone   string `json:"zone"`
	// RecordID 是受影响的记录 ID（create 时来自响应）
	RecordID string `json:"recordId,omitempty"`
	// Result 是 Cloudflare 返回的 result 原文
	Result any `json:"result,omitempty"`
	// Message 是给人看的一句话总结
	Message string `json:"message"`
}

// toolDNSWrite 创建、修改或删除一条 DNS 记录。
func (s *Server) toolDNSWrite(ctx context.Context, args map[string]any) toolCallResult {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	zone := strings.TrimSpace(argString(args, "zone"))
	recordID := strings.TrimSpace(argString(args, "record_id"))
	name := strings.TrimSpace(argString(args, "name"))

	// ── 第一步：纯参数校验，全部发生在任何网络请求之前 ──

	if action != dnsActionCreate && action != dnsActionUpdate && action != dnsActionDelete {
		if action == "" {
			return errorResult(fmt.Errorf("必须提供 action（create / update / delete）"))
		}
		return errorResult(fmt.Errorf("未知的 action「%s」，只支持 create / update / delete", action))
	}
	if zone == "" {
		return errorResult(fmt.Errorf("必须提供 zone（域名或 zone_id）"))
	}

	// 记录名以斜杠开头：这是从 URI 复制路径导致的典型误输入。
	// 提前拒绝而不是交给 Cloudflare：那边会把它当成另一个记录名照单创建。
	if strings.HasPrefix(name, "/") {
		return errorResult(fmt.Errorf(
			"记录名不能以斜杠开头（收到「%s」）。请填写完整记录名，如 www.example.com 或 example.com",
			argString(args, "name")))
	}
	if strings.HasPrefix(recordID, "/") {
		return errorResult(fmt.Errorf("record_id 不能以斜杠开头（收到「%s」）", argString(args, "record_id")))
	}

	// update / delete 都靠 record_id 定位，缺了就无法进行
	if action == dnsActionDelete && recordID == "" {
		return errorResult(fmt.Errorf("delete 操作需要 record_id"))
	}
	if action == dnsActionUpdate && recordID == "" {
		return errorResult(fmt.Errorf("update 操作需要 record_id"))
	}

	// 组装请求体：只放用户真正提供的字段（见文件头注释第 3 点）
	body := buildDNSBody(args)
	if action == dnsActionCreate {
		for _, required := range []string{"type", "name", "content"} {
			if _, ok := body[required]; !ok {
				return errorResult(fmt.Errorf("create 操作需要 %s 字段", required))
			}
		}
	}
	if action == dnsActionUpdate && len(body) == 0 {
		return errorResult(fmt.Errorf("update 操作至少要提供一个要修改的字段（type / name / content / proxied / ttl / priority）"))
	}

	// ── 第二步：只读模式守卫 ──
	//
	// 放在参数校验之后、网络请求之前：
	// 参数本身就错时，先告诉用户参数错了更有用；
	// 而一旦要通过这关，就必须在任何写请求发出前被拦住。
	if s.ReadOnly {
		return errorResult(readOnlyRejection(action + " 操作"))
	}

	// ── 第三步：解析 zone 并执行 ──

	acc, err := s.requireAccount(argString(args, "account"))
	if err != nil {
		return errorResult(err)
	}
	zoneID, err := s.CF.ResolveZoneID(ctx, acc, zone)
	if err != nil {
		return errorResult(err)
	}

	switch action {
	case dnsActionDelete:
		path := fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(zoneID), url.PathEscape(recordID))
		raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{Method: http.MethodDelete, Path: path})
		if err != nil {
			return errorResult(err)
		}
		return dnsWriteOK(dnsWriteResult{
			Action:   action,
			Zone:     zone,
			RecordID: recordID,
			Result:   dnsDecodeResult(raw),
			Message:  fmt.Sprintf("已删除 DNS 记录 %s（域名 %s）", recordID, zone),
		})

	case dnsActionCreate:
		path := fmt.Sprintf("/zones/%s/dns_records", url.PathEscape(zoneID))
		raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
			Method: http.MethodPost, Path: path, Body: body,
		})
		if err != nil {
			return errorResult(err)
		}
		result := dnsDecodeResult(raw)
		out := dnsWriteResult{
			Action:  action,
			Zone:    zone,
			Result:  result,
			Message: fmt.Sprintf("已在域名 %s 下创建 DNS 记录", zone),
		}
		// 从响应里取回记录 ID，便于调用方后续 update/delete
		if m, ok := result.(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				out.RecordID = id
			}
		}
		return dnsWriteOK(out)

	default: // update
		path := fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(zoneID), url.PathEscape(recordID))
		raw, _, err := s.CF.Do(ctx, acc, cfapi.Request{
			Method: http.MethodPatch, Path: path, Body: body,
		})
		if err != nil {
			return errorResult(err)
		}
		return dnsWriteOK(dnsWriteResult{
			Action:   action,
			Zone:     zone,
			RecordID: recordID,
			Result:   dnsDecodeResult(raw),
			Message:  fmt.Sprintf("已更新 DNS 记录 %s（域名 %s）", recordID, zone),
		})
	}
}

// buildDNSBody 从参数中挑出实际提供的字段。
//
// 判空用「键是否存在且值非 nil」而不是「值是否为零值」：
// 用户显式传 proxied=false 或 ttl=0 是合法意图，必须保留；
// 而没传的字段绝不能补零值，否则 update 会覆盖掉既有配置。
func buildDNSBody(args map[string]any) map[string]any {
	body := make(map[string]any, len(dnsWriteFields))
	for _, key := range dnsWriteFields {
		v, ok := args[key]
		if !ok || v == nil {
			continue
		}
		// 字符串字段去掉首尾空白；空串视为「没提供」，
		// 避免把 content 改成空字符串这种几乎总是误操作的行为。
		if s, isStr := v.(string); isStr {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			v = s
		}
		body[key] = v
	}
	return body
}

// dnsDecodeResult 解析 Cloudflare 响应的 result 字段。
//
// 解析失败时原样返回字符串，而不是丢弃：
// 调用方至少能看到服务端到底返回了什么，比显示 null 有用。
func dnsDecodeResult(raw []byte) any {
	var payload struct {
		Result any `json:"result"`
	}
	if err := json.Unmarshal(raw, &payload); err == nil && payload.Result != nil {
		return payload.Result
	}
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

// dnsWriteOK 把成功结果序列化成工具输出。
func dnsWriteOK(result dnsWriteResult) toolCallResult {
	text, err := marshalContent(result)
	if err != nil {
		return errorResult(err)
	}
	return textResult(truncate(text, maxOutput))
}

// dnsWriteTool 返回 cf_dns_write 的工具定义。
func dnsWriteTool() toolDefinition {
	return toolDefinition{
		Name: "cf_dns_write",
		Description: "创建、修改或删除一条 DNS 记录。" +
			"⚠ 这是写操作：会真实改动线上解析，请确认 zone 与记录名无误后再调用。" +
			"action=create 需要 zone/type/name/content；action=update 需要 record_id 以及至少一个要改的字段；" +
			"action=delete 只需 zone/record_id。" +
			"记录名必须写完整（www.example.com 或 example.com），以斜杠开头的名称会被直接拒绝。" +
			"请求体只包含你实际提供的字段，未提供的字段保持原值不变；proxied 仅对 A/AAAA/CNAME 有效，ttl=1 表示自动。" +
			"启用只读模式（CF_READONLY）时会被拒绝。删除前建议先用 cf_dns_list 确认目标记录。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": accountParam,
				"zone":    zoneParam,
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{dnsActionCreate, dnsActionUpdate, dnsActionDelete},
					"description": "操作类型。",
				},
				"record_id": map[string]any{
					"type":        "string",
					"description": "update / delete 时的记录 ID（可从 cf_dns_list 获取）。",
				},
				"type": map[string]any{
					"type":        "string",
					"description": "记录类型，如 A、AAAA、CNAME、TXT、MX。create 时必填。",
				},
				"name": map[string]any{
					"type":        "string",
					"description": "完整记录名，如 www.example.com。create 时必填。不能以斜杠开头。",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "记录值，如 IP 地址或目标主机名。create 时必填。",
				},
				"proxied": map[string]any{
					"type":        "boolean",
					"description": "是否走 Cloudflare 代理（橙云）。" + dnsProxiableHint + "。",
				},
				"ttl": map[string]any{
					"type":        "number",
					"description": "TTL 秒数，1 表示自动。",
				},
				"priority": map[string]any{
					"type":        "number",
					"description": "MX / SRV 优先级。",
				},
			},
			"required": []string{"zone", "action"},
		},
	}
}
