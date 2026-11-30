package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func TestDeploymentManifestMatchesMigrationRunnerChecksums(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, writeDeploymentManifest(&out))
	var result deploymentManifestResponse
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	// 正式包由构建参数固定为 6.6.6；普通源码测试应反映当前构建变量，不改 VERSION 文件。
	require.Equal(t, Version, result.Version)
	require.Equal(t, "blue-green-v1", result.Capability)
	require.NotEmpty(t, result.Migrations)
	for name, expected := range result.Migrations {
		content, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		actual := sha256.Sum256([]byte(strings.TrimSpace(string(content))))
		require.Equal(t, expected, hex.EncodeToString(actual[:]))
	}
}
