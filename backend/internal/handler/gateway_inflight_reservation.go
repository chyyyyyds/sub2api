package handler

import (
	"context"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// inflightReservationEstimator 估算单请求在途预留金额（USD）；false 表示无法定价。
type inflightReservationEstimator interface {
	EstimateInflightReservation(ctx context.Context, apiKey *service.APIKey, req service.InflightEstimateRequest) (float64, bool)
}

// requestMaxOutputTokens 从请求体中提取输出 token 上限（兼容 Anthropic / OpenAI Chat / Responses / Gemini），
// 单遍零拷贝遍历顶层键，保持 max_tokens → max_completion_tokens → max_output_tokens → generationConfig.maxOutputTokens → generation_config.max_output_tokens 优先级。
func requestMaxOutputTokens(body []byte) int {
	if len(body) == 0 {
		return 0
	}
	const (
		maxTokensBit uint8 = 1 << iota
		maxCompletionTokensBit
		maxOutputTokensBit
		genConfigCamelBit
		genConfigSnakeBit
		allMaxTokenBits = maxTokensBit | maxCompletionTokensBit | maxOutputTokensBit | genConfigCamelBit | genConfigSnakeBit
	)
	var seen uint8
	var vals [5]int
	root := gjson.Parse(unsafe.String(unsafe.SliceData(body), len(body)))
	if !root.IsObject() {
		return 0
	}
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "max_tokens":
			if seen&maxTokensBit == 0 {
				seen |= maxTokensBit
				if value.Type == gjson.Number && value.Int() > 0 {
					vals[0] = int(value.Int())
					return false
				}
			}
		case "max_completion_tokens":
			if seen&maxCompletionTokensBit == 0 {
				seen |= maxCompletionTokensBit
				if value.Type == gjson.Number && value.Int() > 0 {
					vals[1] = int(value.Int())
				}
			}
		case "max_output_tokens":
			if seen&maxOutputTokensBit == 0 {
				seen |= maxOutputTokensBit
				if value.Type == gjson.Number && value.Int() > 0 {
					vals[2] = int(value.Int())
				}
			}
		case "generationConfig":
			if seen&genConfigCamelBit == 0 {
				if v := value.Get("maxOutputTokens"); v.Exists() {
					seen |= genConfigCamelBit
					if v.Type == gjson.Number && v.Int() > 0 {
						vals[3] = int(v.Int())
					}
				}
			}
		case "generation_config":
			if seen&genConfigSnakeBit == 0 {
				if v := value.Get("max_output_tokens"); v.Exists() {
					seen |= genConfigSnakeBit
					if v.Type == gjson.Number && v.Int() > 0 {
						vals[4] = int(v.Int())
					}
				}
			}
		}
		return seen != allMaxTokenBits
	})
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// tokenInflightEstimate 文本类请求的估算输入。
func tokenInflightEstimate(model string, body []byte) service.InflightEstimateRequest {
	return service.InflightEstimateRequest{
		Model:     model,
		BodyBytes: len(body),
		MaxTokens: requestMaxOutputTokens(body),
		Kind:      service.InflightEstimateToken,
	}
}

// liveInflightEstimate OpenAI Live 实时会话建连估算：按至少 1 分钟实时音频估算（无音频定价时回退模型 token 估算）。
func liveInflightEstimate(model string, sessionBody []byte) service.InflightEstimateRequest {
	return service.InflightEstimateRequest{
		Model:      model,
		BodyBytes:  len(sessionBody),
		MaxTokens:  requestMaxOutputTokens(sessionBody),
		Kind:       service.InflightEstimateAudio,
		AudioMode:  "realtime",
		AudioUnits: 1,
	}
}

func inflightNoop() {}

// reserveInflightBalance 在 CheckBillingEligibility 之后为余额模式请求登记在途预留。
//
// 成功时把预留句柄挂到 c.Request 的 context 上：之后通过 submit*UsageRecordTask 提交的
// 计费任务会接管一个引用，直到余额缓存实际扣减后才释放。返回的 done 必须 defer 调用
// （停止续期并归还 handler 引用；没有提交计费任务时即刻释放）。
// 开关关闭、订阅模式、Redis 故障时返回 no-op（fail-open）；无法定价时默认 fail-open，
// 配置 fail_closed_on_unpriced=true 时返回 ErrInsufficientBalance。
func reserveInflightBalance(
	c *gin.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (func(), error) {
	if c == nil || c.Request == nil {
		return inflightNoop, nil
	}
	ctx, done, err := reserveInflightBalanceCtx(c.Request.Context(), billing, estimator, apiKey, subscription, req)
	if err != nil {
		return inflightNoop, err
	}
	c.Request = c.Request.WithContext(ctx)
	return done, nil
}

// reserveInflightBalanceCtx 同 reserveInflightBalance，但返回携带预留句柄的新 context
// （供 WebSocket 等自管 context 的路径）。
func reserveInflightBalanceCtx(
	ctx context.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (context.Context, func(), error) {
	if billing == nil || estimator == nil || apiKey == nil || apiKey.User == nil || !billing.InflightReservationEnabled() {
		return ctx, inflightNoop, nil
	}
	if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() && subscription != nil {
		return ctx, inflightNoop, nil
	}
	// 先按余额判定本次预留分层（低余额严格防穿仓 vs 大客户软上限并发预留），并复用余额读结果。
	tier, err := billing.ResolveInflightBalanceTier(ctx, apiKey.User, apiKey.Group, subscription)
	if err != nil {
		return ctx, inflightNoop, err
	}
	if !tier.Active {
		return ctx, inflightNoop, nil
	}
	softReq := req
	if tier.SoftMaxOutputTokens > 0 {
		softReq.SoftMaxOutputTokens = tier.SoftMaxOutputTokens
	}
	estimate, priced := estimator.EstimateInflightReservation(ctx, apiKey, softReq)
	// 低余额严格区间（余额 < 阈值）遇到无法定价的模型时强制 fail-closed，
	// 防止恶意低余额账号利用冷门/未定价别名绕过预留保护；大客户区间仍遵循 FailClosedOnUnpriced 配置。
	if !priced && (tier.StrictMode || billing.InflightReservationFailClosedOnUnpriced()) {
		return ctx, inflightNoop, service.ErrInsufficientBalance
	}
	if estimate <= 0 {
		return ctx, inflightNoop, nil
	}
	// 当高余额区间启用了输出软上限且请求可能超出软上限时，顺带计算无软上限的完整严格估算额 strictEstimate，
	// 供预留阶段在余额瞬间跌破阈值时原子切换校验金额，闭合跨阈值并发窗口。
	strictEstimate := estimate
	if tier.SoftMaxOutputTokens > 0 && req.Kind == service.InflightEstimateToken && (req.MaxTokens <= 0 || req.MaxTokens > tier.SoftMaxOutputTokens) {
		if fullEst, fullPriced := estimator.EstimateInflightReservation(ctx, apiKey, req); fullPriced && fullEst > strictEstimate {
			strictEstimate = fullEst
		}
	}
	// 不复用估算前读到的旧余额，紧贴进 Lua 前重新获取最新余额（单机 Redis 下 Lua 内部还会原子读取实时余额 key）。
	res, err := billing.ReserveInflightWithStrictAmount(ctx, apiKey.User, apiKey.Group, subscription, estimate, strictEstimate)
	if err != nil {
		return ctx, inflightNoop, err
	}
	if res == nil {
		return ctx, inflightNoop, nil
	}
	return service.WithInflightReservation(ctx, res), res.HandlerDone, nil
}

// grokMediaInflightEstimate 媒体生成请求的估算输入；状态/内容查询返回空模型（不预留：
// 查询会为已生成的媒体计费，不能因余额预留而拦截用户取回已付费结果）。
func grokMediaInflightEstimate(endpoint service.GrokMediaEndpoint, model string, info service.GrokMediaRequestInfo, body []byte) service.InflightEstimateRequest {
	if !endpoint.IsGenerationRequest() {
		return service.InflightEstimateRequest{}
	}
	switch endpoint {
	case service.GrokMediaEndpointImagesGenerations, service.GrokMediaEndpointImagesEdits:
		return service.InflightEstimateRequest{Model: model, BodyBytes: len(body), Kind: service.InflightEstimateImage, Units: info.N}
	default:
		return service.InflightEstimateRequest{
			Model:                model,
			BodyBytes:            len(body),
			Kind:                 service.InflightEstimateVideo,
			Units:                1,
			VideoResolution:      info.Resolution,
			VideoDurationSeconds: info.DurationSeconds,
		}
	}
}

// grokVoiceSTTBytesPerSecond STT 时长粗估（~128kbps 压缩音频）。
const grokVoiceSTTBytesPerSecond = 16000

// grokVoiceInflightEstimate 语音 HTTP 接口估算：TTS 按输入字符数（百万字符），STT 按音频字节粗估时长（小时）。
// 其他接口（custom-voices）无音频计量，返回的估算为 0（不预留）。
func grokVoiceInflightEstimate(endpoint string, body []byte) service.InflightEstimateRequest {
	req := service.InflightEstimateRequest{Model: endpoint, Kind: service.InflightEstimateAudio, AudioMode: endpoint}
	switch endpoint {
	case "tts":
		req.AudioUnits = float64(len([]rune(extractGrokTTSInputText(body)))) / 1e6
	case "stt":
		req.AudioUnits = float64(len(body)) / grokVoiceSTTBytesPerSecond / 3600
	}
	return req
}
