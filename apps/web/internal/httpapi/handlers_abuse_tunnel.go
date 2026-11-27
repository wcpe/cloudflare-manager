package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/cfapi"
)

// 举报复议的可选理由。Cloudflare 只接受这两个值。
var validAppealReasons = []string{"removed", "misclassified"}

// handleAbuseAppeal 针对某份举报的处置发起复议。
//
// Cloudflare 的接口是 POST /accounts/{id}/abuse-reports/{report_id}/mitigations/appeal，
// 支持两种形态：
//   - 逐条复议：{"appeals":[{"id":"<mitigation_id>","reason":"removed"|"misclassified"}]}
//   - 报告级申诉：{"type":"counter_notice","data":{...}}，目前仅 DMCA 举报支持
//
// 这里只做逐条复议 + DMCA counter_notice 两种，其余形态云端本来也不支持。
func (s *Server) handleAbuseAppeal(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	reportID := strings.TrimSpace(r.PathValue("id"))
	if reportID == "" {
		writeError(w, http.StatusBadRequest, "缺少举报单号")
		return
	}

	var payload struct {
		Appeals []struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		} `json:"appeals"`
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法的 JSON："+err.Error())
		return
	}

	body := map[string]any{}

	if len(payload.Appeals) > 0 {
		appeals := make([]map[string]any, 0, len(payload.Appeals))
		for i, item := range payload.Appeals {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				writeError(w, http.StatusBadRequest, "第 "+strconv.Itoa(i+1)+" 条复议缺少 mitigation id")
				return
			}
			reason := strings.TrimSpace(item.Reason)
			if !contains(validAppealReasons, reason) {
				writeError(w, http.StatusBadRequest,
					"复议理由只能是 removed（内容已移除）或 misclassified（判定有误）")
				return
			}
			appeals = append(appeals, map[string]any{"id": id, "reason": reason})
		}
		body["appeals"] = appeals
	} else if strings.TrimSpace(payload.Type) != "" {
		// 报告级申诉，目前仅 DMCA 的 counter_notice 可用
		if payload.Type != "counter_notice" {
			writeError(w, http.StatusBadRequest, "报告级申诉目前只支持 type=counter_notice")
			return
		}
		body["type"] = "counter_notice"
		if len(payload.Data) > 0 {
			body["data"] = json.RawMessage(payload.Data)
		}
	} else {
		writeError(w, http.StatusBadRequest,
			"必须提供 appeals（逐条复议）或 type=counter_notice（DMCA 反通知）")
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodPost,
		Path: "/accounts/" + accountID + "/abuse-reports/" +
			url.PathEscape(reportID) + "/mitigations/appeal",
		Body: body,
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var result []map[string]any
	if err := decode(raw, &result); err != nil {
		var single map[string]any
		if err2 := decode(raw, &single); err2 == nil && single != nil {
			result = []map[string]any{single}
		}
	}
	if result == nil {
		result = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"appealed":   true,
		"mitigations": result,
	})
}

// handleTunnelCreate 创建一个 Cloudflare Tunnel。
//
// 关键点：Cloudflare 允许纯 API 创建 Tunnel；创建后必须调用
// /cfd_tunnel/{id}/token 取得连接 token，再在目标机器上以该 token 运行
// cloudflared 才能真正建立连接。没有凭据文件也能连——local 模式需要
// tunnel_secret，cloudflare 模式（远程管理）则只要 token。
func (s *Server) handleTunnelCreate(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	var payload struct {
		Name      string `json:"name"`
		ConfigSrc string `json:"config_src"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法的 JSON："+err.Error())
		return
	}

	name := strings.TrimSpace(payload.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "必须提供 Tunnel 名称")
		return
	}
	// Cloudflare 要求名称只含字母数字、空格、下划线、短横线和点
	if len(name) > 64 {
		writeError(w, http.StatusBadRequest, "Tunnel 名称不能超过 64 个字符")
		return
	}

	configSrc := strings.TrimSpace(payload.ConfigSrc)
	if configSrc == "" {
		// 默认远程管理：配置存在 Cloudflare，本面板可直接编辑 ingress
		configSrc = "cloudflare"
	}
	if configSrc != "cloudflare" && configSrc != "local" {
		writeError(w, http.StatusBadRequest, "config_src 只能是 cloudflare 或 local")
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	body := map[string]any{
		"name":       name,
		"config_src": configSrc,
	}
	if configSrc == "local" {
		secret, err := randomSecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "生成 tunnel_secret 失败："+err.Error())
			return
		}
		body["tunnel_secret"] = secret
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodPost,
		Path:   "/accounts/" + accountID + "/cfd_tunnel",
		Body:   body,
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var created struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Status    string `json:"status"`
		ConfigSrc string `json:"config_src"`
		CreatedAt string `json:"created_at"`
	}
	if err := decode(raw, &created); err != nil {
		writeError(w, http.StatusBadGateway, "解析创建结果失败："+err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"tunnel": map[string]any{
			"id":        created.ID,
			"name":      created.Name,
			"status":    created.Status,
			"configSrc": created.ConfigSrc,
			"createdAt": created.CreatedAt,
		},
	})
}

// handleTunnelToken 取某 Tunnel 的连接 token。
// 前端把它展示给用户，用户在目标机器上执行
// `cloudflared tunnel run --token <token>` 即可建立连接。
func (s *Server) handleTunnelToken(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	tunnelID := strings.TrimSpace(r.PathValue("id"))
	if tunnelID == "" {
		writeError(w, http.StatusBadRequest, "缺少 Tunnel ID")
		return
	}

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	raw, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path: "/accounts/" + accountID + "/cfd_tunnel/" +
			url.PathEscape(tunnelID) + "/token",
	})
	if err != nil {
		s.fail(w, err)
		return
	}

	var token string
	if err := decode(raw, &token); err != nil {
		writeError(w, http.StatusBadGateway, "解析 token 失败："+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		// 给出可直接执行的命令，省去用户拼参数
		"runCommand": "cloudflared tunnel run --token " + token,
	})
}

// handleTunnelDelete 删除一个 Tunnel。
//
// 安全约束：Tunnel 还有活跃连接时拒绝删除。这一点比 Cloudflare 自己更严格——
// 云端允许删除，但如果还有活着的 connector，删掉会让正在提供服务的入口瞬间中断。
// 想删就必须先停掉 cloudflared，或者显式带 force=true。
func (s *Server) handleTunnelDelete(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	tunnelID := strings.TrimSpace(r.PathValue("id"))
	if tunnelID == "" {
		writeError(w, http.StatusBadRequest, "缺少 Tunnel ID")
		return
	}
	force := strings.TrimSpace(r.URL.Query().Get("force")) == "true"

	accountID, err := s.CF.ResolveAccountID(r.Context(), acc)
	if err != nil {
		s.fail(w, err)
		return
	}

	// 先查当前状态：确认存在，并检查是否有活跃连接
	rawInfo, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodGet,
		Path:   "/accounts/" + accountID + "/cfd_tunnel/" + url.PathEscape(tunnelID),
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	var info struct {
		Name        string `json:"name"`
		Status      string `json:"status"`
		Connections []struct {
			ID string `json:"id"`
		} `json:"connections"`
	}
	if err := decode(rawInfo, &info); err != nil {
		writeError(w, http.StatusBadGateway, "解析 Tunnel 信息失败："+err.Error())
		return
	}

	if len(info.Connections) > 0 && !force {
		writeError(w, http.StatusConflict,
			"Tunnel "+info.Name+" 仍有 "+strconv.Itoa(len(info.Connections))+
				" 个活跃连接。请先停掉运行中的 cloudflared，"+
				"或确认要强制删除时带 force=true")
		return
	}

	// Cloudflare 要求删除前清理残留连接，否则会报 "tunnel has active connections"
	if len(info.Connections) > 0 {
		for _, conn := range info.Connections {
			_, _, _ = s.CF.Do(r.Context(), acc, cfapi.Request{
				Method: http.MethodDelete,
				Path: "/accounts/" + accountID + "/cfd_tunnel/" +
					url.PathEscape(tunnelID) + "/connections/" + url.PathEscape(conn.ID),
			})
		}
	}

	if _, _, err := s.CF.Do(r.Context(), acc, cfapi.Request{
		Method: http.MethodDelete,
		Path:   "/accounts/" + accountID + "/cfd_tunnel/" + url.PathEscape(tunnelID),
	}); err != nil {
		s.fail(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"id":      tunnelID,
		"name":    info.Name,
	})
}

// randomSecret 生成 local 模式所需的 tunnel_secret（32 字节随机数的 base64）。
func randomSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}
