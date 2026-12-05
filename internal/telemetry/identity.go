package telemetry

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

const identityFile = "telemetry-identity.json"

// Identity 一套安装的身份：随机安装 ID 和签名密钥。保存在数据目录中
type Identity struct {
	InstallID string `json:"install_id"`
	// Seed ed25519 私钥种子，只留在本机
	Seed []byte `json:"seed"`
}

func (id Identity) key() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(id.Seed) }

// LoadIdentity 读取身份，不存在时生成。现场部署已有的 gateway-id 会沿用为安装 ID
func LoadIdentity(dataDir string) (Identity, error) {
	path := filepath.Join(dataDir, identityFile)
	data, err := os.ReadFile(path) // #nosec G304 -- 数据目录下的固定文件名
	if err == nil {
		var id Identity
		if err := json.Unmarshal(data, &id); err != nil || id.InstallID == "" || len(id.Seed) != ed25519.SeedSize {
			return Identity{}, fmt.Errorf("%s 已损坏，删除后会重新生成", path)
		}
		return id, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return Identity{}, err
	}

	id := Identity{InstallID: existingGatewayID(dataDir), Seed: make([]byte, ed25519.SeedSize)}
	if id.InstallID == "" {
		id.InstallID = uuid.NewString()
	}
	if _, err := rand.Read(id.Seed); err != nil {
		return Identity{}, err
	}
	data, err = json.Marshal(id)
	if err != nil {
		return Identity{}, err
	}
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return Identity{}, err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return Identity{}, err
	}
	return id, nil
}

// existingGatewayID 读取 deploy/industrial 生成的 gateway-id
func existingGatewayID(dataDir string) string {
	data, err := os.ReadFile(filepath.Join(dataDir, "gateway-id")) // #nosec G304 -- 数据目录下的固定文件名
	if err != nil {
		return ""
	}
	var v struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	if _, err := uuid.Parse(v.ID); err != nil {
		return ""
	}
	return v.ID
}
