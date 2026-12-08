package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRequestMaxOutputTokens(t *testing.T) {
	require.Equal(t, 1024, requestMaxOutputTokens([]byte(`{"max_tokens":1024}`)))
	require.Equal(t, 2048, requestMaxOutputTokens([]byte(`{"max_completion_tokens":2048}`)))
	require.Equal(t, 4096, requestMaxOutputTokens([]byte(`{"max_output_tokens":4096}`)))
	require.Equal(t, 512, requestMaxOutputTokens([]byte(`{"generationConfig":{"maxOutputTokens":512}}`)))
	require.Equal(t, 0, requestMaxOutputTokens([]byte(`{"max_tokens":"x"}`)))
	require.Equal(t, 0, requestMaxOutputTokens([]byte(`{}`)))
}

type countingEstimator struct {
	calls  int
	cost   float64
	priced bool
}

func (e *countingEstimator) EstimateInflightReservation(context.Context, *service.APIKey, service.InflightEstimateRequest) (float64, bool) {
	e.calls++
	return e.cost, e.priced
}

func newInflightTestGinContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	return c
}

func TestReserveInflightBalance_SkipsWhenDisabledOrSubscription(t *testing.T) {
	cfg := &config.Config{}
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	est := &countingEstimator{cost: 1, priced: true}
	apiKey := &service.APIKey{User: &service.User{ID: 1}}

	done, err := reserveInflightBalance(newInflightTestGinContext(), billing, est, apiKey, nil, tokenInflightEstimate("m", []byte(`{}`)))
	require.NoError(t, err)
	done()
	require.Equal(t, 0, est.calls, "disabled switch must not even estimate")

	cfg.Billing.InflightReservation.Enabled = true
	apiKey.Group = &service.Group{SubscriptionType: service.SubscriptionTypeSubscription}
	done, err = reserveInflightBalance(newInflightTestGinContext(), billing, est, apiKey, &service.UserSubscription{}, tokenInflightEstimate("m", []byte(`{}`)))
	require.NoError(t, err)
	done()
	require.Equal(t, 0, est.calls, "subscription mode must be unaffected")
}

func TestReserveInflightBalance_UnpricedFailOpenByDefaultFailClosedOptIn(t *testing.T) {
	cache := newHandlerInflightCache(10)
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	apiKey := &service.APIKey{User: &service.User{ID: 1}}
	est := &countingEstimator{priced: false}

	done, err := reserveInflightBalance(newInflightTestGinContext(), billing, est, apiKey, nil, tokenInflightEstimate("unknown", nil))
	require.NoError(t, err)
	done()

	cfg.Billing.InflightReservation.FailClosedOnUnpriced = true
	_, err = reserveInflightBalance(newInflightTestGinContext(), billing, est, apiKey, nil, tokenInflightEstimate("unknown", nil))
	require.ErrorIs(t, err, service.ErrInsufficientBalance)
}

// handlerInflightCache 内存版余额缓存 + 在途预留（语义同 Redis Lua）。
type handlerInflightCache struct {
	service.BillingCache
	mu      sync.Mutex
	balance float64
	res     map[string]float64
}

func newHandlerInflightCache(balance float64) *handlerInflightCache {
	return &handlerInflightCache{balance: balance, res: map[string]float64{}}
}

func (m *handlerInflightCache) GetUserBalance(context.Context, int64) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.balance, nil
}

func (m *handlerInflightCache) GetUserPlatformQuotaCache(context.Context, int64, string) (*service.UserPlatformQuotaCacheEntry, bool, error) {
	return nil, false, nil
}

func (m *handlerInflightCache) ReserveInflightBalance(_ context.Context, _ int64, id string, amount, balance float64, _ time.Duration) (bool, float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := 0.0
	for _, v := range m.res {
		sum += v
	}
	if len(m.res) > 0 && balance-sum < amount {
		return false, sum, nil
	}
	m.res[id] = amount
	return true, sum, nil
}

func (m *handlerInflightCache) ReleaseInflightBalance(_ context.Context, _ int64, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.res, id)
	return nil
}

func (m *handlerInflightCache) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.res)
}

func TestWrapUsageRecordTaskContext_HandsReservationToBillingTask(t *testing.T) {
	cache := newHandlerInflightCache(1)
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	apiKey := &service.APIKey{User: &service.User{ID: 5}}

	c := newInflightTestGinContext()
	done, err := reserveInflightBalance(c, billing, &countingEstimator{cost: 0.9, priced: true}, apiKey, nil, tokenInflightEstimate("m", nil))
	require.NoError(t, err)
	require.Equal(t, 1, cache.count())

	ran := false
	task, abandon := wrapUsageRecordTaskContext(c.Request.Context(), func(context.Context) { ran = true })
	done() // handler returns; billing still pending
	require.Equal(t, 1, cache.count(), "reservation held until the billing task finishes")
	task(context.Background())
	require.True(t, ran)
	require.Equal(t, 0, cache.count())
	abandon() // idempotent with the task's own done

	// Dropped task: the submitter abandons it and the reservation is released.
	c2 := newInflightTestGinContext()
	done2, err := reserveInflightBalance(c2, billing, &countingEstimator{cost: 0.9, priced: true}, apiKey, nil, tokenInflightEstimate("m", nil))
	require.NoError(t, err)
	_, abandon2 := wrapUsageRecordTaskContext(c2.Request.Context(), func(context.Context) {})
	done2()
	require.Equal(t, 1, cache.count())
	abandon2()
	require.Equal(t, 0, cache.count())
}

// 新接入的端点（独立 web_search）：在途预留超过余额时拒绝，且不残留预留。
func TestWebSearch_RejectsWhenInflightExceedsBalance(t *testing.T) {
	cache := newHandlerInflightCache(1.5)
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	billingCache := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	billing := service.NewBillingService(cfg, nil)
	gw := service.NewGatewayService(
		nil, nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, billing, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, service.NewModelPricingResolver(nil, billing), nil, nil, nil,
	)
	h := &GatewayHandler{gatewayService: gw, billingCacheService: billingCache}

	groupID := int64(3)
	perK := 1000.0 // $1 per search
	apiKey := &service.APIKey{
		ID: 9, User: &service.User{ID: 42, Balance: 1.5}, GroupID: &groupID,
		Group: &service.Group{ID: groupID, Platform: service.PlatformGrok, RateMultiplier: 1, SearchPricePer1k: &perK},
	}

	// Another in-flight request of this user already holds $1.
	held, err := billingCache.ReserveInflight(context.Background(), apiKey.User, apiKey.Group, nil, 1.0)
	require.NoError(t, err)
	defer held.HandlerDone()

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/web_search", bytes.NewBufferString(`{"query":"sub2api"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)

	h.WebSearch(c)

	require.NotEqual(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "balance")
	require.Equal(t, 1, cache.count(), "rejected request must not leave a reservation behind")
}

// 验证分层策略：
//   - 余额 < $10：按完整 max_tokens=128000 严格估算，第一笔超额即拒；
//   - 余额 >= $10：启用 SoftMaxOutputTokens=16384 软上限，不因客户端默认 128k 误杀大客户并发。
func TestReserveInflightBalance_TieredStrictAndSoftMaxOutputCap(t *testing.T) {
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{
		Enabled:                            true,
		TTLSeconds:                         60,
		DefaultMaxTokens:                   8192,
		MaxOutputTokens:                    128000,
		MaxInputTokens:                     200000,
		StrictFirstRequestBalanceThreshold: 10.0,
		SoftMaxOutputTokens:                16384,
	}
	billing := service.NewBillingService(cfg, nil)
	gw := service.NewGatewayService(
		nil, nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, billing, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, service.NewModelPricingResolver(nil, billing), nil, nil, nil,
	)

	// 模型输出价 $50/M，倍率 1.2 → 128k 输出约 $7.68，16k 软上限输出约 $0.983。
	groupID := int64(37)
	inPrice := 1e-5
	outPrice := 5e-5
	group := &service.Group{
		ID:             groupID,
		Platform:       service.PlatformAnthropic,
		RateMultiplier: 1.2,
		ModelPricing: []service.ChannelModelPricing{{
			Models:      []string{"claude-high-cost"},
			BillingMode: service.BillingModeToken,
			InputPrice:  &inPrice,
			OutputPrice: &outPrice,
		}},
	}
	body := []byte(`{"model":"claude-high-cost","max_tokens":128000,"messages":[{"role":"user","content":"hi"}]}`)

	// 1. 低余额（$0.20 < $10）：不启用软上限，按 128k 估算 ~$7.68，第一笔直接拒绝。
	lowCache := newHandlerInflightCache(0.20)
	lowBillingCache := service.NewBillingCacheService(lowCache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(lowBillingCache.Stop)
	lowKey := &service.APIKey{ID: 1, User: &service.User{ID: 101}, GroupID: &groupID, Group: group}

	_, err := reserveInflightBalance(newInflightTestGinContext(), lowBillingCache, gw, lowKey, nil, tokenInflightEstimate("claude-high-cost", body))
	require.ErrorIs(t, err, service.ErrInsufficientBalance)
	require.Equal(t, 0, lowCache.count())

	// 2. 大客户（$12.00 >= $10）：启用 16384 软上限，单次估算 ~$0.983，可顺利开启 10 路并发。
	highCache := newHandlerInflightCache(12.0)
	highBillingCache := service.NewBillingCacheService(highCache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(highBillingCache.Stop)
	highKey := &service.APIKey{ID: 2, User: &service.User{ID: 102}, GroupID: &groupID, Group: group}

	var releases []func()
	for i := 0; i < 10; i++ {
		done, rerr := reserveInflightBalance(newInflightTestGinContext(), highBillingCache, gw, highKey, nil, tokenInflightEstimate("claude-high-cost", body))
		require.NoError(t, rerr, "大客户第 %d 路并发应正常放行", i+1)
		releases = append(releases, done)
	}
	require.Equal(t, 10, highCache.count())
	for _, done := range releases {
		done()
	}
	require.Equal(t, 0, highCache.count())
}

// 验证未定价模型分层策略：
//   - 低余额严格区间（< $10）：即使 FailClosedOnUnpriced=false，遇到未定价模型仍默认 fail-closed 拒绝；
//   - 大客户区间（>= $10）：保持 FailClosedOnUnpriced=false 不误杀新模型。
func TestReserveInflightBalance_StrictTierFailsClosedOnUnpricedModel(t *testing.T) {
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{
		Enabled:                            true,
		TTLSeconds:                         60,
		FailClosedOnUnpriced:               false,
		StrictFirstRequestBalanceThreshold: 10.0,
		SoftMaxOutputTokens:                16384,
	}
	unpricedEst := &countingEstimator{priced: false}

	// 低余额 $0.20 请求未定价模型 → 拒绝
	lowCache := newHandlerInflightCache(0.20)
	lowBilling := service.NewBillingCacheService(lowCache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(lowBilling.Stop)
	_, err := reserveInflightBalance(newInflightTestGinContext(), lowBilling, unpricedEst, &service.APIKey{User: &service.User{ID: 201}}, nil, tokenInflightEstimate("unknown-new-model", nil))
	require.ErrorIs(t, err, service.ErrInsufficientBalance)

	// 大客户 $50.00 请求未定价模型 → 放行（不误杀）
	highCache := newHandlerInflightCache(50.0)
	highBilling := service.NewBillingCacheService(highCache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(highBilling.Stop)
	done, err := reserveInflightBalance(newInflightTestGinContext(), highBilling, unpricedEst, &service.APIKey{User: &service.User{ID: 202}}, nil, tokenInflightEstimate("unknown-new-model", nil))
	require.NoError(t, err)
	done()
}

// sequenceBalanceCache 按调用次序返回不同余额，用于复现“估算前 $12 → 估算期间并发结算跌成 $4.32 → 进预留”的跨阈值窗口。
type sequenceBalanceCache struct {
	*handlerInflightCache
	seq []float64
	idx int
}

func (s *sequenceBalanceCache) GetUserBalance(context.Context, int64) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idx < len(s.seq) {
		v := s.seq[s.idx]
		s.idx++
		s.balance = v
		return v, nil
	}
	return s.balance, nil
}

// 端到端复现 Codex 指出的跨阈值并发顺序：
// B 估算前看到余额 $12（按软上限 16384 估算 ~$0.98）→ 期间 A 结算将余额扣到 $4.32（< $10）
// → B 进预留时必须切换为完整 128k 严格估算额（~$7.68）校验，判定 $4.32 < $7.68 直接拒绝。
func TestReserveInflightBalance_CrossThresholdDropSwitchesToFullStrictAmount(t *testing.T) {
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{
		Enabled:                            true,
		TTLSeconds:                         60,
		DefaultMaxTokens:                   8192,
		MaxOutputTokens:                    128000,
		MaxInputTokens:                     200000,
		StrictFirstRequestBalanceThreshold: 10.0,
		SoftMaxOutputTokens:                16384,
	}
	billing := service.NewBillingService(cfg, nil)
	gw := service.NewGatewayService(
		nil, nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, billing, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, service.NewModelPricingResolver(nil, billing), nil, nil, nil,
	)

	groupID := int64(37)
	inPrice := 1e-5
	outPrice := 5e-5
	group := &service.Group{
		ID:             groupID,
		Platform:       service.PlatformAnthropic,
		RateMultiplier: 1.2,
		ModelPricing: []service.ChannelModelPricing{{
			Models:      []string{"claude-high-cost"},
			BillingMode: service.BillingModeToken,
			InputPrice:  &inPrice,
			OutputPrice: &outPrice,
		}},
	}
	body := []byte(`{"model":"claude-high-cost","max_tokens":128000,"messages":[{"role":"user","content":"hi"}]}`)

	cache := &sequenceBalanceCache{
		handlerInflightCache: newHandlerInflightCache(12.0),
		seq:                  []float64{12.0, 4.32},
	}
	billingCache := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	apiKey := &service.APIKey{ID: 3, User: &service.User{ID: 103}, GroupID: &groupID, Group: group}

	_, err := reserveInflightBalance(newInflightTestGinContext(), billingCache, gw, apiKey, nil, tokenInflightEstimate("claude-high-cost", body))
	require.ErrorIs(t, err, service.ErrInsufficientBalance)
	require.Equal(t, 0, cache.count())
}
