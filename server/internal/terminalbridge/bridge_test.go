package terminalbridge

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

func TestDecodeOutput(t *testing.T) {
	out, err := decodeOutput(`hi\015\012\033[31m\134`)
	if err != nil || string(out) != "hi\r\n\x1b[31m\\" {
		t.Fatalf("decoded=%q err=%v", out, err)
	}
	for _, bad := range []string{`\`, `\12`, `\999`} {
		if _, err := decodeOutput(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
func TestBridgeTaskBindingInputResizeAndDetach(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	id := uuid.NewString()
	name := "multica-" + id
	socket := "multica-web-test"
	command := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", name, "-x", "80", "-y", "24", "/bin/sh")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("tmux: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-session", "-t", "="+name).Run() })
	server := httptest.NewServer(Bridge{Token: "test-secret", Socket: socket})
	defer server.Close()
	address := "ws" + strings.TrimPrefix(server.URL, "http") + "/tasks/" + id
	if c, response, err := websocket.DefaultDialer.Dial(address, nil); err == nil {
		c.Close()
		t.Fatal("anonymous attach allowed")
	} else if response.StatusCode != 401 {
		t.Fatal(response.StatusCode)
	}
	headers := http.Header{"Authorization": []string{"Bearer test-secret"}}
	c, _, err := websocket.DefaultDialer.Dial(address, headers)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(8 * time.Second))
	if err := c.WriteJSON(map[string]any{"type": "resize", "cols": 100, "rows": 30}); err != nil {
		t.Fatal(err)
	}
	for _, key := range "printf '\\130\\131\\132-terminal-test\\n'\r" {
		if err := c.WriteJSON(map[string]string{"type": "input", "data": string(key)}); err != nil {
			t.Fatal(err)
		}
	}
	var received strings.Builder
	for !strings.Contains(received.String(), "XYZ-terminal-test") {
		_, data, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v; received %q", err, received.String())
		}
		received.Write(data)
	}
	c.Close()
	// A watcher is not the terminal owner. Closing it must keep the session.
	if err := exec.Command("tmux", "-L", socket, "has-session", "-t", "="+name).Run(); err != nil {
		t.Fatal("detach killed task session")
	}
	readURL, _ := url.Parse(address)
	readURL.RawQuery = "read_only=true"
	ro, _, err := websocket.DefaultDialer.Dial(readURL.String(), headers)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err := ro.WriteJSON(map[string]string{"type": "input", "data": "exit\r"}); err != nil {
		t.Fatal(err)
	}
	// Ordered resize makes sure the input frame was processed before inspection.
	_ = ro.WriteJSON(map[string]any{"type": "resize", "cols": 101, "rows": 31})
	_, _, _ = ro.ReadMessage()
	if err := exec.Command("tmux", "-L", socket, "has-session", "-t", "="+name).Run(); err != nil {
		t.Fatal("read-only viewer sent input")
	}
}
