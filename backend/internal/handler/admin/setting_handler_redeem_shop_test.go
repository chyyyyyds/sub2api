//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestRedeemShopPublicSettingsStayIndependentBetweenDeployments(t *testing.T) {
	// 两个实例共享代码，但公开接口与首屏注入必须使用各自的设置。
	for _, url := range []string{"https://consumer.example/shop", "https://business.example/store"} {
		h, _ := newStepUpSwitchTestHandler(t, map[string]string{
			service.SettingKeyRedeemCodePurchaseURL: url,
		})
		public, err := h.settingService.GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, url, public.RedeemCodePurchaseURL)
		injected, err := h.settingService.GetPublicSettingsForInjection(context.Background())
		require.NoError(t, err)
		raw, err := json.Marshal(injected)
		require.NoError(t, err)
		var fields map[string]any
		require.NoError(t, json.Unmarshal(raw, &fields))
		require.Equal(t, url, fields["redeem_code_purchase_url"])
	}
}

func TestUpdateSettingsRedeemShopIndependentAndOmission(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyRedeemCodePurchaseURL:   "https://old.example/shop",
		service.SettingKeyPurchaseSubscriptionURL: "https://subscriptions.example/plans",
	})
	// 保存其他设置不能清空店铺；店铺地址也不能覆盖独立的订阅购买配置。
	rec := doUpdateSettings(t, h, map[string]any{"site_name": "示例站点"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "https://old.example/shop", repo.values[service.SettingKeyRedeemCodePurchaseURL])

	rec = doUpdateSettings(t, h, map[string]any{"redeem_code_purchase_url": " https://new.example/shop "}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "https://new.example/shop", repo.values[service.SettingKeyRedeemCodePurchaseURL])
	require.Equal(t, "https://subscriptions.example/plans", repo.values[service.SettingKeyPurchaseSubscriptionURL])

	rec = doUpdateSettings(t, h, map[string]any{"redeem_code_purchase_url": ""}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, repo.values[service.SettingKeyRedeemCodePurchaseURL])
}

func TestUpdateSettingsRedeemShopRejectsUnsafeURLBeforeSaving(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeySiteName:              "原站点",
		service.SettingKeyRedeemCodePurchaseURL: "https://old.example/shop",
	})
	// 无效地址应拒绝整次修改，避免部分设置先写入数据库。
	rec := doUpdateSettings(t, h, map[string]any{
		"site_name":                "不应写入",
		"redeem_code_purchase_url": "javascript:alert(1)",
	}, nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "原站点", repo.values[service.SettingKeySiteName])
	require.Equal(t, "https://old.example/shop", repo.values[service.SettingKeyRedeemCodePurchaseURL])
}
