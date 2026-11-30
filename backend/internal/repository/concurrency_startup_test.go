package repository

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestStartupCleanupPreservesOtherInstanceSlotsAndWaiters(t *testing.T) {
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	blue := NewConcurrencyCache(client, 15, 900).(*concurrencyCache)
	green := NewConcurrencyCache(client, 15, 900).(*concurrencyCache)

	ok, err := blue.AcquireAccountSlot(ctx, 10, 1, "blue-account")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = blue.AcquireUserSlot(ctx, 20, 1, "blue-user")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = blue.IncrementAccountWaitCount(ctx, 10, 5)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = blue.IncrementWaitCount(ctx, 20, 5)
	require.NoError(t, err)
	require.True(t, ok)
	// marker 不存在、索引已过期，均不能成为删除其他进程有效记录的依据。
	require.NoError(t, client.ZAdd(ctx, accountActiveIndexKey, redis.Z{Score: 1, Member: "10"}).Err())
	require.NoError(t, client.Set(ctx, accountWaitKey(99), 3, time.Minute).Err())
	for _, prefix := range []string{"green", "blue", "green-again"} {
		require.NoError(t, green.CleanupStaleProcessSlots(ctx, prefix))
	}
	ok, err = green.AcquireAccountSlot(ctx, 10, 1, "green-account")
	require.NoError(t, err)
	require.False(t, ok, "旧实例在途请求必须继续占用并发额度")
	ok, err = green.AcquireUserSlot(ctx, 20, 1, "green-user")
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, "1", client.Get(ctx, accountWaitKey(10)).Val())
	require.Equal(t, "1", client.Get(ctx, waitQueueKey(20)).Val())
	require.Equal(t, "3", client.Get(ctx, accountWaitKey(99)).Val())
	require.NoError(t, blue.ReleaseAccountSlot(ctx, 10, "blue-account"))
	ok, err = green.AcquireAccountSlot(ctx, 10, 1, "green-account")
	require.NoError(t, err)
	require.True(t, ok)
}

func TestStartupCleanupRemovesOnlyExpiredSlotsAndKeepsWaitOnlyIndex(t *testing.T) {
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	cache := NewConcurrencyCache(client, 15, 900).(*concurrencyCache)
	now, err := cache.redisUnixSeconds(ctx)
	require.NoError(t, err)
	for _, spec := range []slotIndexSpec{accountSlotIndex, userSlotIndex} {
		for _, id := range []int64{10, 20} {
			require.NoError(t, client.ZAdd(ctx, spec.indexKey, redis.Z{Score: 1, Member: strconv.FormatInt(id, 10)}).Err())
			require.NoError(t, client.ZAdd(ctx, spec.slotKey(id), redis.Z{Score: float64(now - 900), Member: "expired"}).Err())
		}
		require.NoError(t, client.Set(ctx, spec.waitKey(10), 2, time.Minute).Err())
		require.NoError(t, client.ZAdd(ctx, spec.indexKey, redis.Z{Score: 1, Member: "invalid"}).Err())
	}
	require.NoError(t, cache.CleanupStaleProcessSlots(ctx, "green"))
	for _, spec := range []slotIndexSpec{accountSlotIndex, userSlotIndex} {
		require.Zero(t, client.Exists(ctx, spec.slotKey(10), spec.slotKey(20)).Val())
		require.Equal(t, "2", client.Get(ctx, spec.waitKey(10)).Val())
		require.Greater(t, client.ZScore(ctx, spec.indexKey, "10").Val(), float64(now))
		require.Equal(t, []string{"10"}, client.ZRange(ctx, spec.indexKey, 0, -1).Val())
	}
}
