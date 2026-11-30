package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/deployment"
)

func TestDeploymentStandbySkipsActiveBackgroundWork(t *testing.T) {
	deployment.SetBackgroundEnabled(false)
	t.Cleanup(func() { deployment.SetBackgroundEnabled(true) })
	// 故意不提供仓储、HTTP 客户端等依赖：候选状态必须在任何探测、生成、刷新前返回。
	(&ScheduledTestRunnerService{}).runOnePlan(context.Background(), nil)
	(&ChannelMonitorRunner{}).fire(context.Background(), nil)
	(&CNProviderBalanceCheckService{}).runOnce()
	(&OpenAICodexVersionSyncService{}).runOnce()
	(&ClaudeCodeVersionSyncService{}).runOnce()
	(&TokenRefreshService{}).processRefreshContext(context.Background())
}
