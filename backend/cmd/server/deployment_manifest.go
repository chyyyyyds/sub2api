package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"strings"

	"github.com/Wei-Shaw/sub2api/migrations"
)

// deploymentManifestResponse 仅由容器内命令输出，不执行自动初始化或迁移。
type deploymentManifestResponse struct {
	Version    string            `json:"version" example:"6.6.6"`            // 固定应用版本
	Capability string            `json:"capability" example:"blue-green-v1"` // 发布协议标识
	Migrations map[string]string `json:"migrations"`                         // 迁移文件名与规范化内容的 SHA256
}

func writeDeploymentManifest(out io.Writer) error {
	result := deploymentManifestResponse{Version: Version, Capability: "blue-green-v1", Migrations: make(map[string]string)}
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		return err
	}
	for _, name := range names {
		content, err := migrations.FS.ReadFile(name)
		if err != nil {
			return err
		}
		normalized := strings.TrimSpace(string(content))
		if normalized == "" {
			continue
		}
		sum := sha256.Sum256([]byte(normalized))
		result.Migrations[name] = hex.EncodeToString(sum[:])
	}
	return json.NewEncoder(out).Encode(result)
}
