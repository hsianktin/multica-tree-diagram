package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRedactedMCPServerNamesNeverExposeDefinitions(t *testing.T) {
	raw := json.RawMessage(`{"mcpServers":{"zotero":{"url":"https://secret.example/mcp","headers":{"Authorization":"Bearer token"}},"papers":{"command":"secret-command","env":{"TOKEN":"secret"}}}}`)
	if got, want := redactedMCPServerNames(raw), []string{"papers", "zotero"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("redacted names = %#v, want %#v", got, want)
	}
}

func TestRedactedMCPServerNamesFailsClosed(t *testing.T) {
	if got := redactedMCPServerNames(json.RawMessage(`{"mcpServers":`)); got != nil {
		t.Fatalf("invalid config returned names: %#v", got)
	}
}
