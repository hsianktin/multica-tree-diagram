// Package cachemeter reads provider request counters without retaining transcript content.
package cachemeter

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const Version = 1

type Request struct {
	At            time.Time `json:"at"`
	Key           string    `json:"key"`
	Input         int64     `json:"input"`
	CacheRead     int64     `json:"cache_read"`
	CacheWrite    *int64    `json:"cache_write,omitempty"`
	ModelInferred bool      `json:"model_inferred,omitempty"`
}

type Observation struct {
	Provider            string     `json:"provider"`
	Model               string     `json:"model"`
	SessionID           string     `json:"session_id"`
	WorkDir             string     `json:"work_dir"`
	First               *Request   `json:"first,omitempty"`
	Last                *Request   `json:"last,omitempty"`
	PrecedingRequestAt  *time.Time `json:"preceding_request_at,omitempty"`
	PrecedingRequestKey string     `json:"preceding_request_key,omitempty"`
	Compacted           bool       `json:"compacted"`
	FreshSession        bool       `json:"fresh_session"`
	MissingReason       string     `json:"missing_reason"`
	Version             int        `json:"version"`
	ObservedAt          time.Time  `json:"observed_at"`
}

// Source is the location of a provider's own transcript for a single session.
type Source struct {
	Provider, Model, SessionID, WorkDir, Root, Home      string
	ClaudeConfigDir, PiAgentDir, CodexHome, FreehandHome string
}

type event struct {
	at                   time.Time
	id, model            string
	input, cached, write *int64
	compact              bool
}

type Events struct {
	events        []event
	MissingReason string
}

var sessionPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)
var legacyPiPattern = regexp.MustCompile(`^\d{8}T\d{6}\.\d{9}\.jsonl$`)
var slugPattern = regexp.MustCompile(`[^a-zA-Z0-9]`)

func containedFile(base, path string) (string, error) {
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("transcript outside session store")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("transcript is not a regular file")
	}
	return path, nil
}

func firstMatch(base, pattern string) (string, error) {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", os.ErrNotExist
	}
	return containedFile(base, matches[0])
}

func (s Source) path() (string, error) {
	if s.Home == "" {
		s.Home, _ = os.UserHomeDir()
	}
	legacyPi := filepath.Join(s.Home, ".multica", "pi-sessions")
	if s.Provider == "pi" && filepath.Dir(s.SessionID) == legacyPi && legacyPiPattern.MatchString(filepath.Base(s.SessionID)) {
		return containedFile(legacyPi, s.SessionID)
	}
	if !sessionPattern.MatchString(s.SessionID) || !filepath.IsAbs(s.WorkDir) || filepath.Clean(s.WorkDir) != s.WorkDir ||
		(s.Root != "" && filepath.Dir(filepath.Dir(s.WorkDir)) != s.Root) {
		return "", os.ErrNotExist
	}
	switch s.Provider {
	case "claude":
		root := s.ClaudeConfigDir
		if root == "" {
			root = filepath.Join(s.Home, ".claude")
		}
		root = filepath.Join(root, "projects")
		return containedFile(root, filepath.Join(root, slugPattern.ReplaceAllString(s.WorkDir, "-"), s.SessionID+".jsonl"))
	case "codex":
		root := s.CodexHome
		if root == "" {
			root = filepath.Join(filepath.Dir(s.WorkDir), "codex-home")
		}
		root = filepath.Join(root, "sessions")
		file, err := firstMatch(root, filepath.Join(root, "*", "*", "*", "rollout-*-"+s.SessionID+".jsonl"))
		if err == nil && s.Root != "" {
			return containedFile(s.Root, file)
		}
		return file, err
	case "pi":
		root := s.PiAgentDir
		if root == "" {
			root = filepath.Join(s.Home, ".pi", "agent")
		}
		root = filepath.Join(root, "sessions")
		dir := "--" + strings.ReplaceAll(strings.TrimPrefix(s.WorkDir, "/"), "/", "-") + "--"
		return firstMatch(root, filepath.Join(root, dir, "*_"+s.SessionID+".jsonl"))
	case "antigravity":
		root := filepath.Join(s.Home, ".gemini", "antigravity-cli", "brain")
		return containedFile(root, filepath.Join(root, s.SessionID, ".system_generated", "logs", "transcript_full.jsonl"))
	case "freehand":
		root := s.FreehandHome
		if root == "" {
			root = filepath.Join(filepath.Dir(s.WorkDir), "freehand-home")
		}
		file, err := containedFile(root, filepath.Join(root, "sessions", s.SessionID, "log", "journal.jsonl"))
		if err == nil && s.Root != "" {
			return containedFile(s.Root, file)
		}
		return file, err
	default:
		return "", os.ErrNotExist
	}
}

// Use json.Number so an absent or fractional counter cannot become zero.
type object map[string]json.RawMessage

func (o object) str(k string) string { var s string; _ = json.Unmarshal(o[k], &s); return s }
func (o object) obj(k string) object { var v object; _ = json.Unmarshal(o[k], &v); return v }
func (o object) int(k string) *int64 {
	raw := o[k]
	if len(raw) == 0 || raw[0] != '-' && (raw[0] < '0' || raw[0] > '9') {
		return nil
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return nil
	}
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil || f < 0 || f > 9007199254740991 || math.Trunc(f) != f {
		return nil
	}
	v := int64(f)
	return &v
}
func sum(vs ...*int64) *int64 {
	var n int64
	for _, v := range vs {
		if v == nil {
			return nil
		}
		n += *v
	}
	if n > 9007199254740991 {
		return nil
	}
	return &n
}
func parseAt(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t.Truncate(time.Millisecond)
}

func parse(o object, s Source) (event, bool) {
	var e event
	if s.Provider == "freehand" {
		var n float64
		if json.Unmarshal(o["ts"], &n) == nil && n > 0 {
			e.at = time.UnixMilli(int64(n * 1000)).UTC()
		}
		if o.str("kind") == "context_edit" {
			e.compact = true
			return e, true
		}
		if o.str("kind") != "model_call" {
			return e, false
		}
		if o.str("status") != "completed" {
			return e, true
		}
		e.id = string(o["ts"]) + "/" + string(o["turn"])
		e.model = o.str("model")
		e.input = o.int("input_tokens")
		e.cached = o.int("cached_tokens")
		e.write = o.int("cache_write_tokens")
		return e, true
	}
	e.at = parseAt(o.str("timestamp"))
	if e.at.IsZero() {
		e.at = parseAt(o.str("created_at"))
	}
	kind := o.str("type")
	if kind == "compacted" || kind == "compaction" || kind == "CHECKPOINT" || o.str("subtype") == "compact_boundary" {
		e.compact = true
		return e, true
	}
	switch s.Provider {
	case "codex":
		p := o.obj("payload")
		if kind != "token_usage_record" || p.str("thread_id") != s.SessionID {
			break
		}
		u := p.obj("usage")
		e.id = p.str("response_id")
		e.model = p.str("model")
		e.input = u.int("input_tokens")
		e.cached = u.int("cached_input_tokens")
		e.write = u.int("cache_write_input_tokens")
		if e.write == nil {
			e.write = u.int("cache_write_tokens")
		}
		if e.write == nil {
			e.write = u.int("cache_creation_input_tokens")
		}
		return e, true
	case "claude":
		m := o.obj("message")
		var sidechain bool
		_ = json.Unmarshal(o["isSidechain"], &sidechain)
		if kind != "assistant" || sidechain || o.str("sessionId") != s.SessionID || m.str("model") == "<synthetic>" {
			break
		}
		u := m.obj("usage")
		e.model = m.str("model")
		e.id = o.str("requestId")
		if e.id == "" {
			e.id = m.str("id")
		}
		e.cached = u.int("cache_read_input_tokens")
		e.write = u.int("cache_creation_input_tokens")
		e.input = sum(u.int("input_tokens"), e.cached, e.write)
		return e, true
	case "pi":
		m := o.obj("message")
		if kind != "message" || m.str("role") != "assistant" {
			break
		}
		u := m.obj("usage")
		e.model = m.str("model")
		if m.str("provider") != "" && s.Model == m.str("provider")+"/"+e.model {
			e.model = s.Model
		}
		e.id = o.str("id")
		e.cached = u.int("cacheRead")
		e.write = u.int("cacheWrite")
		e.input = sum(u.int("input"), e.cached, e.write)
		return e, true
	case "antigravity":
		if kind != "PLANNER_RESPONSE" || o.str("source") != "MODEL" {
			break
		}
		if o.str("status") != "DONE" {
			return e, true
		}
		e.model = o.str("model")
		e.id = o.str("response_id")
		e.cached = o.int("cache_read_tokens")
		e.input = sum(o.int("input_tokens"), e.cached)
		e.write = o.int("cache_write_tokens")
		return e, true
	}
	return e, false
}

func Read(ctx context.Context, s Source) Events {
	if !Supported(s.Provider) {
		return Events{MissingReason: "unsupported_provider"}
	}
	if s.SessionID == "" {
		return Events{MissingReason: "no_session"}
	}
	path, err := s.path()
	if err != nil {
		return Events{MissingReason: "transcript_unavailable"}
	}
	f, err := os.Open(path)
	if err != nil {
		return Events{MissingReason: "transcript_unavailable"}
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 32<<20)
	seen := map[string]bool{}
	var events []event
	for scanner.Scan() {
		if ctx.Err() != nil {
			return Events{MissingReason: "collection_timeout"}
		}
		var raw object
		if json.Unmarshal(scanner.Bytes(), &raw) != nil {
			return Events{MissingReason: "invalid_transcript"}
		}
		e, ok := parse(raw, s)
		if !ok || e.id != "" && seen[e.id] {
			continue
		}
		if e.at.IsZero() {
			return Events{MissingReason: "invalid_transcript"}
		}
		if e.id != "" {
			seen[e.id] = true
		}
		events = append(events, e)
	}
	if scanner.Err() != nil {
		return Events{MissingReason: "invalid_transcript"}
	}
	if len(events) == 0 {
		return Events{MissingReason: "no_request_events"}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].at.Before(events[j].at) })
	return Events{events: events}
}

func Supported(p string) bool {
	switch p {
	case "claude", "codex", "pi", "antigravity", "freehand":
		return true
	}
	return false
}

func (e event) request(model string, legacy bool) *Request {
	inferred := legacy && e.model == ""
	if e.id == "" || model == "" || !inferred && model != e.model || e.input == nil || *e.input <= 0 || e.cached == nil || *e.cached > *e.input {
		return nil
	}
	digest := sha256.Sum256([]byte(e.id))
	return &Request{At: e.at, Key: hex.EncodeToString(digest[:]), Input: *e.input, CacheRead: *e.cached, CacheWrite: e.write, ModelInferred: inferred}
}

// Boundaries match the offline extractor: the first and last events themselves
// must be measured requests. A marker or incomplete event cannot be skipped.
func (e Events) Measure(o Observation, start, end time.Time) Observation {
	o.Version = Version
	start, end = start.Truncate(time.Millisecond), end.Truncate(time.Millisecond)
	o.MissingReason = e.MissingReason
	if o.MissingReason != "" {
		return o
	}
	if start.IsZero() || end.Before(start) {
		o.MissingReason = "invalid_task_window"
		return o
	}
	if o.Model == "" {
		o.MissingReason = "unknown_or_mixed_model"
		return o
	}
	i := sort.Search(len(e.events), func(i int) bool { return !e.events[i].at.Before(start) })
	j := sort.Search(len(e.events), func(i int) bool { return e.events[i].at.After(end) })
	legacy := o.Provider == "codex"
	if i > 0 {
		p := e.events[i-1]
		if r := p.request(o.Model, legacy); r != nil {
			o.PrecedingRequestAt = &r.At
			o.PrecedingRequestKey = r.Key
		}
		o.Compacted = p.compact
	}
	if i >= j {
		o.MissingReason = "no_requests_in_window"
		return o
	}
	for _, v := range e.events[i:j] {
		o.Compacted = o.Compacted || v.compact
	}
	o.First = e.events[i].request(o.Model, legacy)
	o.Last = e.events[j-1].request(o.Model, legacy)
	if o.First == nil || o.Last == nil {
		o.MissingReason = "unmeasured_boundary"
	}
	return o
}
