package agentquota

import (
	"encoding/json"
	"os"
	"strings"
)

// RuntimeAccountMappings links a runtime provider to the sanitized account ID
// emitted by the configured quota adapter. No upstream credential is needed.
func RuntimeAccountMappings() map[string]string {
	raw := map[string]string{}
	if json.Unmarshal([]byte(os.Getenv("MULTICA_RUNTIME_QUOTA_ACCOUNTS")), &raw) != nil {
		return nil
	}
	out := map[string]string{}
	for provider, account := range raw {
		provider = strings.ToLower(strings.TrimSpace(provider))
		account = strings.ToLower(strings.TrimSpace(account))
		if provider != "" && account != "" {
			out[provider] = account
		}
	}
	return out
}

func RuntimeAccountMappingsJSON() []byte {
	encoded, _ := json.Marshal(RuntimeAccountMappings())
	return encoded
}

func RuntimeResourceKey(provider string) string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if account := RuntimeAccountMappings()[provider]; account != "" {
		return "quota:" + account
	}
	if provider == "agy" {
		provider = "antigravity"
	}
	return "quota:" + provider
}
