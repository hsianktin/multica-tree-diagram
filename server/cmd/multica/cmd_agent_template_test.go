package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/agenttemplate"
)

func TestAgentCreateFromTemplate(t *testing.T) {
	for name, tc := range map[string]struct {
		flags                           map[string]string
		wantName, wantDesc, wantContent string
		wantErr                         string
	}{
		"template fills the role": {
			flags:    map[string]string{"template": "node-manager"},
			wantName: "node-manager", wantDesc: "Owns one Research node", wantContent: "# Node Manager",
		},
		"explicit flags win": {
			flags:    map[string]string{"template": "research-manager", "name": "Lead", "description": "Mine", "instructions": "Custom"},
			wantName: "Lead", wantDesc: "Mine", wantContent: "Custom",
		},
		"unknown template":                       {flags: map[string]string{"template": "boss"}, wantErr: "development-manager"},
		"name still required without a template": {flags: map[string]string{}, wantErr: "--name is required"},
	} {
		t.Run(name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request body: %v", err)
				}
				json.NewEncoder(w).Encode(map[string]any{"id": "agent-123"})
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")
			t.Setenv("MULTICA_AGENT_ID", "")
			t.Setenv("MULTICA_TASK_ID", "")

			cmd := &cobra.Command{Use: "create"}
			for _, f := range []string{"name", "template", "runtime-id", "description", "instructions", "profile"} {
				cmd.Flags().String(f, "", "")
			}
			cmd.Flags().String("output", "json", "")
			_ = cmd.Flags().Set("runtime-id", "runtime-1")
			for f, v := range tc.flags {
				_ = cmd.Flags().Set(f, v)
			}
			err := runAgentCreate(cmd, nil)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || body != nil {
					t.Fatalf("err = %v, request = %v; want error containing %q and no request", err, body, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			desc, _ := body["description"].(string)
			instructions, _ := body["instructions"].(string)
			if body["name"] != tc.wantName || !strings.HasPrefix(desc, tc.wantDesc) || !strings.HasPrefix(instructions, tc.wantContent) {
				t.Fatalf("name=%v description=%q instructions=%.60q", body["name"], desc, instructions)
			}
		})
	}
}

// Instructions quote commands, so a renamed command must fail here instead of
// misleading every manager created from the template.
func TestAgentTemplateCommandsExist(t *testing.T) {
	for _, tmpl := range agenttemplate.All() {
		found := 0
		for _, line := range strings.Split(tmpl.Instructions, "\n") {
			if !strings.HasPrefix(line, "multica ") {
				continue
			}
			found++
			args := strings.Fields(line)[1:]
			cmd, rest, err := rootCmd.Find(args)
			if err != nil || cmd == rootCmd || cmd.HasSubCommands() {
				t.Errorf("%s: %q does not name a command: %v", tmpl.Name, line, err)
				continue
			}
			for _, arg := range rest {
				if flag, ok := strings.CutPrefix(arg, "--"); ok && cmd.Flag(flag) == nil {
					t.Errorf("%s: %q uses unknown flag --%s", tmpl.Name, line, flag)
				}
			}
		}
		if found == 0 {
			t.Errorf("%s quotes no commands", tmpl.Name)
		}
		if len([]rune(tmpl.Description)) > 255 {
			t.Errorf("%s description exceeds the API limit", tmpl.Name)
		}
	}
}

func TestAgentTemplateShow(t *testing.T) {
	cmd := newAgentTemplateCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"show", "development-manager"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "# Development Manager\n") {
		t.Fatalf("output = %.60q", out.String())
	}
}
