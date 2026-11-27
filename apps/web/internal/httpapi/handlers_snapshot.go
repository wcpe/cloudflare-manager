package httpapi

import (
	"net/http"
	"strconv"
	"strings"
)

// 快照历史与对比的查询接口。

// handleSnapshotHistory 返回某账户的历史快照列表。
//
// ?limit=  返回条数，默认 30，上限 200（与保留上限一致）
// ?diff=true  额外带上「最新一条 vs 上一条」的对比结果
func (s *Server) handleSnapshotHistory(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accountFrom(w, r)
	if !ok {
		return
	}

	limit := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "limit 必须是正整数")
			return
		}
		if n > snapshotHistoryLimit {
			n = snapshotHistoryLimit
		}
		limit = n
	}

	history, err := s.Store.ListSnapshotHistory(acc.AccountID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	resp := map[string]any{
		"account": acc.Name,
		"history": history,
		"total":   len(history),
	}

	// 前端主要关心「现在和上次比变了什么」，单独算好省得前端自己 diff
	if r.URL.Query().Get("diff") == "true" {
		diff, dErr := s.Store.DiffLatestSnapshot(acc.AccountID)
		if dErr != nil {
			writeError(w, http.StatusInternalServerError, dErr.Error())
			return
		}
		resp["diff"] = diff
	}

	writeJSON(w, http.StatusOK, resp)
}

// handleAllSnapshotDiffs 返回所有账户的最新对比结果。
//
// 供「概览」面板一次拿到全部账户的变化摘要，
// 避免为每个账户各发一次请求。
func (s *Server) handleAllSnapshotDiffs(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	diffs := make([]any, 0, len(list))
	for _, acc := range list {
		d, dErr := s.Store.DiffLatestSnapshot(acc.AccountID)
		if dErr != nil {
			// 单个账户算不出来不影响其它账户
			continue
		}
		// 没有历史（新账户）时 d 为 nil，跳过而不是塞 null 进数组
		if d == nil {
			continue
		}
		diffs = append(diffs, d)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"diffs": diffs,
		"total": len(diffs),
	})
}
