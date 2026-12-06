package plugin

import "strings"

// secretEnvNames 网关自己使用的敏感环境变量：外部插件进程用不到，不应该继承
var secretEnvNames = map[string]bool{
	"IOT_GATEWAY_ADMIN_PASSWORD": true, // 首个管理员的初始密码
	"MAIEN_LICENSE":              true, // 商业版授权码
}

// isSecretEnv 判断环境变量是否是网关的敏感配置：已知名称，或 IOT_GATEWAY_ 开头且名称表明是口令、密钥、令牌
func isSecretEnv(name string) bool {
	if secretEnvNames[name] {
		return true
	}
	if !strings.HasPrefix(name, "IOT_GATEWAY_") {
		return false
	}
	for _, suffix := range []string{"_PASSWORD", "_SECRET", "_TOKEN", "_KEY"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// childEnv 返回传给外部插件进程的环境变量：继承网关的环境，但去掉网关的口令、密钥、授权码
func childEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if isSecretEnv(name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}
