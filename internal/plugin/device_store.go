package plugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/y001j/iot-gateway/internal/southbound"
	_ "modernc.org/sqlite"
)

var ErrControlUnavailable = errors.New("设备控制记录暂不可用")
var ErrDeviceProfileConflict = errors.New("设备台账已被其他操作修改，请重新加载")
var ErrDeviceDeleted = errors.New("设备已从设备管理移除")
var ErrControlForbidden = errors.New("当前账号未获授权控制此点位")

type DeviceMetadata struct {
	Name     string `json:"name"`
	Location string `json:"location"`
	Group    string `json:"group"`
	Notes    string `json:"notes"`
}

type DeviceGrant struct {
	AccountCreatedAt string   `json:"account_created_at,omitempty"`
	UserID           string   `json:"user_id"`
	Keys             []string `json:"keys"` // 空列表授权整台设备
}

type DeviceRegistration struct {
	Revision   int64 `json:"revision"`
	Registered bool  `json:"registered,omitempty"`
	Deleted    bool  `json:"deleted,omitempty"`
	DeviceMetadata
}

type DeviceProfile struct {
	DeviceRegistration
	Grants []DeviceGrant `json:"grants"`
}

type ControlRecord struct {
	CommandEnvelope
	Replayed bool  `json:"replayed,omitempty"`
	ID       int64 `json:"id"`
	DeviceIdentity
	Key         string                `json:"key"`
	ValueText   string                `json:"value_text,omitempty"`
	Value       json.RawMessage       `json:"value"`
	StartedAt   time.Time             `json:"started_at"`
	CompletedAt *time.Time            `json:"completed_at,omitempty"`
	Actor       southbound.WriteActor `json:"actor"`
	southbound.WriteResult
	Error string `json:"error,omitempty"`
}

type ControlRecordFilter struct {
	DeviceIdentity
	Source           string
	UserID           string
	AccountCreatedAt string
	From, To         time.Time
	Offset, Limit    int
}

type DeviceStore struct {
	db                    *sql.DB
	controlSuspendedUntil time.Time
}

const deviceDBName = "devices.db"
const controlSuspensionName = "control-suspended-until"

// regularStoreEntry 拒绝 SQLite 及暂停标记上的符号链接和特殊文件。
func regularStoreEntry(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("设备数据文件 %s 必须是普通文件", name)
	}
	return nil
}

func readControlSuspension(root *os.Root) (time.Time, error) {
	if err := regularStoreEntry(root, controlSuspensionName); err != nil {
		return time.Time{}, err
	}
	marker, err := root.Open(controlSuspensionName)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	defer marker.Close()
	raw, err := io.ReadAll(io.LimitReader(marker, 65))
	if err != nil {
		return time.Time{}, err
	}
	until, parseErr := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if parseErr != nil || until < 0 || len(raw) > 64 {
		return time.Time{}, errors.New("控制暂停标记无效")
	}
	return time.Unix(until, 0), nil
}

func OpenDeviceStore(dir string) (*DeviceStore, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	suspendedUntil, err := readControlSuspension(root)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{deviceDBName, deviceDBName + "-journal", deviceDBName + "-wal", deviceDBName + "-shm"} {
		if err := regularStoreEntry(root, name); err != nil {
			return nil, err
		}
	}
	f, err := root.OpenFile(deviceDBName, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	// SQLite 需要路径以便打开同目录的日志文件。数据目录由服务启动配置指定。
	db, err := sql.Open("sqlite", filepath.Join(dir, deviceDBName))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		PRAGMA busy_timeout = 3000;
		CREATE TABLE IF NOT EXISTS device_profiles (
			adapter TEXT NOT NULL, device_id TEXT NOT NULL, profile BLOB NOT NULL,
			PRIMARY KEY (adapter, device_id)
		);
		CREATE TABLE IF NOT EXISTS device_commands (
			id INTEGER PRIMARY KEY AUTOINCREMENT, adapter TEXT NOT NULL, device_id TEXT NOT NULL,
			source TEXT NOT NULL, started INTEGER NOT NULL, record BLOB NOT NULL
		);
		CREATE TABLE IF NOT EXISTS device_command_keys (
			scope TEXT NOT NULL, command_id TEXT NOT NULL, fingerprint BLOB NOT NULL,
			expires INTEGER NOT NULL, audit_id INTEGER NOT NULL, record BLOB NOT NULL,
			PRIMARY KEY (scope, command_id)
		);
		CREATE INDEX IF NOT EXISTS device_command_keys_expiry ON device_command_keys(expires);
		CREATE INDEX IF NOT EXISTS device_commands_target ON device_commands(adapter, device_id, id);
		CREATE INDEX IF NOT EXISTS device_commands_source ON device_commands(source, id);
		CREATE TRIGGER IF NOT EXISTS trim_device_commands AFTER INSERT ON device_commands BEGIN
			DELETE FROM device_commands WHERE id <= NEW.id - 10000;
		END;
	`)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &DeviceStore{db: db, controlSuspendedUntil: suspendedUntil}, nil
}

func (s *DeviceStore) Close() error { return s.db.Close() }

func (m *Manager) ConfigureDeviceStore(store *DeviceStore) {
	m.deviceStore = store
	m.deviceStoreRequired = true
}

func (m *Manager) CloseDeviceStore() error {
	if m.deviceStore == nil {
		return nil
	}
	return m.deviceStore.Close()
}

func (m *Manager) DeviceProfile(ctx context.Context, id DeviceIdentity) (DeviceProfile, error) {
	profile := DeviceProfile{Grants: []DeviceGrant{}}
	if m.deviceStore == nil {
		return profile, ErrControlUnavailable
	}
	var raw []byte
	err := m.deviceStore.db.QueryRowContext(ctx, "SELECT profile FROM device_profiles WHERE adapter = ? AND device_id = ?", id.Adapter, id.DeviceID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return profile, nil
	}
	if err != nil {
		return profile, err
	}
	err = json.Unmarshal(raw, &profile)
	return profile, err
}

func (m *Manager) DeviceRegistrations(ctx context.Context) (map[DeviceIdentity]DeviceRegistration, error) {
	if m.deviceStore == nil {
		return nil, ErrControlUnavailable
	}
	rows, err := m.deviceStore.db.QueryContext(ctx, "SELECT adapter, device_id, profile FROM device_profiles")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[DeviceIdentity]DeviceRegistration)
	for rows.Next() {
		var id DeviceIdentity
		var raw []byte
		if err := rows.Scan(&id.Adapter, &id.DeviceID, &raw); err != nil {
			return nil, err
		}
		var metadata DeviceRegistration
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, err
		}
		out[id] = metadata
	}
	return out, rows.Err()
}

func (m *Manager) SaveDeviceProfile(ctx context.Context, id DeviceIdentity, profile DeviceProfile) (DeviceProfile, error) {
	if m.deviceStore == nil {
		return profile, ErrControlUnavailable
	}
	previous := profile.Revision
	profile.Revision++
	raw, err := json.Marshal(profile)
	if err != nil {
		return profile, err
	}
	var result sql.Result
	if previous == 0 {
		result, err = m.deviceStore.db.ExecContext(ctx, `INSERT INTO device_profiles (adapter, device_id, profile)
			VALUES (?, ?, ?) ON CONFLICT(adapter, device_id) DO NOTHING`, id.Adapter, id.DeviceID, raw)
	} else {
		result, err = m.deviceStore.db.ExecContext(ctx, `UPDATE device_profiles SET profile = ?
			WHERE adapter = ? AND device_id = ? AND json_extract(CAST(profile AS TEXT), '$.revision') = ?`,
			raw, id.Adapter, id.DeviceID, previous)
	}
	if err != nil {
		return profile, err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return profile, ErrDeviceProfileConflict
	}
	return profile, err
}

func (p DeviceProfile) Allows(userID, accountCreatedAt, key string) bool {
	for _, grant := range p.Grants {
		if userID != "" && accountCreatedAt != "" && grant.UserID == userID && grant.AccountCreatedAt == accountCreatedAt && (len(grant.Keys) == 0 || slices.Contains(grant.Keys, key)) {
			return true
		}
	}
	return false
}

func (m *Manager) checkControlAccess(ctx context.Context, actor southbound.WriteActor, id DeviceIdentity, key string) error {
	if actor.Source != "web" {
		return nil
	}
	admin := actor.Role == "admin" || actor.Role == "administrator"
	if !admin && actor.Role != "operator" && actor.Role != southbound.ControlAccountRole {
		return ErrControlForbidden
	}
	profile, err := m.DeviceProfile(ctx, id)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrControlUnavailable, err)
	}
	if profile.Deleted {
		return ErrDeviceDeleted
	}
	if !admin && !profile.Allows(actor.UserID, actor.AccountCreatedAt, key) {
		return ErrControlForbidden
	}
	return nil
}

type recordExecutor interface {
	ExecContext(context.Context, string, ...interface{}) (sql.Result, error)
}

func (s *DeviceStore) begin(ctx context.Context, rec *ControlRecord) error {
	return beginControlRecord(ctx, s.db, rec)
}

func beginControlRecord(ctx context.Context, db recordExecutor, rec *ControlRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, `INSERT INTO device_commands(adapter,device_id,source,started,record)
		VALUES(?,?,?,?,?)`, rec.Adapter, rec.DeviceID, rec.Actor.Source, rec.StartedAt.UnixMilli(), raw)
	if err != nil {
		return err
	}
	rec.ID, err = result.LastInsertId()
	return err
}

func (s *DeviceStore) finish(ctx context.Context, rec ControlRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if rec.CommandID == "" {
		_, err = s.db.ExecContext(ctx, "UPDATE device_commands SET adapter = ?, record = ? WHERE id = ?", rec.Adapter, raw, rec.ID)
		return err
	}
	scope, _, err := commandKey(rec)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "UPDATE device_commands SET record = ? WHERE id = ?", raw, rec.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE device_command_keys SET record = ? WHERE scope = ? AND command_id = ?", raw, scope, rec.CommandID); err != nil {
		return err
	}
	return tx.Commit()
}

func (m *Manager) ControlRecords(ctx context.Context, f ControlRecordFilter) ([]ControlRecord, error) {
	if m.deviceStore == nil {
		return nil, ErrControlUnavailable
	}
	query := "SELECT id, record FROM device_commands WHERE 1=1"
	args := make([]interface{}, 0, 7)
	for _, filter := range []struct{ clause, value string }{
		{" AND adapter = ?", f.Adapter}, {" AND device_id = ?", f.DeviceID}, {" AND source = ?", f.Source},
	} {
		if filter.value != "" {
			query += filter.clause
			args = append(args, filter.value)
		}
	}
	if f.UserID != "" {
		query += " AND source = 'web' AND json_extract(CAST(record AS TEXT), '$.actor.user_id') = ?" +
			" AND json_extract(CAST(record AS TEXT), '$.actor.account_created_at') = ?"
		args = append(args, f.UserID, f.AccountCreatedAt)
	}
	if !f.From.IsZero() {
		query += " AND started >= ?"
		args = append(args, f.From.UnixMilli())
	}
	if !f.To.IsZero() {
		query += " AND started <= ?"
		args = append(args, f.To.UnixMilli())
	}
	query += " ORDER BY id DESC LIMIT ? OFFSET ?"
	args = append(args, f.Limit, f.Offset)
	rows, err := m.deviceStore.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ControlRecord, 0)
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var rec ControlRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return nil, err
		}
		rec.ID = id
		if rec.Status == southbound.WritePending && time.Since(rec.StartedAt) > 2*time.Minute {
			rec.Status = southbound.WriteUnknown
			rec.Detail = "命令已记录，未取得最终结果"
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
