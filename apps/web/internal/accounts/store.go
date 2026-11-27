// Package accounts 提供 Cloudflare 账户凭据的存储。
//
// v2 起改用 SQLite 存储。原因：账户数上百时，纯文本文件的全量读写、
// 无回滚、无并发保护都会成为实际问题。
// 旧的 accounts.json 仍可一次性导入，见 MigrateFromFile。
package accounts

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 驱动，无需 CGO，交叉编译不受影响
)

// Account 是单个 Cloudflare 账户的凭据与识别信息。
type Account struct {
	ID        int64  `json:"-"`
	Name      string `json:"name"`
	Token     string `json:"token"`
	AccountID string `json:"account_id"`
	Note      string `json:"note"`
	// 备注：面向人的自由文本，用于记录"这个账户是干什么的"
	Remark string `json:"remark"`

	// Email 与 Username 是账户归属人的识别信息。
	//
	// 来源有两类，字段值本身不区分，但 EmailSource / UsernameSource 会记录它是
	// 自动拉取的还是手工填写的——自动解析可能失败或猜错，用户需要知道该不该信。
	//
	// 现实约束：cfat_ 账户级 token 无法访问 /user 端点（Cloudflare 返回 9109），
	// 因此真实邮箱只能从 /accounts/{id} 的 name 字段解析（形如 "xxx@yyy's Account"）。
	// 解析不到时允许手填，界面会标注来源。
	Email    string `json:"email"`
	Username string `json:"username"`
	// EmailSource / UsernameSource 取值：fetched（自动拉取）、manual（手工填写）、空（未知）
	EmailSource    string `json:"email_source"`
	UsernameSource string `json:"username_source"`

	// 时间戳由数据库维护，用于在界面上判断账户配置的新旧
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// 上次成功调用 Cloudflare 的时间，用于展示活跃度
	LastUsedAt string `json:"last_used_at"`
	// 身份信息上次成功拉取的时间（Cloudflare 侧）
	IdentityFetchedAt string `json:"identity_fetched_at"`

	// LoginEmail / LoginPassword 是 Cloudflare 控制台的登录凭据，明文保存。
	//
	// 用途仅限「本机备忘」：Cloudflare API 用不上账号密码，
	// 它只是方便你日后登录控制台时查一下。所以与 token 分开两个字段，
	// 避免被误当成 API 凭据使用。
	//
	// 安全边界（必须清楚）：
	//   - 明文存储，能读到数据库文件的人就能读到密码；
	//   - 界面上默认遮挡，需要点「显示」才展开；
	//   - 任何对外输出（列表、导出、日志）默认都不带它。
	LoginEmail    string `json:"login_email"`
	LoginPassword string `json:"login_password"`

	// GroupID 是所属分组，0 表示未分组（直接显示在侧边栏顶层）。
	GroupID int64 `json:"group_id"`
	// Position 是组内排序权重，越小越靠前
	Position int `json:"position"`
}

// 身份信息来源标记。
const (
	// SourceFetched 表示该字段由 Cloudflare 接口自动拉取
	SourceFetched = "fetched"
	// SourceManual 表示该字段由用户手工填写
	SourceManual = "manual"
)

// IsAccountToken 判断是否为账户级 token。
// cfat_ 由 Cloudflare 固定分配，绑定单一账户，无法通过 /accounts 探测 account_id。
func (a Account) IsAccountToken() bool {
	return strings.HasPrefix(a.Token, "cfat_")
}

// MaskToken 返回脱敏后的 token，用于任何对外展示或日志输出。
func MaskToken(token string) string {
	if token == "" {
		return "(空)"
	}
	if len(token) <= 12 {
		return "***"
	}
	return token[:8] + "…" + token[len(token)-4:]
}

// Store 是基于 SQLite 的账户存储。可在多协程与多进程间安全使用。
type Store struct {
	db   *sql.DB
	path string
}

// 建表语句。IF NOT EXISTS 保证重复调用安全。
const schemaSQL = `
CREATE TABLE IF NOT EXISTS accounts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    token      TEXT    NOT NULL,
    account_id TEXT    NOT NULL DEFAULT '',
    note        TEXT    NOT NULL DEFAULT '',
    remark      TEXT    NOT NULL DEFAULT '',
    last_used_at TEXT   NOT NULL DEFAULT '',
    -- Cloudflare 控制台的登录凭据（本机备忘用途，与 API token 无关）。
    -- 密码原样保存，因为它可能含首尾空格（例如 "----2qG9CujE"）。
    login_email    TEXT NOT NULL DEFAULT '',
    login_password TEXT NOT NULL DEFAULT '',
    -- 分组归属（0=未分组）与组内排序权重（越小越靠前）
    group_id    INTEGER NOT NULL DEFAULT 0,
    position    INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT    NOT NULL,
    updated_at  TEXT    NOT NULL
);
-- 名字唯一索引已由 UNIQUE 约束提供（NOCASE，忽略大小写）
CREATE INDEX IF NOT EXISTS idx_accounts_account_id ON accounts(account_id);
-- account_id 是跨表关联的稳定标识，必须唯一。
-- 用部分索引排除空串：空 account_id 的账户无法作为关联键，
-- 但历史数据里可能存在，加唯一约束会直接失败。
CREATE UNIQUE INDEX IF NOT EXISTS idx_accounts_account_id_unique
    ON accounts(account_id) WHERE account_id <> '';

-- R2 的 S3 兼容凭据。
--
-- 为什么单独一张表：R2 的 Access Key / Secret 属于 S3 协议体系，
-- 与 Cloudflare API Token 是两套完全独立的凭据，能做的事也不同
-- （S3 只能读写存储桶对象，不能调用 REST API）。
-- 混进 accounts 表会让「一行代表一个可操作账户」的语义变得含糊。
--
-- 按 account_id 而非 account.name 关联：账户改名后 R2 凭据不应失联。
CREATE TABLE IF NOT EXISTS r2_credentials (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id  TEXT    NOT NULL,
    access_key  TEXT    NOT NULL,
    secret_key  TEXT    NOT NULL,
    endpoint    TEXT    NOT NULL DEFAULT '',
    note        TEXT    NOT NULL DEFAULT '',
    created_at  TEXT    NOT NULL,
    updated_at  TEXT    NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_r2_account ON r2_credentials(account_id);

-- 账户分组（侧边栏里可折叠的目录）。
--
-- 支持多级嵌套，最多 GroupMaxDepth 层（见 groups.go）。
-- parent_id 为 0 表示顶级。
--
-- 为什么要限深度而不是无限嵌套：
-- 侧边栏宽度只有 288px，每多一层缩进就吃掉一部分可用宽度，
-- 超过 3 层后账户名与域名标签会被挤到看不清，层级反而失去意义。
--
-- 名称唯一性从「全局唯一」放宽为「同一父级下唯一」：
-- 多级结构下，「客户A/生产」与「客户B/生产」应当可以共存。
-- 这个约束由 idx_group_sibling 保证，原来的表级 UNIQUE 已移除。
CREATE TABLE IF NOT EXISTS account_groups (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL COLLATE NOCASE,
    -- 0 表示顶级分组
    parent_id  INTEGER NOT NULL DEFAULT 0,
    -- 排序权重，越小越靠前（同一父级内比较）
    position   INTEGER NOT NULL DEFAULT 0,
    -- 折叠状态存服务端，换浏览器/设备后保持一致
    collapsed  INTEGER NOT NULL DEFAULT 0,
    created_at TEXT    NOT NULL,
    updated_at TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_group_parent ON account_groups(parent_id);

-- 账户资源摘要的本地快照。
--
-- 为什么要持久化：摘要是「侧边栏一眼看清每个账户状态」的核心数据，
-- 但它每次都要打 4 次 Cloudflare API（账户信息/域名/Tunnel/举报）。
-- 只放内存的话，服务重启后必须重新拉完才能显示，账户多时侧边栏会空白很久。
-- 存一份快照，重启后立即有数据可渲染，再后台刷新。
--
-- 关联键是 account_id（Cloudflare 分配，账户改名不变）。
--
-- 早期版本用 name 作主键，账户改名后快照就失联了；
-- 改用 account_id 后改名不影响，name 只作为冗余展示字段保留。
-- 老库由 ensureSummarySchema 负责迁移（重建表并搬数据）。
CREATE TABLE IF NOT EXISTS account_summaries (
    account_id      TEXT    PRIMARY KEY COLLATE NOCASE,
    -- 冗余保留账户名：日志与界面直接读它，省得再回查 accounts 表
    name            TEXT    NOT NULL DEFAULT '' COLLATE NOCASE,
    -- 完整摘要的 JSON（与 accountSummaryView 同构）
    payload         TEXT    NOT NULL,
    -- 快照生成时间，前端据此显示「数据有多旧」
    fetched_at      TEXT    NOT NULL,
    -- 各数据源各自的成功/失败情况已在 payload 里，
    -- 这一列只标记「这份快照是否完整可用」
    ok              INTEGER NOT NULL DEFAULT 0
);

-- 账户摘要的历史记录（每次抓取追加一条）。
--
-- 与 account_summaries 的分工：
--   account_summaries        只留最新一份，供侧边栏毫秒级渲染
--   account_snapshot_history 追加保存每一次抓取，供「和历史比」
--
-- 分开存而不是给摘要表加列：最新快照是「读多写一」，
-- 历史是「写多读少」，混在一起会让最高频的读取路径受历史规模影响。
CREATE TABLE IF NOT EXISTS account_snapshot_history (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id   TEXT    NOT NULL DEFAULT '' COLLATE NOCASE,
    account_name TEXT    NOT NULL DEFAULT '' COLLATE NOCASE,
    payload      TEXT    NOT NULL,
    fetched_at   TEXT    NOT NULL,
    ok           INTEGER NOT NULL DEFAULT 0,
    -- trigger 记录这次抓取是手工刷新还是后台巡检，
    -- 便于回看历史时区分「用户主动查的」与「系统自己扫的」
    trigger      TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_snapshot_history_account
    ON account_snapshot_history(account_id, id DESC);

-- 举报快照（每条举报一行）。
--
-- 为什么要持久化：巡检靠「与上一轮比对」发现新举报。
-- 只放内存的话，服务重启后基线为空，重启期间的举报要么漏报、
-- 要么在首轮被当成「全新」而把存量全刷一遍。
-- 落库后基线跨重启延续，重启不再产生静默期或重复告警。
--
-- 主键用 (account_id, report_id)：account_id 是稳定标识，账户改名不会失联。
-- account_name 保留为冗余展示字段（日志与界面直接读取），不参与关联。
CREATE TABLE IF NOT EXISTS abuse_snapshots (
    account_id       TEXT    NOT NULL DEFAULT '',
    account_name     TEXT    NOT NULL COLLATE NOCASE,
    report_id        TEXT    NOT NULL,
    domain           TEXT    NOT NULL DEFAULT '',
    type             TEXT    NOT NULL DEFAULT '',
    status           TEXT    NOT NULL DEFAULT '',
    -- 举报发生时间（Cloudflare 返回的 cdate）
    created_at       TEXT    NOT NULL DEFAULT '',
    -- 本条记录的「上次看到」时间，用于判断快照新鲜度与做清理
    seen_at          TEXT    NOT NULL DEFAULT '',
    -- 首次发现时间。首页据此区分「新举报」与「历史存量」
    first_seen_at    TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (account_id, report_id)
);
CREATE INDEX IF NOT EXISTS idx_abuse_snapshots_seen ON abuse_snapshots(seen_at);
CREATE INDEX IF NOT EXISTS idx_abuse_snapshots_account ON abuse_snapshots(account_name);

-- 邮件通知配置。单行表（id 恒为 1），不做多套配置：
-- 这是单人自用工具，一个发信账号够了；多套配置会让「用哪个发」变成需要解释的问题。
--
-- 密码明文存储，与 r2_credentials 的处理方式一致：
-- 数据库文件权限已收紧为 0600，且服务只监听本机/内网。
-- 若要支持加密，需要一个主密钥，而主密钥又得存在同一台机器上，
-- 安全收益有限——这点在 README 中已说明。
CREATE TABLE IF NOT EXISTS mail_settings (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    enabled      INTEGER NOT NULL DEFAULT 0,
    host         TEXT    NOT NULL DEFAULT '',
    port         INTEGER NOT NULL DEFAULT 465,
    username     TEXT    NOT NULL DEFAULT '',
    password     TEXT    NOT NULL DEFAULT '',
    -- from_addr 为空时回退到 username，多数邮件服务要求两者一致
    from_addr    TEXT    NOT NULL DEFAULT '',
    to_addrs     TEXT    NOT NULL DEFAULT '',
    -- tls_mode: ssl（465 直连 TLS）/ starttls（587 升级）/ none（内网中继）
    tls_mode     TEXT    NOT NULL DEFAULT 'ssl',
    updated_at   TEXT    NOT NULL DEFAULT ''
);
`

// Open 打开或创建数据库，并确保表结构就绪。
func Open(path string) (*Store, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败：%w", err)
	}

	// WAL 模式让读不阻塞写，适合「一个管理界面 + 若干 MCP 客户端」的场景。
	// busy_timeout 避免并发写时报 database is locked。
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败：%w", err)
	}

	// 单文件数据库配合 WAL 时，连接数过多反而增加锁竞争
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	// 分组表结构升级必须在执行 schemaSQL 之前。
	//
	// 原因：schemaSQL 里的 account_groups 是「多级 + 同级唯一」的新定义，
	// 而老库里已存在单层结构的同名表，CREATE TABLE IF NOT EXISTS 会直接跳过。
	// 若不先迁移，后续按 parent_id 查询会报「无此列」。
	if err := migrateGroupsToHierarchy(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	// 按 account_id 关联的迁移必须在 schemaSQL 之前完成。
	//
	// 原因：老库里 abuse_snapshots 的主键是 (account_name, report_id)，
	// account_summaries 的主键是 name。schemaSQL 里的新定义带 account_id 主键，
	// 但 CREATE TABLE IF NOT EXISTS 对已存在的表会静默跳过，
	// 结果就是「表还在用旧主键，代码却按新列查询」。必须先重建这些表。
	if err := migrateToAccountID(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("初始化表结构失败：%w", err)
	}

	// 老库补列。SQLite 的 ADD COLUMN 不支持 IF NOT EXISTS，
	// 所以先查现有列再决定是否添加，重复执行安全。
	if err := ensureColumns(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	restrictFile(path)
	return &Store{db: db, path: path}, nil
}

// ensureColumns 为老版本数据库补上新增的列。
//
// SQLite 的 ALTER TABLE ADD COLUMN 没有 IF NOT EXISTS 子句，
// 所以先查 PRAGMA table_info 看列是否已存在，再决定是否添加。
func ensureColumns(db *sql.DB) error {
	// 需要确保存在的列：列名 -> 带默认值的定义
	wanted := []struct {
		name string
		def  string
	}{
		{"note", "TEXT NOT NULL DEFAULT ''"},
		{"remark", "TEXT NOT NULL DEFAULT ''"},
		{"last_used_at", "TEXT NOT NULL DEFAULT ''"},
		// 身份信息：邮箱、用户名及其来源标记（fetched / manual / 空）
		{"email", "TEXT NOT NULL DEFAULT ''"},
		{"username", "TEXT NOT NULL DEFAULT ''"},
		{"email_source", "TEXT NOT NULL DEFAULT ''"},
		{"username_source", "TEXT NOT NULL DEFAULT ''"},
		{"identity_fetched_at", "TEXT NOT NULL DEFAULT ''"},
		// Cloudflare 控制台的登录凭据（本机备忘，明文）。
		// 漏掉这两列会让老库升级后 INSERT 直接报
		// "table accounts has no column named login_email"。
		{"login_email", "TEXT NOT NULL DEFAULT ''"},
		{"login_password", "TEXT NOT NULL DEFAULT ''"},
		// 分组与排序
		{"group_id", "INTEGER NOT NULL DEFAULT 0"},
		{"position", "INTEGER NOT NULL DEFAULT 0"},
	}

	rows, err := db.Query(`PRAGMA table_info(accounts)`)
	if err != nil {
		return fmt.Errorf("读取表结构失败：%w", err)
	}
	existing := map[string]bool{}
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notnull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
			_ = rows.Close()
			return fmt.Errorf("解析表结构失败：%w", err)
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("读取表结构失败：%w", err)
	}
	_ = rows.Close()

	for _, col := range wanted {
		if existing[col.name] {
			continue
		}
		stmt := "ALTER TABLE accounts ADD COLUMN " + col.name + " " + col.def
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("为 accounts 表添加列 %s 失败：%w", col.name, err)
		}
	}
	return nil
}

// Close 关闭数据库连接。
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path 返回数据库文件路径，便于在错误信息中提示。
func (s *Store) Path() string {
	return s.path
}

// accountColumns 是所有查询共用的列清单。
//
// 集中一处，避免多个 SELECT/Scan 的列顺序不一致导致错位赋值。
// 这里的顺序必须与 scanAccount 的 &a.XXX 顺序严格一致。
//
// 注意：这些列必须与 Account 结构体的全部字段对应。
// 曾经漏掉 group_id / position / login_* 四列，
// 数据其实已经写进库（UPDATE 影响 1 行），但查询取不到，
// 表现为「拖拽排序保存后再刷新顺序复原」「登录密码显示未保存」——
// 这类 bug 最难查，因为写入与插入都是成功的。
const accountColumns = `id, name, token, account_id, note, remark,
	email, username, email_source, username_source, identity_fetched_at,
	login_email, login_password, group_id, position,
	created_at, updated_at, last_used_at`

// scanAccount 按 accountColumns 的顺序把一行扫描进 Account。
func scanAccount(row interface{ Scan(...any) error }, a *Account) error {
	return row.Scan(&a.ID, &a.Name, &a.Token, &a.AccountID, &a.Note, &a.Remark,
		&a.Email, &a.Username, &a.EmailSource, &a.UsernameSource, &a.IdentityFetchedAt,
		&a.LoginEmail, &a.LoginPassword, &a.GroupID, &a.Position,
		&a.CreatedAt, &a.UpdatedAt, &a.LastUsedAt)
}

// Load 返回全部账户，按名称排序。
func (s *Store) Load() ([]Account, error) {
	rows, err := s.db.Query(`SELECT ` + accountColumns + ` FROM accounts ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("查询账户失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	var list []Account
	for rows.Next() {
		var a Account
		if err := scanAccount(rows, &a); err != nil {
			return nil, fmt.Errorf("读取账户行失败：%w", err)
		}
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历账户失败：%w", err)
	}
	return list, nil
}

// Get 按名称或 account_id 查找账户。
func (s *Store) Get(selector string) (Account, bool, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return Account{}, false, nil
	}

	var a Account
	// 先按名称（忽略大小写）查，再按 account_id 查
	err := scanAccount(s.db.QueryRow(
		`SELECT `+accountColumns+` FROM accounts WHERE name = ?`,
		selector,
	), &a)
	if err == nil {
		return a, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Account{}, false, fmt.Errorf("查询账户失败：%w", err)
	}

	err = scanAccount(s.db.QueryRow(
		`SELECT `+accountColumns+` FROM accounts
		 WHERE account_id = ? AND account_id != ''`,
		selector,
	), &a)
	if err == nil {
		return a, true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, false, nil
	}
	return Account{}, false, fmt.Errorf("查询账户失败：%w", err)
}

// Create 新增账户。名称冲突时返回 ErrDuplicateName。
func (s *Store) Create(a Account) (Account, error) {
	name := strings.TrimSpace(a.Name)
	if name == "" {
		return Account{}, errors.New("账户名不能为空")
	}
	if strings.TrimSpace(a.Token) == "" {
		return Account{}, errors.New("token 不能为空")
	}

	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(
		`INSERT INTO accounts
		 (name, token, account_id, note, remark, email, username, email_source, username_source,
		  login_email, login_password, group_id, position, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		name, strings.TrimSpace(a.Token), strings.TrimSpace(a.AccountID),
		strings.TrimSpace(a.Note), strings.TrimSpace(a.Remark),
		strings.TrimSpace(a.Email), strings.TrimSpace(a.Username),
		strings.TrimSpace(a.EmailSource), strings.TrimSpace(a.UsernameSource),
		strings.TrimSpace(a.LoginEmail), a.LoginPassword,
		a.GroupID, a.Position,
		now, now,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return Account{}, ErrDuplicateName
		}
		return Account{}, fmt.Errorf("插入账户失败：%w", err)
	}

	id, _ := res.LastInsertId()
	return Account{
		ID: id, Name: name, Token: strings.TrimSpace(a.Token),
		AccountID: strings.TrimSpace(a.AccountID), Note: strings.TrimSpace(a.Note),
		Remark: strings.TrimSpace(a.Remark),
		Email:  strings.TrimSpace(a.Email), Username: strings.TrimSpace(a.Username),
		EmailSource:    strings.TrimSpace(a.EmailSource),
		UsernameSource: strings.TrimSpace(a.UsernameSource),
		LoginEmail:     strings.TrimSpace(a.LoginEmail),
		// 密码原样保存：它可能含首尾空格，TrimSpace 会破坏它
		LoginPassword: a.LoginPassword,
		GroupID:       a.GroupID,
		Position:      a.Position,
		CreatedAt:     now, UpdatedAt: now,
	}, nil
}

// Update 修改账户。只更新非 nil 字段。
// 返回更新后的账户；名称冲突时返回 ErrDuplicateName，找不到时返回 ErrNotFound。
func (s *Store) Update(name string, patch Patch) (Account, error) {
	cur, ok, err := s.Get(name)
	if err != nil {
		return Account{}, err
	}
	if !ok {
		return Account{}, ErrNotFound
	}

	sets := make([]string, 0, 5)
	args := make([]any, 0, 6)

	if patch.Name != nil {
		newName := strings.TrimSpace(*patch.Name)
		if newName == "" {
			return Account{}, errors.New("账户名不能为空")
		}
		sets = append(sets, "name = ?")
		args = append(args, newName)
		cur.Name = newName
	}
	if patch.Token != nil {
		tok := strings.TrimSpace(*patch.Token)
		if tok == "" {
			return Account{}, errors.New("token 不能为空")
		}
		sets = append(sets, "token = ?")
		args = append(args, tok)
		cur.Token = tok
	}
	if patch.AccountID != nil {
		v := strings.TrimSpace(*patch.AccountID)
		sets = append(sets, "account_id = ?")
		args = append(args, v)
		cur.AccountID = v
	}
	if patch.Note != nil {
		v := strings.TrimSpace(*patch.Note)
		sets = append(sets, "note = ?")
		args = append(args, v)
		cur.Note = v
	}
	if patch.Remark != nil {
		v := strings.TrimSpace(*patch.Remark)
		sets = append(sets, "remark = ?")
		args = append(args, v)
		cur.Remark = v
	}
	// 邮箱与用户名：手工修改时把来源标记为 manual，
	// 否则下次自动拉取会把用户填的值覆盖掉。
	if patch.Email != nil {
		v := strings.TrimSpace(*patch.Email)
		sets = append(sets, "email = ?", "email_source = ?")
		args = append(args, v, SourceManual)
		cur.Email = v
		cur.EmailSource = SourceManual
	}
	if patch.Username != nil {
		v := strings.TrimSpace(*patch.Username)
		sets = append(sets, "username = ?", "username_source = ?")
		args = append(args, v, SourceManual)
		cur.Username = v
		cur.UsernameSource = SourceManual
	}
	// 控制台登录凭据（明文备忘）。
	// 密码不做 TrimSpace：前后空格可能是密码的一部分。
	if patch.LoginEmail != nil {
		v := strings.TrimSpace(*patch.LoginEmail)
		sets = append(sets, "login_email = ?")
		args = append(args, v)
		cur.LoginEmail = v
	}
	if patch.LoginPassword != nil {
		sets = append(sets, "login_password = ?")
		args = append(args, *patch.LoginPassword)
		cur.LoginPassword = *patch.LoginPassword
	}
	// 分组归属与排序（拖拽改动的就是这两个）
	if patch.GroupID != nil {
		sets = append(sets, "group_id = ?")
		args = append(args, *patch.GroupID)
		cur.GroupID = *patch.GroupID
	}
	if patch.Position != nil {
		sets = append(sets, "position = ?")
		args = append(args, *patch.Position)
		cur.Position = *patch.Position
	}
	// 自动拉取的身份信息。
	// 只覆盖「空值」或「此前也是拉取的」字段——用户手填过的值更可信，不能被机器覆盖。
	if patch.Identity != nil {
		ip := patch.Identity
		if v := strings.TrimSpace(ip.Email); v != "" && cur.EmailSource != SourceManual {
			sets = append(sets, "email = ?", "email_source = ?")
			args = append(args, v, SourceFetched)
			cur.Email = v
			cur.EmailSource = SourceFetched
		}
		if v := strings.TrimSpace(ip.Username); v != "" && cur.UsernameSource != SourceManual {
			sets = append(sets, "username = ?", "username_source = ?")
			args = append(args, v, SourceFetched)
			cur.Username = v
			cur.UsernameSource = SourceFetched
		}
		if ip.FetchedAt != "" {
			sets = append(sets, "identity_fetched_at = ?")
			args = append(args, ip.FetchedAt)
			cur.IdentityFetchedAt = ip.FetchedAt
		}
	}

	if len(sets) == 0 {
		return cur, nil // 没有要改的字段
	}

	sets = append(sets, "updated_at = ?")
	now := time.Now().UTC().Format(time.RFC3339)
	args = append(args, now)
	args = append(args, cur.ID)

	query := "UPDATE accounts SET " + strings.Join(sets, ", ") + " WHERE id = ?"
	if _, err := s.db.Exec(query, args...); err != nil {
		if isUniqueViolation(err) {
			return Account{}, ErrDuplicateName
		}
		return Account{}, fmt.Errorf("更新账户失败：%w", err)
	}
	// 返回体也带上新时间戳，避免调用方读到旧的 updated_at
	cur.UpdatedAt = now
	return cur, nil
}

// Delete 删除账户。找不到时返回 ErrNotFound，
// 删除后若表为空则返回 ErrLastAccount 并回滚。
func (s *Store) Delete(name string) (Account, error) {
	cur, ok, err := s.Get(name)
	if err != nil {
		return Account{}, err
	}
	if !ok {
		return Account{}, ErrNotFound
	}

	// 用事务保证「检查数量 + 删除」的原子性
	tx, err := s.db.Begin()
	if err != nil {
		return Account{}, fmt.Errorf("开启事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM accounts`).Scan(&count); err != nil {
		return Account{}, fmt.Errorf("统计账户数失败：%w", err)
	}
	if count <= 1 {
		return Account{}, ErrLastAccount
	}

	if _, err := tx.Exec(`DELETE FROM accounts WHERE id = ?`, cur.ID); err != nil {
		return Account{}, fmt.Errorf("删除账户失败：%w", err)
	}
	// 一并清掉该账户的 R2 凭据，避免留下再也关联不上的孤儿行
	if err := deleteR2ForAccount(tx, cur.AccountID); err != nil {
		return Account{}, err
	}
	// 摘要与举报快照同样要清：它们以 account_id 为键，
	// 留着的话重建同 account_id 的账户会命中旧数据，把不存在的举报当现状展示。
	if err := deleteSummaryTx(tx, cur.AccountID); err != nil {
		return Account{}, err
	}
	if err := deleteAbuseSnapshotsTx(tx, cur.AccountID); err != nil {
		return Account{}, err
	}
	if err := deleteSnapshotHistoryTx(tx, cur.AccountID); err != nil {
		return Account{}, err
	}
	if err := tx.Commit(); err != nil {
		return Account{}, fmt.Errorf("提交事务失败：%w", err)
	}
	return cur, nil
}

// Count 返回账户总数。
func (s *Store) Count() (int, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM accounts`).Scan(&n); err != nil {
		return 0, fmt.Errorf("统计账户数失败：%w", err)
	}
	return n, nil
}

// Patch 描述一次部分更新。nil 表示不改该字段。
type Patch struct {
	// Remark 是面向人的备注，可与 Note 分开维护：
	// Note 记录账户来源，Remark 记录当前用途，便于快速切换。
	Remark *string
	Name      *string
	Token     *string
	AccountID *string
	Note      *string
	// Email / Username 为手工填写时，来源标记会自动设为 manual，
	// 从而不会被后续自动拉取覆盖。
	Email    *string
	Username *string
	// LoginEmail / LoginPassword 是 Cloudflare 控制台登录凭据（明文备忘）。
	// 与 email/username 分开：后者是身份标识（用于展示），
	// 前者是可以直接用来登录控制台的账号密码。
	LoginEmail    *string
	LoginPassword *string
	// GroupID 非 nil 时把账户移入该分组；0 表示移回顶层（取消分组）
	GroupID *int64
	// Position 非 nil 时更新组内排序
	Position *int
	// Identity 用于自动拉取后写入，会同时设置来源为 fetched 与拉取时间。
	// 与 Email/Username 分开，是为了让「用户手填」和「系统拉取」两条路径互不干扰。
	Identity *IdentityPatch
}

// IdentityPatch 是自动拉取到的身份信息。
type IdentityPatch struct {
	Email    string
	Username string
	// FetchedAt 是本次拉取时间（RFC3339）
	FetchedAt string
}

// 存储层的语义错误，供上层映射成 HTTP 状态码。
var (
	ErrDuplicateName = errors.New("账户名已存在")
	ErrNotFound      = errors.New("不存在该账户")
	ErrLastAccount   = errors.New("至少保留一个账户")
)

// isUniqueViolation 判断是否为唯一约束冲突。
// modernc.org/sqlite 的错误信息里含 "UNIQUE constraint failed"。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "constraint failed: UNIQUE")
}
