package plugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/y001j/IoT_Gateway/internal/southbound"
)

var (
	ErrCommandEnvelope = errors.New("命令标识或有效期无效")
	ErrCommandExpired  = errors.New("命令已过期")
	ErrCommandConflict = errors.New("命令 ID 已用于不同请求")
	ErrCommandPending  = errors.New("命令已接收，结果尚未确认")
)

const maxCommandLifetime = 5 * time.Minute

type CommandEnvelope struct {
	CommandID string     `json:"command_id,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

var commandIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

func validateCommand(meta CommandEnvelope, actor southbound.WriteActor, adapter string, required bool) error {
	if meta.CommandID == "" && meta.ExpiresAt == nil && !required {
		return nil
	}
	if !commandIDPattern.MatchString(meta.CommandID) || meta.ExpiresAt == nil || meta.ExpiresAt.IsZero() || adapter == "" {
		return fmt.Errorf("%w: 需要 adapter、command_id 和 RFC3339 expires_at", ErrCommandEnvelope)
	}
	if actor.Source == "web" && (actor.UserID == "" || actor.AccountCreatedAt == "") {
		return ErrControlForbidden
	}
	return nil
}

func commandKey(rec ControlRecord) (string, []byte, error) {
	actor, err := json.Marshal([]string{rec.Actor.Source, rec.Actor.UserID, rec.Actor.AccountCreatedAt})
	if err != nil {
		return "", nil, err
	}
	body, err := json.Marshal(struct {
		DeviceIdentity
		Key       string
		Value     json.RawMessage
		ExpiresAt time.Time
	}{rec.DeviceIdentity, rec.Key, rec.Value, rec.ExpiresAt.UTC()})
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(body)
	return string(actor), sum[:], nil
}

// claimCommand 在一次事务内锁定命令 ID 并持久化待执行记录。
func (s *DeviceStore) claimCommand(ctx context.Context, rec *ControlRecord) (bool, error) {
	scope, fingerprint, err := commandKey(*rec)
	if err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var savedHash, savedRaw []byte
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT fingerprint, record, audit_id FROM device_command_keys WHERE scope = ? AND command_id = ?`,
		scope, rec.CommandID).Scan(&savedHash, &savedRaw, &id)
	switch {
	case err == nil:
		if !bytes.Equal(fingerprint, savedHash) {
			return false, ErrCommandConflict
		}
		var saved ControlRecord
		if err := json.Unmarshal(savedRaw, &saved); err != nil {
			return false, err
		}
		*rec = saved
		rec.ID, rec.Replayed = id, true
		if rec.Status == southbound.WritePending {
			if !time.Now().Before(*rec.ExpiresAt) {
				rec.Status = southbound.WriteUnknown
				rec.Detail = "原命令没有最终记录，请检查现场状态"
			}
			return true, ErrCommandPending
		}
		if rec.Error != "" {
			return true, errors.New(rec.Error)
		}
		return true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, err
	}
	now := time.Now()
	if !now.Before(*rec.ExpiresAt) {
		return false, ErrCommandExpired
	}
	if rec.ExpiresAt.Sub(now) > maxCommandLifetime {
		return false, fmt.Errorf("%w: 有效期不得超过 5 分钟", ErrCommandEnvelope)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM device_command_keys WHERE expires < ?", now.Add(-24*time.Hour).UnixMilli()); err != nil {
		return false, err
	}
	if err := beginControlRecord(ctx, tx, rec); err != nil {
		return false, err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO device_command_keys(scope,command_id,fingerprint,expires,audit_id,record)
		VALUES(?,?,?,?,?,?)`, scope, rec.CommandID, fingerprint, rec.ExpiresAt.UnixMilli(), rec.ID, raw); err != nil {
		return false, err
	}
	return false, tx.Commit()
}
