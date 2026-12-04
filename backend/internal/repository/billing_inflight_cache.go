package repository

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

// 余额在途预留：
//   - billing:inflight:{uid}      ZSET  member=requestID score=过期时间(ms)
//   - billing:inflight_amt:{uid}  HASH  field=requestID value=预留金额(USD)
//
// 两个 key 使用同一 hash tag，保证 Redis Cluster 下 Lua 可同时访问。
const (
	billingInflightKeyPrefix    = "billing:inflight:"
	billingInflightAmtKeyPrefix = "billing:inflight_amt:"
)

func billingInflightKeys(userID int64) (string, string) {
	return fmt.Sprintf("%s{%d}", billingInflightKeyPrefix, userID),
		fmt.Sprintf("%s{%d}", billingInflightAmtKeyPrefix, userID)
}

// 订阅 / API Key 维度在途预留（确定金额费用）：
//   - billing:inflight_scope:{scope}      ZSET  member=requestID score=过期时间(ms)
//   - billing:inflight_scope_amt:{scope}  HASH  field=requestID value=预留金额(USD)
//
// 过期清理与释放语义与余额维度相同，不续期。
const (
	billingInflightScopeKeyPrefix    = "billing:inflight_scope:"
	billingInflightScopeAmtKeyPrefix = "billing:inflight_scope_amt:"
)

func billingInflightScopeKeys(scope string) (string, string) {
	return billingInflightScopeKeyPrefix + "{" + scope + "}", billingInflightScopeAmtKeyPrefix + "{" + scope + "}"
}

var (
	// KEYS: [1]=zset [2]=hash [3]=balance_key(可选，单机 Redis 下用于原子读取实时余额)
	// ARGV: [1]=now_ms [2]=expire_at_ms [3]=member [4]=amount [5]=balance [6]=key_ttl_ms [7]=strict_first(0|1) [8]=strict_threshold [9]=strict_amount(可选)
	// 返回 {allowed, inflight_sum(string), inflight_count}
	// 规则：先清理已过期成员；若传入 KEYS[3] 且存在实时余额缓存，则以 Redis 内最新余额为准（消除并发结算与预留间的 TOCTOU 窗口）；
	//   - 若 strict_threshold > 0 且最新余额 < strict_threshold，自动升级为 strict_first=1；
	//   - 若处于 strict_first=1 且调用方传入了更大的完整严格估算额 strict_amount，则原子切换为 strict_amount 校验与登记，
	//     防止高余额估算完后瞬间跌破阈值时仍按软上限低估金额放行；
	//   - strict_first=1（低余额严格模式）：不论是否已有在途预留，均要求 balance - sum(在途) >= amount；
	//   - strict_first=0（常规/高余额模式）：若无在途预留则直接放行，有在途时要求 balance - sum(在途) >= amount。
	// 放行时登记预留。
	reserveInflightBalanceScript = redis.NewScript(`
		local now = tonumber(ARGV[1])
		local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
		if #expired > 0 then
			redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
			redis.call('HDEL', KEYS[2], unpack(expired))
		end
		local vals = redis.call('HVALS', KEYS[2])
		local sum = 0
		for i = 1, #vals do
			sum = sum + (tonumber(vals[i]) or 0)
		end
		local count = redis.call('ZCARD', KEYS[1])
		local amount = tonumber(ARGV[4])
		local strict_amount = tonumber(ARGV[9]) or 0
		local balance = tonumber(ARGV[5])
		if KEYS[3] and KEYS[3] ~= '' then
			local live_bal = redis.call('GET', KEYS[3])
			if live_bal then
				local parsed = tonumber(live_bal)
				if parsed then
					balance = parsed
				end
			end
		end
		local strict_first = tonumber(ARGV[7]) or 0
		local strict_threshold = tonumber(ARGV[8]) or 0
		if strict_threshold > 0 and balance < strict_threshold then
			strict_first = 1
		end
		if strict_first == 1 and strict_amount > amount then
			amount = strict_amount
		end
		if (strict_first == 1 or count > 0) and (balance - sum) < amount then
			return {0, tostring(sum), count}
		end
		redis.call('ZADD', KEYS[1], tonumber(ARGV[2]), ARGV[3])
		redis.call('HSET', KEYS[2], ARGV[3], tostring(amount))
		redis.call('PEXPIRE', KEYS[1], ARGV[6])
		redis.call('PEXPIRE', KEYS[2], ARGV[6])
		return {1, tostring(sum), count}
	`)

	// KEYS: [1]=zset [2]=hash  ARGV: [1]=member [2]=expire_at_ms [3]=key_ttl_ms [4]=now_ms
	// 仅当成员仍存在且尚未过期（score > now）时续期（XX），并把两个 key 的 TTL 至少延长到 key_ttl_ms。
	// 已过期但尚未被惰性清理的成员不得被复活：顺手清掉并返回 0。
	renewInflightBalanceScript = redis.NewScript(`
		local score = redis.call('ZSCORE', KEYS[1], ARGV[1])
		if not score then
			return 0
		end
		if tonumber(score) <= tonumber(ARGV[4]) then
			redis.call('ZREM', KEYS[1], ARGV[1])
			redis.call('HDEL', KEYS[2], ARGV[1])
			return 0
		end
		redis.call('ZADD', KEYS[1], 'XX', tonumber(ARGV[2]), ARGV[1])
		local ttl = tonumber(ARGV[3])
		if redis.call('PTTL', KEYS[1]) < ttl then
			redis.call('PEXPIRE', KEYS[1], ttl)
		end
		if redis.call('PTTL', KEYS[2]) < ttl then
			redis.call('PEXPIRE', KEYS[2], ttl)
		end
		return 1
	`)

	releaseInflightBalanceScript = redis.NewScript(`
		redis.call('ZREM', KEYS[1], ARGV[1])
		redis.call('HDEL', KEYS[2], ARGV[1])
		return 1
	`)

	// KEYS: [1]=zset [2]=hash
	// ARGV: [1]=now_ms [2]=expire_at_ms [3]=member [4]=amount [5]=key_ttl_ms
	// 先清理已过期成员，再登记本次预留；返回登记前其他在途预留的合计（string），是否放行由调用方按权威用量判定。
	reserveInflightScopeScript = redis.NewScript(`
		local now = tonumber(ARGV[1])
		local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
		if #expired > 0 then
			redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
			redis.call('HDEL', KEYS[2], unpack(expired))
		end
		local vals = redis.call('HVALS', KEYS[2])
		local sum = 0
		for i = 1, #vals do
			sum = sum + (tonumber(vals[i]) or 0)
		end
		redis.call('ZADD', KEYS[1], tonumber(ARGV[2]), ARGV[3])
		redis.call('HSET', KEYS[2], ARGV[3], ARGV[4])
		redis.call('PEXPIRE', KEYS[1], ARGV[5])
		redis.call('PEXPIRE', KEYS[2], ARGV[5])
		return tostring(sum)
	`)
)

// ReserveInflightBalance 实现 service.InflightBalanceReservationCache（默认不启用首笔严格校验）。
func (c *billingCache) ReserveInflightBalance(ctx context.Context, userID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error) {
	return c.ReserveInflightBalanceStrict(ctx, userID, requestID, amount, balance, ttl, false, 0, amount)
}

// ReserveInflightBalanceStrict 实现 service.InflightBalanceStrictReservationCache。
// 单机 Redis 下会通过 KEYS[3] 原子读取实时余额缓存，消除“先读余额→并发结算→旧余额进 Lua”的 TOCTOU 窗口；
// 当最新余额跌破 strictThreshold 时，自动切换为 strictFirst=true 并采用更大的 strictAmount 进行校验与登记；
// 若运行在 Redis Cluster 下触发 CROSSSLOT，则自动降级为 2-key 模式并记住状态。
func (c *billingCache) ReserveInflightBalanceStrict(ctx context.Context, userID int64, requestID string, amount, balance float64, ttl time.Duration, strictFirst bool, strictThreshold, strictAmount float64) (bool, float64, error) {
	zkey, hkey := billingInflightKeys(userID)
	now := time.Now().UnixMilli()
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1
	}
	strictFlag := 0
	if strictFirst {
		strictFlag = 1
	}
	if strictAmount < amount {
		strictAmount = amount
	}
	args := []any{
		now,
		now + ttlMs,
		requestID,
		strconv.FormatFloat(amount, 'f', -1, 64),
		strconv.FormatFloat(balance, 'f', -1, 64),
		ttlMs,
		strictFlag,
		strconv.FormatFloat(strictThreshold, 'f', -1, 64),
		strconv.FormatFloat(strictAmount, 'f', -1, 64),
	}

	keys := []string{zkey, hkey}
	if !c.inflightBalanceCrossSlot.Load() {
		keys = append(keys, billingBalanceKey(userID))
	}
	res, err := reserveInflightBalanceScript.Run(ctx, c.rdb, keys, args...).Slice()
	if err != nil && len(keys) == 3 && strings.Contains(err.Error(), "CROSSSLOT") {
		c.inflightBalanceCrossSlot.Store(true)
		res, err = reserveInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, args...).Slice()
	}
	if err != nil {
		return false, 0, err
	}
	if len(res) < 2 {
		return false, 0, fmt.Errorf("unexpected inflight reservation reply: %v", res)
	}
	allowed, _ := res[0].(int64)
	var sum float64
	if s, ok := res[1].(string); ok {
		sum, _ = strconv.ParseFloat(s, 64)
	}
	return allowed == 1, sum, nil
}

// ReleaseInflightBalance 实现 service.InflightBalanceReservationCache。
func (c *billingCache) ReleaseInflightBalance(ctx context.Context, userID int64, requestID string) error {
	zkey, hkey := billingInflightKeys(userID)
	return releaseInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, requestID).Err()
}

// RenewInflightBalance 实现 service.InflightBalanceReservationRenewer。
func (c *billingCache) RenewInflightBalance(ctx context.Context, userID int64, requestID string, ttl time.Duration) (bool, error) {
	zkey, hkey := billingInflightKeys(userID)
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1
	}
	now := time.Now().UnixMilli()
	n, err := renewInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, requestID, now+ttlMs, ttlMs, now).Int64()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ReserveInflightScope 实现 service.InflightScopeReservationCache。
func (c *billingCache) ReserveInflightScope(ctx context.Context, scope, requestID string, amount float64, ttl time.Duration) (float64, error) {
	zkey, hkey := billingInflightScopeKeys(scope)
	now := time.Now().UnixMilli()
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1
	}
	res, err := reserveInflightScopeScript.Run(ctx, c.rdb, []string{zkey, hkey},
		now,
		now+ttlMs,
		requestID,
		strconv.FormatFloat(amount, 'f', -1, 64),
		ttlMs,
	).Text()
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(res, 64)
}

// ReleaseInflightScope 实现 service.InflightScopeReservationCache。
func (c *billingCache) ReleaseInflightScope(ctx context.Context, scope, requestID string) error {
	zkey, hkey := billingInflightScopeKeys(scope)
	return releaseInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, requestID).Err()
}

var (
	_ service.InflightBalanceReservationCache   = (*billingCache)(nil)
	_ service.InflightBalanceReservationRenewer = (*billingCache)(nil)
	_ service.InflightScopeReservationCache     = (*billingCache)(nil)
)
