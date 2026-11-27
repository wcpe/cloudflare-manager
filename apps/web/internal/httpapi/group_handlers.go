package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

// 账户分组的 HTTP 层。

// handleListGroups 返回全部分组。
func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.Store.ListGroups()
	if err != nil {
		s.failStoreWrite(w, err, "读取分组")
		return
	}
	if groups == nil {
		groups = []accounts.Group{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

// groupRequest 是新建分组的请求体。
type groupRequest struct {
	Name string `json:"name"`
	// ParentID 是父分组 ID，0 或不传表示顶级
	ParentID int64 `json:"parentId"`
}

// writeGroupErr 把分组操作错误映射成合适的 HTTP 状态。
//
// 分组的四类失败对应不同的用户动作，状态码必须区分：
// 重名是冲突（409）、层级超限与循环是请求不当（400）、
// 分组不存在是 404。全塞成 400 会让前端无法给出针对性提示。
func writeGroupErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrNotFound):
		writeError(w, http.StatusNotFound, "分组不存在")
	case errors.Is(err, accounts.ErrDuplicateGroup):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, accounts.ErrGroupTooDeep):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, accounts.ErrGroupCycle):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

// handleCreateGroup 新建分组。可通过 parentId 建到指定父级下。
func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req groupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}

	g, err := s.Store.CreateGroup(req.Name, req.ParentID)
	if err != nil {
		writeGroupErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"group": g})
}

// handleUpdateGroup 重命名分组、切换折叠状态，或移动到别的父级下。
func (s *Server) handleUpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseGroupID(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req struct {
		Name      *string `json:"name"`
		Collapsed *bool   `json:"collapsed"`
		// ParentID 非 nil 时执行移动。用指针以区分
		// 「不动父级」与「移到顶级（parentId=0）」。
		ParentID *int64 `json:"parentId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}

	if req.Name != nil {
		if _, err := s.Store.RenameGroup(id, *req.Name); err != nil {
			writeGroupErr(w, err)
			return
		}
	}

	// 移动单独处理：它要校验循环与层级，与改名是两件事
	if req.ParentID != nil {
		if _, err := s.Store.MoveGroup(id, *req.ParentID); err != nil {
			writeGroupErr(w, err)
			return
		}
	}

	// 折叠状态单独处理：拖拽与点击折叠只改这一项，不应顺带改名
	if req.Collapsed != nil {
		if err := s.Store.SetGroupCollapsed(id, *req.Collapsed); err != nil {
			if err == accounts.ErrNotFound {
				writeError(w, http.StatusNotFound, "分组不存在")
				return
			}
			s.failStoreWrite(w, err, "保存折叠状态")
			return
		}
	}

	groups, err := s.Store.ListGroups()
	if err != nil {
		s.failStoreWrite(w, err, "读取分组")
		return
	}
	for _, g := range groups {
		if g.ID == id {
			writeJSON(w, http.StatusOK, map[string]any{"group": g})
			return
		}
	}
	writeError(w, http.StatusNotFound, "分组不存在")
}

// handleDeleteGroup 删除分组，组内账户移回顶层。
func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseGroupID(w, r)
	if !ok {
		return
	}

	if err := s.Store.DeleteGroup(id); err != nil {
		if err == accounts.ErrNotFound {
			writeError(w, http.StatusNotFound, "分组不存在")
			return
		}
		s.failStoreWrite(w, err, "删除分组")
		return
	}
	if s.Log != nil {
		s.Log.Info("删除账户分组", "分组ID", id, "来源", s.clientIP(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// handleReorderAccounts 批量保存拖拽结果。
func (s *Server) handleReorderAccounts(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		Items []accounts.AccountOrder `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体格式不正确")
		return
	}
	if len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items 不能为空")
		return
	}
	// 单次拖拽不该提交成百上千条，超了说明客户端有问题
	if len(req.Items) > 500 {
		writeError(w, http.StatusBadRequest, "一次最多提交 500 条排序")
		return
	}

	if err := s.Store.ReorderAccounts(req.Items); err != nil {
		s.failStoreWrite(w, err, "保存排序")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"saved": len(req.Items)})
}

// parseGroupID 解析路径里的分组 ID。
func parseGroupID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := strings.TrimSpace(r.PathValue("id"))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "分组 ID 不合法")
		return 0, false
	}
	return id, true
}
