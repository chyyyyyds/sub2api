//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type turnstileVerifierSpy struct {
	called    int
	lastToken string
	result    *TurnstileVerifyResponse
	err       error
}

func (s *turnstileVerifierSpy) VerifyToken(_ context.Context, _ string, token, _ string) (*TurnstileVerifyResponse, error) {
	s.called++
	s.lastToken = token
	if s.err != nil {
		return nil, s.err
	}
	if s.result != nil {
		return s.result, nil
	}
	return &TurnstileVerifyResponse{Success: true}, nil
}

func newAuthServiceForRegisterTurnstileTest(settings map[string]string, verifier TurnstileVerifier) *AuthService {
	cfg := &config.Config{
		Server: config.ServerConfig{
			Mode: "release",
		},
		Turnstile: config.TurnstileConfig{
			Required: true,
		},
	}

	settingService := NewSettingService(&settingRepoStub{values: settings}, cfg)
	turnstileService := NewTurnstileService(settingService, verifier)

	return NewAuthService(
		nil, // entClient
		&userRepoStub{},
		nil, // redeemRepo
		nil, // refreshTokenCache
		cfg,
		settingService,
		nil, // emailService
		turnstileService,
		nil, // emailQueueService
		nil, // promoService
		nil, // defaultSubAssigner
		nil, // affiliateService
		nil, // userPlatformQuotaRepo
	)
}

func TestAuthService_VerifyTurnstileForRegister_SkipWhenEmailVerifyCodeProvided(t *testing.T) {
	verifier := &turnstileVerifierSpy{}
	service := newAuthServiceForRegisterTurnstileTest(map[string]string{
		SettingKeyEmailVerifyEnabled:  "true",
		SettingKeyTurnstileEnabled:    "true",
		SettingKeyTurnstileSecretKey:  "secret",
		SettingKeyRegistrationEnabled: "true",
	}, verifier)

	err := service.VerifyTurnstileForRegister(context.Background(), "", "127.0.0.1", "123456")
	require.NoError(t, err)
	require.Equal(t, 0, verifier.called)
}

func TestAuthService_VerifyTurnstileForRegister_RequireWhenVerifyCodeMissing(t *testing.T) {
	verifier := &turnstileVerifierSpy{}
	service := newAuthServiceForRegisterTurnstileTest(map[string]string{
		SettingKeyEmailVerifyEnabled: "true",
		SettingKeyTurnstileEnabled:   "true",
		SettingKeyTurnstileSecretKey: "secret",
	}, verifier)

	err := service.VerifyTurnstileForRegister(context.Background(), "", "127.0.0.1", "")
	require.ErrorIs(t, err, ErrTurnstileVerificationFailed)
}

func TestAuthService_VerifyTurnstileForRegister_NoSkipWhenEmailVerifyDisabled(t *testing.T) {
	verifier := &turnstileVerifierSpy{}
	service := newAuthServiceForRegisterTurnstileTest(map[string]string{
		SettingKeyEmailVerifyEnabled: "false",
		SettingKeyTurnstileEnabled:   "true",
		SettingKeyTurnstileSecretKey: "secret",
	}, verifier)

	err := service.VerifyTurnstileForRegister(context.Background(), "turnstile-token", "127.0.0.1", "123456")
	require.NoError(t, err)
	require.Equal(t, 1, verifier.called)
	require.Equal(t, "turnstile-token", verifier.lastToken)
}

func TestTurnstileService_VerifyHostnameMatchesSiteURL(t *testing.T) {
	cfg := &config.Config{}
	settingService := NewSettingService(&settingRepoStub{values: map[string]string{
		SettingKeyTurnstileEnabled:   "true",
		SettingKeyTurnstileSecretKey: "secret",
		SettingKeyAPIBaseURL:         "https://token.chyyds.com",
	}}, cfg)

	// 域名匹配（不区分大小写）应放行
	okVerifier := &turnstileVerifierSpy{result: &TurnstileVerifyResponse{
		Success:  true,
		Hostname: "TOKEN.CHYYDS.COM",
	}}
	svc := NewTurnstileService(settingService, okVerifier)
	require.NoError(t, svc.VerifyToken(context.Background(), "valid-token", "1.2.3.4"))

	// 跨站域名不匹配应拒绝
	mismatchVerifier := &turnstileVerifierSpy{result: &TurnstileVerifyResponse{
		Success:  true,
		Hostname: "other-site.example.com",
	}}
	svcMismatch := NewTurnstileService(settingService, mismatchVerifier)
	require.ErrorIs(t, svcMismatch.VerifyToken(context.Background(), "foreign-token", "1.2.3.4"), ErrTurnstileVerificationFailed)

	// 已配置站点域名但验证响应缺少 hostname 应拒绝
	emptyHostVerifier := &turnstileVerifierSpy{result: &TurnstileVerifyResponse{
		Success:  true,
		Hostname: "",
	}}
	svcEmpty := NewTurnstileService(settingService, emptyHostVerifier)
	require.ErrorIs(t, svcEmpty.VerifyToken(context.Background(), "empty-host-token", "1.2.3.4"), ErrTurnstileVerificationFailed)

	// 未配置站点 URL 时跳过 hostname 检查，兼容旧测试与本地环境
	noURLSetting := NewSettingService(&settingRepoStub{values: map[string]string{
		SettingKeyTurnstileEnabled:   "true",
		SettingKeyTurnstileSecretKey: "secret",
	}}, cfg)
	svcNoURL := NewTurnstileService(noURLSetting, emptyHostVerifier)
	require.NoError(t, svcNoURL.VerifyToken(context.Background(), "legacy-token", "1.2.3.4"))
}
