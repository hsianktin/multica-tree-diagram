// Package terminalbridge connects a browser transport to exactly one daemon-owned
// tmux pane. Control mode keeps browser input out of tmux's command/key tables.
package terminalbridge

import (
	"bufio"
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type Bridge struct{ Token, Socket string }

var panePattern = regexp.MustCompile(`^%[0-9]+$`)

func (b Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if b.Token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.Token)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/tasks/")
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id || r.URL.Path != "/tasks/"+id {
		http.NotFound(w, r)
		return
	}
	socket := b.Socket
	if socket == "" {
		socket = "multica"
	}
	target := "=multica-" + id + ":"
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	query := func(args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "tmux", append([]string{"-L", socket}, args...)...).Output()
	}
	info, err := query("display-message", "-p", "-t", target, "#{pane_id}")
	pane := strings.TrimSpace(string(info))
	if err != nil || !panePattern.MatchString(pane) {
		http.Error(w, "task terminal is not running", 409)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(64 << 10)
	cmd := exec.CommandContext(ctx, "tmux", "-L", socket, "-C", "attach-session", "-t", target)
	input, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err = cmd.Start(); err != nil {
		return
	}
	defer func() { cancel(); input.Close(); _ = cmd.Wait() }()
	// Do not submit commands until control-mode attachment has acknowledged
	// startup. tmux may flush early stdin while establishing its client.
	scan := bufio.NewScanner(output)
	scan.Buffer(make([]byte, 4096), 2<<20)
	attached := make(chan bool, 1)
	go func() {
		for scan.Scan() {
			if strings.HasPrefix(scan.Text(), "%end ") {
				attached <- true
				return
			}
			if strings.HasPrefix(scan.Text(), "%error ") {
				attached <- false
				return
			}
		}
		attached <- false
	}()
	select {
	case ok := <-attached:
		if !ok {
			return
		}
	case <-time.After(5 * time.Second):
		cancel()
		_ = output.Close()
		<-attached
		return
	case <-ctx.Done():
		_ = output.Close()
		<-attached
		return
	}
	var writeMu sync.Mutex
	send := func(data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return ws.WriteMessage(websocket.BinaryMessage, data)
	}
	var scrollOffset atomic.Int64
	snapshot := func() error {
		args := []string{"capture-pane", "-p", "-e", "-t", pane}
		offset := scrollOffset.Load()
		if offset > 0 {
			size, _ := query("display-message", "-p", "-t", pane, "#{pane_height}")
			rows, _ := strconv.Atoi(strings.TrimSpace(string(size)))
			args = append(args, "-S", strconv.FormatInt(-offset, 10), "-E", strconv.FormatInt(int64(rows)-1-offset, 10))
		}
		screen, _ := query(args...)
		cursor, _ := query("display-message", "-p", "-t", pane, "#{cursor_x} #{cursor_y}")
		var x, y int
		_, _ = fmt.Sscanf(string(cursor), "%d %d", &x, &y)
		data := "\x1b[2J\x1b[H" + strings.ReplaceAll(strings.TrimRight(string(screen), "\n"), "\n", "\r\n") + fmt.Sprintf("\x1b[%d;%dH", y+1, x+1)
		return send([]byte(data))
	}
	// Live output and resize snapshots share one serialized WebSocket writer.
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer ws.Close()
		if snapshot() != nil {
			return
		}
		for scan.Scan() {
			prefix := "%output " + pane + " "
			if !strings.HasPrefix(scan.Text(), prefix) {
				continue
			}
			data, err := decodeOutput(strings.TrimPrefix(scan.Text(), prefix))
			if err != nil {
				continue
			}
			writeMu.Lock()
			if scrollOffset.Load() == 0 {
				_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err = ws.WriteMessage(websocket.BinaryMessage, data)
			}
			writeMu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); _ = output.Close(); <-done }()
	readOnly := r.URL.Query().Get("read_only") == "true"
	inputStarted := false
	for {
		var frame struct {
			Type  string `json:"type"`
			Data  string `json:"data"`
			Cols  int    `json:"cols"`
			Rows  int    `json:"rows"`
			Lines int    `json:"lines"`
		}
		if err := ws.ReadJSON(&frame); err != nil {
			return
		}
		switch frame.Type {
		case "scroll":
			// Each browser owns its history position. Never enter tmux copy-mode:
			// that would change the agent's pane and other viewers' sessions.
			if frame.Lines < -100 || frame.Lines > 100 {
				continue
			}
			size, err := query("display-message", "-p", "-t", pane, "#{history_size}")
			if err != nil {
				return
			}
			history, _ := strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64)
			offset := scrollOffset.Load() + int64(frame.Lines)
			if offset < 0 {
				offset = 0
			}
			if offset > history {
				offset = history
			}
			scrollOffset.Store(offset)
			if snapshot() != nil {
				return
			}
		case "input":
			if readOnly {
				continue
			}
			if scrollOffset.Swap(0) > 0 {
				if snapshot() != nil {
					return
				}
			}
			if !inputStarted {
				mode, _ := query("display-message", "-p", "-t", pane, "#{pane_mode}")
				paneMode := strings.TrimSpace(string(mode))
				// Browser scrolling belongs to xterm, not tmux copy-mode.
				// Taking control must deliver to the provider's PTY.
				if paneMode == "copy-mode" || paneMode == "view-mode" {
					if _, err := query("send-keys", "-t", pane, "-X", "cancel"); err != nil {
						return
					}
				}
				inputStarted = true
			}
			// Hex encoding prevents newlines, semicolons, prefix keys, or Unicode
			// input from becoming tmux commands or switching to another task.
			for offset := 0; offset < len(frame.Data); offset += 1024 {
				end := offset + 1024
				if end > len(frame.Data) {
					end = len(frame.Data)
				}
				var args strings.Builder
				fmt.Fprintf(&args, "send-keys -t %s -H", pane)
				for _, v := range []byte(frame.Data[offset:end]) {
					fmt.Fprintf(&args, " %02x", v)
				}
				args.WriteByte('\n')
				if _, err := fmt.Fprint(input, args.String()); err != nil {
					return
				}
			}
		case "resize":
			inputStarted = false
			if frame.Cols < 20 || frame.Cols > 500 || frame.Rows < 5 || frame.Rows > 200 {
				continue
			}
			if _, err := fmt.Fprintf(input, "refresh-client -C %d,%d\n", frame.Cols, frame.Rows); err != nil {
				return
			}
			if _, err := query("resize-window", "-t", target, "-x", strconv.Itoa(frame.Cols), "-y", strconv.Itoa(frame.Rows)); err != nil {
				return
			}
			if snapshot() != nil {
				return
			}
		}
	}
}

// tmux escapes all nonprintable bytes and backslashes as three octal digits.
func decodeOutput(s string) ([]byte, error) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			out = append(out, s[i])
			continue
		}
		if i+3 >= len(s) {
			return nil, fmt.Errorf("truncated tmux escape")
		}
		n, err := strconv.ParseUint(s[i+1:i+4], 8, 8)
		if err != nil {
			return nil, err
		}
		out = append(out, byte(n))
		i += 3
	}
	return out, nil
}
