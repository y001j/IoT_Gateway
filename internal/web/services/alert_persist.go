package services

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/y001j/IoT_Gateway/v3/internal/web/models"
)

// 告警服务持久化的记录类型
const (
	recordKindAlert     = "alert"
	recordKindChannel   = "channel"
	recordKindAlertRule = "alert_rule"
)

// RecordOp 一条记录的写入或删除（Data 为 nil 表示删除）
type RecordOp struct {
	Kind      string
	ID        string
	Data      []byte
	UpdatedAt time.Time
}

// AlertRecordStore 告警、通知渠道、告警规则的持久化（SQLiteStore 实现）。
// 以前这些数据只在内存中，网关重启后全部丢失，通知渠道每次都要重新配置
type AlertRecordStore interface {
	// LoadRecords 按更新时间倒序返回某类记录，limit<=0 表示全部
	LoadRecords(kind string, limit int) ([][]byte, error)
	// SaveRecords 在一个事务中执行一批写入/删除
	SaveRecords(ops []RecordOp) error
}

// alertFlushInterval 告警批量写入数据库的间隔。告警风暴时同一告警的多次合并只写一次
const alertFlushInterval = time.Second

// alertFlushThreshold 待写入的告警达到这个数量时立即写入
const alertFlushThreshold = 500

// initAlertRecordTable 创建告警记录表（SQLiteStore.initDatabase 调用）
func (s *SQLiteStore) initAlertRecordTable() error {
	_, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS alert_records (
			kind TEXT NOT NULL,
			id TEXT NOT NULL,
			updated_at INTEGER NOT NULL,
			data TEXT NOT NULL,
			PRIMARY KEY (kind, id)
		);
		CREATE INDEX IF NOT EXISTS idx_alert_records_updated ON alert_records(kind, updated_at);
	`)
	return err
}

// LoadRecords 实现 AlertRecordStore
func (s *SQLiteStore) LoadRecords(kind string, limit int) ([][]byte, error) {
	q := `SELECT data FROM alert_records WHERE kind = ? ORDER BY updated_at DESC`
	args := []interface{}{kind}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][]byte
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		out = append(out, []byte(data))
	}
	return out, rows.Err()
}

// SaveRecords 实现 AlertRecordStore
func (s *SQLiteStore) SaveRecords(ops []RecordOp) error {
	if len(ops) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, op := range ops {
		if op.Data == nil {
			_, err = tx.Exec(`DELETE FROM alert_records WHERE kind = ? AND id = ?`, op.Kind, op.ID)
		} else {
			_, err = tx.Exec(`INSERT OR REPLACE INTO alert_records (kind, id, updated_at, data) VALUES (?, ?, ?, ?)`,
				op.Kind, op.ID, op.UpdatedAt.UnixNano(), string(op.Data))
		}
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("保存 %s %s 失败: %w", op.Kind, op.ID, err)
		}
	}
	return tx.Commit()
}

// loadFromStore 启动时从数据库加载告警、通知渠道和告警规则
func (s *alertService) loadFromStore() {
	if s.store == nil {
		return
	}
	alerts, err := s.store.LoadRecords(recordKindAlert, s.maxAlerts)
	if err != nil {
		log.Error().Err(err).Msg("加载告警失败")
	}
	for _, data := range alerts {
		var a models.Alert
		if err := json.Unmarshal(data, &a); err != nil || a.ID == "" {
			continue
		}
		s.alerts[a.ID] = &a
		if a.Status != "resolved" && a.Data != nil {
			if key, _ := a.Data[dedupKeyField].(string); key != "" {
				s.dedupIndex[key] = a.ID
			}
		}
	}
	channels, err := s.store.LoadRecords(recordKindChannel, 0)
	if err != nil {
		log.Error().Err(err).Msg("加载通知渠道失败")
	}
	for _, data := range channels {
		var c models.NotificationChannel
		if json.Unmarshal(data, &c) == nil && c.ID != "" {
			s.notificationChannels[c.ID] = &c
		}
	}
	rules, err := s.store.LoadRecords(recordKindAlertRule, 0)
	if err != nil {
		log.Error().Err(err).Msg("加载告警规则失败")
	}
	for _, data := range rules {
		var r models.AlertRule
		if json.Unmarshal(data, &r) == nil && r.ID != "" {
			s.alertRules[r.ID] = &r
		}
	}
	log.Info().Int("alerts", len(s.alerts)).Int("channels", len(s.notificationChannels)).Int("alert_rules", len(s.alertRules)).
		Msg("已从数据库加载告警数据")
}

// markDirtyLocked 标记告警需要写入数据库（调用方持有写锁）；deleted 为 true 表示删除
func (s *alertService) markDirtyLocked(id string, deleted bool) {
	if s.store == nil {
		return
	}
	s.dirty[id] = deleted
	if len(s.dirty) >= alertFlushThreshold {
		select {
		case s.flushCh <- struct{}{}:
		default:
		}
	}
}

// flushLoop 定期把变更的告警写入数据库
func (s *alertService) flushLoop() {
	defer close(s.flushDone)
	ticker := time.NewTicker(alertFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.flushStop:
			s.flush()
			return
		case <-ticker.C:
			s.flush()
		case <-s.flushCh:
			s.flush()
		}
	}
}

// flush 写入待保存的告警；失败时保留标记，下次重试
func (s *alertService) flush() {
	s.mu.Lock()
	if len(s.dirty) == 0 {
		s.mu.Unlock()
		return
	}
	ops := make([]RecordOp, 0, len(s.dirty))
	pending := s.dirty
	s.dirty = make(map[string]bool)
	for id, deleted := range pending {
		a, ok := s.alerts[id]
		if deleted || !ok {
			ops = append(ops, RecordOp{Kind: recordKindAlert, ID: id})
			continue
		}
		data, err := json.Marshal(a)
		if err != nil {
			log.Warn().Err(err).Str("alert_id", id).Msg("序列化告警失败")
			continue
		}
		ops = append(ops, RecordOp{Kind: recordKindAlert, ID: id, Data: data, UpdatedAt: a.UpdatedAt})
	}
	s.mu.Unlock()

	if err := s.store.SaveRecords(ops); err != nil {
		log.Error().Err(err).Int("count", len(ops)).Msg("保存告警到数据库失败，稍后重试")
		s.mu.Lock()
		for id, deleted := range pending {
			if _, newer := s.dirty[id]; !newer {
				s.dirty[id] = deleted
			}
		}
		s.mu.Unlock()
	}
}

// saveConfigRecord 立即保存通知渠道或告警规则（这类数据变更很少，同步写入）
func (s *alertService) saveConfigRecord(kind, id string, v interface{}) error {
	if s.store == nil {
		return nil
	}
	op := RecordOp{Kind: kind, ID: id, UpdatedAt: time.Now()}
	if v != nil {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		op.Data = data
	}
	if err := s.store.SaveRecords([]RecordOp{op}); err != nil {
		return fmt.Errorf("保存到数据库失败: %w", err)
	}
	return nil
}

// Close 停止后台写入并把未保存的告警写入数据库，可以重复调用
func (s *alertService) Close() error {
	s.closeOnce.Do(func() {
		if s.flushStop != nil {
			close(s.flushStop)
			<-s.flushDone
		}
		if s.alertSubscriber != nil {
			_ = s.alertSubscriber.Stop()
		}
	})
	return nil
}
