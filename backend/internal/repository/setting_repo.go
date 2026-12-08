package repository

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/setting"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// SetContentModerationConfig holds live group rows until the setting is written.
// Deletion takes FOR UPDATE on the group before cleaning this setting, so both
// operations follow the same lock order: groups, then settings.
func (r *settingRepository) SetContentModerationConfig(ctx context.Context, value string, groupIDs []int64) error {
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, ent.ErrTxStarted) {
		return err
	}
	client := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		client = tx.Client()
	}
	if err := lockLiveGroups(ctx, client, groupIDs); err != nil {
		return err
	}
	now := time.Now()
	if err := client.Setting.Create().SetKey(service.SettingKeyContentModerationConfig).
		SetValue(value).SetUpdatedAt(now).OnConflictColumns(setting.FieldKey).
		UpdateNewValues().Exec(ctx); err != nil {
		return err
	}
	if tx != nil {
		return tx.Commit()
	}
	return nil
}

type settingRepository struct {
	client *ent.Client
}

func NewSettingRepository(client *ent.Client) service.SettingRepository {
	return &settingRepository{client: client}
}

func (r *settingRepository) Get(ctx context.Context, key string) (*service.Setting, error) {
	m, err := r.client.Setting.Query().Where(setting.KeyEQ(key)).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, service.ErrSettingNotFound
		}
		return nil, err
	}
	return &service.Setting{
		ID:        m.ID,
		Key:       m.Key,
		Value:     m.Value,
		UpdatedAt: m.UpdatedAt,
	}, nil
}

func (r *settingRepository) GetValue(ctx context.Context, key string) (string, error) {
	setting, err := r.Get(ctx, key)
	if err != nil {
		return "", err
	}
	return setting.Value, nil
}

func (r *settingRepository) Set(ctx context.Context, key, value string) error {
	now := time.Now()
	return r.client.Setting.
		Create().
		SetKey(key).
		SetValue(value).
		SetUpdatedAt(now).
		OnConflictColumns(setting.FieldKey).
		UpdateNewValues().
		Exec(ctx)
}

// ReplaceExistingAdminAPIKey 原子轮换仍存在的旧版管理员密钥。
// 受影响行数为零表示密钥已被删除或不存在，绝不能通过 upsert 重新创建。
func (r *settingRepository) ReplaceExistingAdminAPIKey(ctx context.Context, value string) (bool, error) {
	n, err := r.client.Setting.Update().
		Where(setting.KeyEQ(service.SettingKeyAdminAPIKey), setting.ValueNEQ("")).
		SetValue(value).
		SetUpdatedAt(time.Now()).
		Save(ctx)
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (r *settingRepository) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if len(keys) == 0 {
		return map[string]string{}, nil
	}
	settings, err := r.client.Setting.Query().Where(setting.KeyIn(keys...)).All(ctx)
	if err != nil {
		return nil, err
	}

	result := make(map[string]string)
	for _, s := range settings {
		result[s.Key] = s.Value
	}
	return result, nil
}

func (r *settingRepository) SetMultiple(ctx context.Context, settings map[string]string) error {
	if len(settings) == 0 {
		return nil
	}

	now := time.Now()
	builders := make([]*ent.SettingCreate, 0, len(settings))
	for key, value := range settings {
		builders = append(builders, r.client.Setting.Create().SetKey(key).SetValue(value).SetUpdatedAt(now))
	}
	return r.client.Setting.
		CreateBulk(builders...).
		OnConflictColumns(setting.FieldKey).
		UpdateNewValues().
		Exec(ctx)
}

func (r *settingRepository) GetAll(ctx context.Context) (map[string]string, error) {
	settings, err := r.client.Setting.Query().All(ctx)
	if err != nil {
		return nil, err
	}

	result := make(map[string]string)
	for _, s := range settings {
		result[s.Key] = s.Value
	}
	return result, nil
}

func (r *settingRepository) Delete(ctx context.Context, key string) error {
	_, err := r.client.Setting.Delete().Where(setting.KeyEQ(key)).Exec(ctx)
	return err
}

// ConsumeRegistrationQuota 在数据库事务中加行锁原子扣减 1 个全局剩余注册名额。
// 若调用方已开启 Ent 事务（ent.TxFromContext），直接复用外部事务，保证与用户创建同提交或同回滚；
// 扣减成功返回 (true, nil)，剩余名额为 0 或非法值返回 (false, nil)。
func (r *settingRepository) ConsumeRegistrationQuota(ctx context.Context) (bool, error) {
	if r == nil || r.client == nil {
		return false, errors.New("setting repository client is nil")
	}

	contextTx := ent.TxFromContext(ctx)
	client := r.client
	var ownTx *ent.Tx
	if contextTx != nil {
		client = contextTx.Client()
	} else {
		tx, err := r.client.Tx(ctx)
		if err != nil {
			return false, err
		}
		ownTx = tx
		defer func() {
			if ownTx != nil {
				_ = ownTx.Rollback()
			}
		}()
		client = tx.Client()
	}

	now := time.Now()
	// 首次使用时先确保配置行存在（ON CONFLICT DO NOTHING 不覆盖管理员已配置的数值），再走 FOR UPDATE 行锁。
	// PostgreSQL 下记录已存在时 ON CONFLICT DO NOTHING RETURNING id 不返回行，Ent 会返回 sql.ErrNoRows，属于正常命中冲突，需忽略。
	if err := client.Setting.Create().
		SetKey(service.SettingKeyRegistrationRemainingQuota).
		SetValue(strconv.Itoa(service.DefaultRegistrationRemainingQuota)).
		SetUpdatedAt(now).
		OnConflictColumns(setting.FieldKey).
		DoNothing().
		Exec(ctx); err != nil && !isSQLNoRowsError(err) {
		return false, err
	}

	row, err := client.Setting.Query().
		Where(setting.KeyEQ(service.SettingKeyRegistrationRemainingQuota)).
		ForUpdate().
		Only(ctx)
	if err != nil {
		return false, err
	}

	remaining, err := strconv.Atoi(strings.TrimSpace(row.Value))
	if err != nil || remaining <= 0 {
		return false, nil
	}

	if err := client.Setting.UpdateOneID(row.ID).
		SetValue(strconv.Itoa(remaining - 1)).
		SetUpdatedAt(now).
		Exec(ctx); err != nil {
		return false, err
	}

	if ownTx != nil {
		if err := ownTx.Commit(); err != nil {
			return false, err
		}
		ownTx = nil
	}
	return true, nil
}
