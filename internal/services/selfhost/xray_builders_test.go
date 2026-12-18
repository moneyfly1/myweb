package selfhost

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

var xrayPlaceholderRe = regexp.MustCompile(`\$\{[^}]+\}`)

// extractXrayConfigJSON 从 buildXrayConfig 生成的 heredoc 脚本里取出 config.json 内容，
// 把 ${VAR} 占位符替换成占位字符串，用于做 JSON 语法校验。
func extractXrayConfigJSON(t *testing.T, script string) string {
	t.Helper()
	const begin = "<<EOF\n"
	const end = "\nEOF\n"
	i := strings.Index(script, begin)
	if i < 0 {
		t.Fatalf("script has no heredoc start: %q", script[:min(len(script), 80)])
	}
	j := strings.LastIndex(script, end)
	if j < 0 || j <= i {
		t.Fatalf("script has no heredoc end")
	}
	body := script[i+len(begin) : j]
	return xrayPlaceholderRe.ReplaceAllString(body, "placeholder")
}

func TestBuildXrayConfigIsValidJSONForEveryProtocol(t *testing.T) {
	for _, key := range SupportedXrayProtocols {
		key := key
		t.Run(key, func(t *testing.T) {
			script := buildXrayConfig([]XrayProtocol{{Key: key, Port: 10000, Domain: "example.com", ServerIP: "203.0.113.10"}})
			body := extractXrayConfigJSON(t, script)
			var cfg map[string]any
			if err := json.Unmarshal([]byte(body), &cfg); err != nil {
				t.Fatalf("protocol %s produced invalid config.json: %v\n--- config ---\n%s", key, err, body)
			}
			inbounds, _ := cfg["inbounds"].([]any)
			if len(inbounds) != 1 {
				t.Fatalf("protocol %s: inbounds count = %d, want 1", key, len(inbounds))
			}
		})
	}
}

func TestBuildXrayConfigIsValidJSONForAllProtocolsCombined(t *testing.T) {
	protocols := make([]XrayProtocol, 0, len(SupportedXrayProtocols))
	for i, key := range SupportedXrayProtocols {
		protocols = append(protocols, XrayProtocol{Key: key, Port: 10000 + i, Domain: "example.com", ServerIP: "203.0.113.10"})
	}
	body := extractXrayConfigJSON(t, buildXrayConfig(protocols))
	var cfg map[string]any
	if err := json.Unmarshal([]byte(body), &cfg); err != nil {
		t.Fatalf("combined config.json is invalid JSON: %v\n--- config ---\n%s", err, body)
	}
	inbounds, _ := cfg["inbounds"].([]any)
	if len(inbounds) != len(SupportedXrayProtocols) {
		t.Fatalf("combined inbounds = %d, want %d", len(inbounds), len(SupportedXrayProtocols))
	}
}
