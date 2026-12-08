//go:build unit

package admin

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettingsMonitorVisibilityDoesNotStopCollection(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyChannelMonitorEnabled: "true",
		service.SettingKeyChannelMonitorMode:    service.ChannelMonitorModeV2,
	})
	// 隐藏普通用户入口不能停止后台采集，管理员仍通过独立身份验证读取数据。
	rec := doUpdateSettings(t, h, map[string]any{"channel_monitor_user_visible": false}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "true", repo.values[service.SettingKeyChannelMonitorEnabled])
	runtime := h.settingService.GetChannelMonitorRuntime(context.Background())
	require.True(t, runtime.PassiveAggregationAllowed())
	require.False(t, runtime.UserVisible)
}

func TestUpdateSettingsMonitorPauseKeepsUserVisibility(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyChannelMonitorEnabled:     "true",
		service.SettingKeyChannelMonitorUserVisible: "true",
		service.SettingKeyChannelMonitorMode:        service.ChannelMonitorModeV2,
	})
	rec := doUpdateSettings(t, h, map[string]any{"channel_monitor_enabled": false}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "true", repo.values[service.SettingKeyChannelMonitorUserVisible])
	runtime := h.settingService.GetChannelMonitorRuntime(context.Background())
	require.False(t, runtime.PassiveAggregationAllowed())
	require.True(t, runtime.UserVisible)
}

func TestMonitorLegacyVisibilityFollowsPreviousCollectionFlag(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		h, _ := newStepUpSwitchTestHandler(t, map[string]string{service.SettingKeyChannelMonitorEnabled: value})
		public, err := h.settingService.GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, value == "true", public.ChannelMonitorUserVisible)
	}
}
