package accounts

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 侧边栏账户分组，支持多级嵌套。
//
// 分层级的理由：账户变多后，单层的「客户A/生产」「客户A/测试」
// 只能靠名字前缀区分，排序和折叠都不好使。
// 真正的父子关系应当由结构本身表达。
//
// 但深度必须受限（GroupMaxDepth）。侧边栏宽度只有 288px，
// 每多一层缩进就吃掉一部分可用宽度，超过 3 层后
// 账户名与域名标签会被挤到看不清，层级反而失去意义。

// GroupMaxDepth 是分组允许的最大嵌套层数。
//
// 「层」按顶级为 1 计算：顶级(1) → 子(2) → 孙(3)。
// 第 4 层会被拒绝创建。
const GroupMaxDepth = 3

// Group 是一个账户分组。
type Group struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// ParentID 是父分组 ID，0 表示顶级分组
	ParentID int64 `json:"parentId"`
	// Depth 是层级深度，顶级为 1。由服务端算好，
	// 前端据此决定缩进与「还能不能再建子级」。
	Depth int `json:"depth"`
	// Position 是同级之间的排序权重，越小越靠前
	Position int `json:"position"`
	// Collapsed 是折叠状态。存服务端而不是 localStorage，
	// 这样换浏览器或换设备后看到的展开状态一致。
	Collapsed bool   `json:"collapsed"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// ErrDuplicateGroup 表示同一父级下分组重名。
var ErrDuplicateGroup = errors.New("同一父级下已存在同名分组")

// ErrGroupTooDeep 表示层级超限。
var ErrGroupTooDeep = fmt.Errorf("分组层级最多 %d 层", GroupMaxDepth)

// ErrGroupCycle 表示移动会造成循环包含。
var ErrGroupCycle = errors.New("不能把分组移动到它自己或其子分组下")

// ListGroups 返回全部分组，按层级与 position 排序。
//
// 排序规则：先父后子，同一父级内按 position 再按名称。
// 前端按 parentId 组装树，这里的顺序决定了同级的展示顺序。
func (s *Store) ListGroups() ([]Group, error) {
	rows, err := s.db.Query(
		`SELECT id, name, parent_id, position, collapsed, created_at, updated_at
		 FROM account_groups ORDER BY position, name`)
	if err != nil {
		return nil, fmt.Errorf("查询分组失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Group
	for rows.Next() {
		var g Group
		var collapsed int
		if err := rows.Scan(&g.ID, &g.Name, &g.ParentID, &g.Position, &collapsed,
			&g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取分组行失败：%w", err)
		}
		g.Collapsed = collapsed != 0
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历分组失败：%w", err)
	}
	if out == nil {
		return out, nil
	}

	// Depth 需要按父子链计算。单独拉一次全部关系，
	// 避免在循环里逐条查库（SQLite 单连接，逐条查会明显变慢）。
	parents, err := s.groupParentMap()
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Depth = groupDepth(parents, out[i].ID)
	}
	return out, nil
}

// groupParentMap 返回 id -> parentID 的全量映射。
func (s *Store) groupParentMap() (map[int64]int64, error) {
	rows, err := s.db.Query(`SELECT id, parent_id FROM account_groups`)
	if err != nil {
		return nil, fmt.Errorf("查询分组父子关系失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[int64]int64{}
	for rows.Next() {
		var id, pid int64
		if err := rows.Scan(&id, &pid); err != nil {
			return nil, fmt.Errorf("读取分组父子关系失败：%w", err)
		}
		out[id] = pid
	}
	return out, rows.Err()
}

// groupDepth 沿父链算出深度，顶级为 1。
//
// 用「最多走 GroupMaxDepth+1 步」兜底：数据若因异常形成环，
// 这里会停下返回而不是死循环拖死整个请求。
func groupDepth(parents map[int64]int64, id int64) int {
	depth := 1
	cur := id
	for i := 0; i <= GroupMaxDepth; i++ {
		pid, ok := parents[cur]
		if !ok || pid == 0 {
			return depth
		}
		depth++
		cur = pid
	}
	return depth
}

// CreateGroup 在指定父级下新建分组。parentID 为 0 表示顶级。
//
// 校验：同一父级下不重名、父级存在、层级不超限。
func (s *Store) CreateGroup(name string, parentID int64) (Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, errors.New("分组名不能为空")
	}
	if len([]rune(name)) > 64 {
		return Group{}, errors.New("分组名过长，最多 64 个字符")
	}

	parents, err := s.groupParentMap()
	if err != nil {
		return Group{}, err
	}

	// 父级必须是已存在的分组（0 表示顶级，无需检查）
	if parentID != 0 {
		if _, ok := parents[parentID]; !ok {
			return Group{}, ErrNotFound
		}
		// 新分组的深度 = 父级深度 + 1
		if groupDepth(parents, parentID) >= GroupMaxDepth {
			return Group{}, ErrGroupTooDeep
		}
	}

	// 同一父级下重名检查。这里显式查一次而不是只依赖唯一索引：
	// 索引报错只能给出「约束冲突」，无法区分是哪个父级下重名，
	// 而错误消息要能直接告诉用户。
	var exists int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM account_groups WHERE parent_id = ? AND name = ?`,
		parentID, name).Scan(&exists); err != nil {
		return Group{}, fmt.Errorf("检查分组重名失败：%w", err)
	}
	if exists > 0 {
		return Group{}, ErrDuplicateGroup
	}

	now := time.Now().UTC().Format(time.RFC3339)
	// 新分组在同一父级内排最后
	var maxPos sql.NullInt64
	if err := s.db.QueryRow(
		`SELECT MAX(position) FROM account_groups WHERE parent_id = ?`, parentID).Scan(&maxPos); err != nil {
		return Group{}, fmt.Errorf("读取分组顺序失败：%w", err)
	}
	pos := int(maxPos.Int64) + 1

	res, err := s.db.Exec(
		`INSERT INTO account_groups (name, parent_id, position, collapsed, created_at, updated_at)
		 VALUES (?, ?, ?, 0, ?, ?)`, name, parentID, pos, now, now)
	if err != nil {
		if isUniqueViolation(err) {
			return Group{}, ErrDuplicateGroup
		}
		return Group{}, fmt.Errorf("创建分组失败：%w", err)
	}

	id, _ := res.LastInsertId()
	// 深度必须用「父级存在时才算父级深度」的方式计算。
	// 直接写 groupDepth(parents, parentID)+1 在 parentID=0 时会得到 2：
	// groupDepth 对不存在的 0 返回 1，加一就成了 2。
	newDepth := 1
	if parentID != 0 {
		newDepth = groupDepth(parents, parentID) + 1
	}
	return Group{
		ID:        id,
		Name:      name,
		ParentID:  parentID,
		Depth:     newDepth,
		Position:  pos,
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

// RenameGroup 修改分组名。同一父级下不允许重名。
func (s *Store) RenameGroup(id int64, name string) (Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, errors.New("分组名不能为空")
	}
	if len([]rune(name)) > 64 {
		return Group{}, errors.New("分组名过长，最多 64 个字符")
	}

	// 先取出父级，重名检查要限定在同一父级内
	var parentID int64
	if err := s.db.QueryRow(
		`SELECT parent_id FROM account_groups WHERE id = ?`, id).Scan(&parentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Group{}, ErrNotFound
		}
		return Group{}, fmt.Errorf("读取分组失败：%w", err)
	}

	var conflict int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM account_groups WHERE parent_id = ? AND name = ? AND id != ?`,
		parentID, name, id).Scan(&conflict); err != nil {
		return Group{}, fmt.Errorf("检查分组重名失败：%w", err)
	}
	if conflict > 0 {
		return Group{}, ErrDuplicateGroup
	}

	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(
		`UPDATE account_groups SET name = ?, updated_at = ? WHERE id = ?`, name, now, id); err != nil {
		if isUniqueViolation(err) {
			return Group{}, ErrDuplicateGroup
		}
		return Group{}, fmt.Errorf("重命名分组失败：%w", err)
	}

	g, err := s.getGroup(id)
	if err != nil {
		return Group{}, err
	}
	return g, nil
}

// getGroup 读取单个分组（含计算出的深度）。
func (s *Store) getGroup(id int64) (Group, error) {
	var g Group
	var collapsed int
	if err := s.db.QueryRow(
		`SELECT id, name, parent_id, position, collapsed, created_at, updated_at
		 FROM account_groups WHERE id = ?`, id,
	).Scan(&g.ID, &g.Name, &g.ParentID, &g.Position, &collapsed,
		&g.CreatedAt, &g.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Group{}, ErrNotFound
		}
		return Group{}, fmt.Errorf("读取分组失败：%w", err)
	}
	g.Collapsed = collapsed != 0

	parents, err := s.groupParentMap()
	if err != nil {
		return Group{}, err
	}
	g.Depth = groupDepth(parents, g.ID)
	return g, nil
}

// MoveGroup 把分组移动到另一个父级下。newParentID 为 0 表示移到顶级。
//
// 两项必须校验的约束：
//  1. 不能移到自己的子孙下——那会形成一个环，该子树会从界面上消失；
//  2. 移动后整棵子树的层数不能超限。
func (s *Store) MoveGroup(id, newParentID int64) (Group, error) {
	parents, err := s.groupParentMap()
	if err != nil {
		return Group{}, err
	}
	if _, ok := parents[id]; !ok {
		return Group{}, ErrNotFound
	}

	if newParentID != 0 {
		if _, ok := parents[newParentID]; !ok {
			return Group{}, ErrNotFound
		}
		// 目标父级不能是被移动分组自己或它的子孙
		if newParentID == id || groupIsDescendant(parents, newParentID, id) {
			return Group{}, ErrGroupCycle
		}
	}

	// 子树的最大相对深度：被移动分组自身为 1 层
	subtreeDepth := groupSubtreeDepth(parents, id)
	newDepth := groupDepth(parents, newParentID) + subtreeDepth
	if newParentID == 0 {
		newDepth = subtreeDepth
	}
	if newDepth > GroupMaxDepth {
		return Group{}, ErrGroupTooDeep
	}

	now := time.Now().UTC().Format(time.RFC3339)
	// 移动到新父级时排在该父级末尾
	var maxPos sql.NullInt64
	if err := s.db.QueryRow(
		`SELECT MAX(position) FROM account_groups WHERE parent_id = ? AND id != ?`,
		newParentID, id).Scan(&maxPos); err != nil {
		return Group{}, fmt.Errorf("读取目标分组顺序失败：%w", err)
	}
	pos := int(maxPos.Int64) + 1

	if _, err := s.db.Exec(
		`UPDATE account_groups SET parent_id = ?, position = ?, updated_at = ? WHERE id = ?`,
		newParentID, pos, now, id); err != nil {
		return Group{}, fmt.Errorf("移动分组失败：%w", err)
	}

	return s.getGroup(id)
}

// groupIsDescendant 判断 candidate 是否是 ancestor 的子孙。
//
// 用于阻止「把父分组拖进自己的子分组」这类会形成环的操作。
// 同样带步数上限，避免脏数据里的环导致死循环。
func groupIsDescendant(parents map[int64]int64, candidate, ancestor int64) bool {
	cur := candidate
	for i := 0; i <= GroupMaxDepth+1; i++ {
		pid, ok := parents[cur]
		if !ok || pid == 0 {
			return false
		}
		if pid == ancestor {
			return true
		}
		cur = pid
	}
	return false
}

// groupSubtreeDepth 返回以 id 为根的子树层数（只有自己时为 1）。
func groupSubtreeDepth(parents map[int64]int64, id int64) int {
	// 先建反向索引：父 -> 子列表
	children := map[int64][]int64{}
	for child, parent := range parents {
		if parent != 0 {
			children[parent] = append(children[parent], child)
		}
	}

	var walk func(cur int64, depth int) int
	walk = func(cur int64, depth int) int {
		// 递归深度天然受限：树本身的深度不超过 GroupMaxDepth
		max := depth
		for _, c := range children[cur] {
			if d := walk(c, depth+1); d > max {
				max = d
			}
		}
		return max
	}
	return walk(id, 1)
}

// SetGroupCollapsed 保存折叠状态。
func (s *Store) SetGroupCollapsed(id int64, collapsed bool) error {
	now := time.Now().UTC().Format(time.RFC3339)
	v := 0
	if collapsed {
		v = 1
	}
	res, err := s.db.Exec(
		`UPDATE account_groups SET collapsed = ?, updated_at = ? WHERE id = ?`, v, now, id)
	if err != nil {
		return fmt.Errorf("保存折叠状态失败：%w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteGroup 删除分组。
//
// 两条「不连带破坏」的规则：
//   - 组内账户不删除，移回顶层（group_id = 0）；
//   - 子分组不删除，上提到被删分组的父级。
//
// 删除分组是整理动作，不应该连带删掉账户凭据或整棵子树——
// 后者在多层结构下尤其危险：删一个顶级分组会静默带走几十个子文件夹。
func (s *Store) DeleteGroup(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 取出父级，子分组要挂到它下面
	var parentID int64
	if err := tx.QueryRow(
		`SELECT parent_id FROM account_groups WHERE id = ?`, id).Scan(&parentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("读取分组失败：%w", err)
	}

	if _, err := tx.Exec(
		`UPDATE accounts SET group_id = 0 WHERE group_id = ?`, id); err != nil {
		return fmt.Errorf("移出分组失败：%w", err)
	}

	// 子分组上提一级。position 保持不变即可，
	// 它们在新的父级内仍按原来的相对顺序排列。
	if _, err := tx.Exec(
		`UPDATE account_groups SET parent_id = ? WHERE parent_id = ?`, parentID, id); err != nil {
		return fmt.Errorf("上提子分组失败：%w", err)
	}

	res, err := tx.Exec(`DELETE FROM account_groups WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("删除分组失败：%w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}

	return tx.Commit()
}

// ReorderAccounts 批量更新账户的分组与位置，用于拖拽排序。
//
// 一次性提交而不是逐条更新：拖拽会同时改变多个账户的 position，
// 分批写容易在中途失败时留下重复位置。
func (s *Store) ReorderAccounts(items []AccountOrder) error {
	if len(items) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC().Format(time.RFC3339)
	for _, it := range items {
		name := strings.TrimSpace(it.Name)
		if name == "" {
			continue
		}
		if _, err := tx.Exec(
			`UPDATE accounts SET group_id = ?, position = ?, updated_at = ? WHERE name = ?`,
			it.GroupID, it.Position, now, name); err != nil {
			return fmt.Errorf("更新 %s 的排序失败：%w", name, err)
		}
	}

	return tx.Commit()
}

// AccountOrder 是拖拽排序时提交的一项。
type AccountOrder struct {
	Name     string `json:"name"`
	GroupID  int64  `json:"groupId"`
	Position int    `json:"position"`
}
