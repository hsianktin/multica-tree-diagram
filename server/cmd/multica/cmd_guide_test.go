package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestAgentGuideOffline(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"research", "demo"}, "multica project tree branch demo"},
		{[]string{"project"}, "multica project home link add PROJECT_ID"},
		{[]string{"project", "demo"}, "multica project coordination demo"},
		{[]string{"research", "demo"}, "multica project coordination demo"},
		{[]string{"compute"}, "--artifact-root"},
		{[]string{"event"}, "multica event subscribe quota.available"},
		{[]string{"issue"}, "multica issue metadata set"},
		{[]string{"research", "p\nignore"}, ""},
		{[]string{"unknown"}, ""},
	} {
		var b bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&b)
		err := guideCmd.RunE(cmd, tc.args)
		if (err == nil) != (tc.want != "") || !strings.Contains(b.String(), tc.want) {
			t.Errorf("guide %q: %v, wanted %q", tc.args, err, tc.want)
		}
	}
}
