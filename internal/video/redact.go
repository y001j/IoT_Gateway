package video

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
)

var (
	// 地址中的 user:pass@ 部分
	userinfoRe = regexp.MustCompile(`([a-z][a-z0-9+.-]*://)[^/\s'"]*@`)
	// 查询参数形式的账号和令牌
	queryRe = regexp.MustCompile(`([?&](?:user|pass|password|token|jwt)=)[^&\s'"]*`)
)

// redactor 去掉 MediaMTX 日志中的凭据（它会原样记录转发地址）
type redactor struct{ secrets *strings.Replacer }

func newRedactor(cfg Config) redactor {
	var secrets []string
	add := func(s string) {
		// 过短的值按字面替换会把无关内容打乱，仍由正则处理
		if len(s) >= 4 {
			secrets = append(secrets, s, url.QueryEscape(s), url.PathEscape(s))
		}
	}
	add(cfg.Target.Password)
	add(cfg.Control.Password)
	for _, cam := range cfg.Cameras {
		if u, err := url.Parse(cam.Source); err == nil {
			if p, ok := u.User.Password(); ok {
				add(p)
			}
			for key, values := range u.Query() {
				if k := strings.ToLower(key); strings.Contains(k, "pass") || strings.Contains(k, "token") {
					for _, v := range values {
						add(v)
					}
				}
			}
		}
	}
	// 长的先匹配，避免一个口令是另一个的前缀时只替换一部分
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	pairs := make([]string, 0, 2*len(secrets))
	for _, s := range secrets {
		pairs = append(pairs, s, "***")
	}
	return redactor{secrets: strings.NewReplacer(pairs...)}
}

func (r redactor) clean(line string) string {
	line = userinfoRe.ReplaceAllString(line, "${1}***@")
	line = queryRe.ReplaceAllString(line, "${1}***")
	if r.secrets != nil {
		line = r.secrets.Replace(line)
	}
	return line
}
